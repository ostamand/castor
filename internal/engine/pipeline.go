package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/crypto"
	"github.com/ostamand/castor/internal/storage"
	"github.com/ostamand/castor/internal/sysinfo"
)

// ArchiveResult contains metrics and status of an archive operation
type ArchiveResult struct {
	TargetName        string
	CanonicalKey      string
	CloudKey          string
	OriginPath        string
	Fingerprint       string
	Skipped           bool
	Migrated          bool
	UncompressedBytes int64
	CipherBytes       int64
	ArchiveSHA256     string
	Duration          time.Duration
	DestErrors        map[string]error
	StreamedDests     []string
}

// ProgressFunc reports live bytes streamed to the dashboard
type ProgressFunc func(targetName string, bytesStreamed int64, done bool)

// ErrArchiveTooLarge is returned when the ciphertext exceeds the configured size ceiling.
// It trips mid-stream so the upload is aborted instead of completed and then rejected.
var ErrArchiveTooLarge = errors.New("archive exceeds size ceiling")

// boundedWriter enforces the archive size circuit breaker inside the stream
type boundedWriter struct {
	w       io.Writer
	limit   int64
	written int64
}

func (b *boundedWriter) Write(p []byte) (int, error) {
	if b.limit > 0 && b.written+int64(len(p)) > b.limit {
		return 0, ErrArchiveTooLarge
	}
	n, err := b.w.Write(p)
	b.written += int64(n)
	return n, err
}

// StreamArchive streams a target workspace in memory directly to all active destinations
func StreamArchive(
	ctx context.Context,
	target config.TargetConfig,
	cfg *config.Config,
	providers map[string]storage.Provider,
	progressFn ProgressFunc,
) (*ArchiveResult, error) {
	start := time.Now()
	targetPath := sysinfo.ExpandHome(target.Path)

	// 1. Resolve canonical cloud key and effective cloud storage key
	canonicalKey := config.CanonicalCloudKey(cfg.Namespace, target.Name)
	targetName := target.Name
	if targetName == "" {
		targetName = path.Base(canonicalKey)
	}
	cloudKey := config.TargetCloudKey(cfg, target)
	isObfuscated := cfg.IsTargetObfuscated(target)

	// 2. Compute fingerprint
	var fingerprint string
	var gitMeta *GitMeta
	var err error

	if target.Type == "git" {
		fingerprint, gitMeta, err = GitFingerprintWithExcludes(targetPath, ExcludesForTargetType("git", cfg.Rules))
	} else {
		fingerprint, _, err = DirectoryFingerprint(targetPath, ExcludesForTargetType(target.Type, cfg.Rules))
	}
	if err != nil {
		return nil, fmt.Errorf("fingerprinting failed for target '%s': %w", targetName, err)
	}

	// 3. Filter active destinations
	activeDests := cfg.ActiveDestinations()
	if len(target.Destinations) > 0 {
		var filtered []config.DestinationConfig
		targetDestMap := make(map[string]bool)
		for _, d := range target.Destinations {
			targetDestMap[d] = true
		}
		for _, d := range cfg.ActiveDestinations() {
			if targetDestMap[d.Name] {
				filtered = append(filtered, d)
			}
		}
		activeDests = filtered
	}

	if len(activeDests) == 0 {
		return nil, fmt.Errorf("no active storage destinations configured for target '%s' (all destinations disabled or unrouted)", targetName)
	}

	// 4. Resolve destination object names
	compression := target.Compression
	if compression == "" {
		compression = "zstd"
	}
	archiveFileName := config.ArchiveFileName(path.Base(cloudKey), compression, cfg.Security.Encrypt)
	metaFileName := config.MetadataFileName(path.Base(cloudKey), cfg.Security.Encrypt)

	dirScope := path.Dir(cloudKey)
	archiveRemotePath := path.Join(dirScope, archiveFileName)
	metaRemotePath := path.Join(dirScope, metaFileName)

	// 5. Open writers across all providers
	var namedWriters []storage.NamedWriter
	for _, dest := range activeDests {
		prov, ok := providers[dest.Name]
		if !ok {
			for _, opened := range namedWriters {
				_ = storage.AbortWriter(opened.Writer)
			}
			return nil, fmt.Errorf("destination provider '%s' not found", dest.Name)
		}
		w, err := prov.NewWriter(ctx, archiveRemotePath)
		if err != nil {
			for _, opened := range namedWriters {
				_ = storage.AbortWriter(opened.Writer)
			}
			return nil, fmt.Errorf("failed to open destination writer for '%s': %w", dest.Name, err)
		}
		namedWriters = append(namedWriters, storage.NamedWriter{Name: dest.Name, Writer: w})
	}

	multiWriter := storage.NewMultiDestinationWriter(namedWriters)

	// Circuit breaker: enforce the ciphertext ceiling inside the stream so an
	// oversized archive is aborted early rather than fully uploaded and then rejected
	maxGB := target.MaxSizeGB
	if maxGB <= 0 {
		maxGB = cfg.Safety.MaxArchiveSizeGB
	}
	var maxBytes int64
	if maxGB > 0 {
		maxBytes = int64(maxGB * 1024 * 1024 * 1024)
	}
	bounded := &boundedWriter{w: multiWriter, limit: maxBytes}
	hasher := crypto.NewStreamHasher(bounded)

	// 6. Pipeline: Archive -> Tar -> Zstd -> Age -> MultiWriter
	var ageWriter io.Closer = nil
	currentWriter := io.Writer(hasher)

	if cfg.Security.Encrypt {
		if len(cfg.Security.AgePublicKeys) == 0 {
			_ = multiWriter.Abort()
			return nil, fmt.Errorf("security.encrypt is enabled but no age_public_keys are configured; refusing to upload plaintext")
		}
		aw, err := crypto.EncryptStream(hasher, cfg.Security.AgePublicKeys)
		if err != nil {
			_ = multiWriter.Abort()
			return nil, fmt.Errorf("failed to initialize Age encryption: %w", err)
		}
		ageWriter = aw
		currentWriter = aw
	}

	// Zstd encoder
	zLevel := zstd.SpeedBetterCompression
	if cfg.Performance.CompressionLevel >= 19 {
		zLevel = zstd.SpeedBestCompression
	}
	zstdWriter, err := zstd.NewWriter(currentWriter, zstd.WithEncoderLevel(zLevel))
	if err != nil {
		_ = multiWriter.Abort()
		if ageWriter != nil {
			_ = ageWriter.Close()
		}
		return nil, fmt.Errorf("failed to initialize zstd compressor: %w", err)
	}

	// Progress reporter goroutine
	doneProgress := make(chan struct{})
	if progressFn != nil {
		go func() {
			ticker := time.NewTicker(250 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-doneProgress:
					progressFn(targetName, hasher.BytesWritten(), true)
					return
				case <-ticker.C:
					progressFn(targetName, hasher.BytesWritten(), false)
				}
			}
		}()
	}

	// Pack files into the compression pipeline
	uncompressedBytes, packedGitMeta, archiveErr := ArchiveTarget(zstdWriter, target, cfg.Rules)
	if packedGitMeta != nil {
		gitMeta = packedGitMeta
	}

	// Flush compression and encryption trailers. If archiving failed or context was
	// cancelled (e.g. SIGINT/SIGTERM), abort every destination first so no partial
	// payload can be committed over the previous good archive.
	var closeZstdErr, closeAgeErr, closeMultiErr error
	if archiveErr != nil || ctx.Err() != nil {
		_ = multiWriter.Abort()
		_ = zstdWriter.Close()
		if ageWriter != nil {
			_ = ageWriter.Close()
		}
	} else {
		closeZstdErr = zstdWriter.Close()
		if ageWriter != nil {
			closeAgeErr = ageWriter.Close()
		}
		if closeZstdErr != nil || closeAgeErr != nil || ctx.Err() != nil {
			_ = multiWriter.Abort()
		} else {
			closeMultiErr = multiWriter.Close()
		}
	}

	close(doneProgress)

	if ctx.Err() != nil {
		return nil, fmt.Errorf("upload cancelled (aborted cleanly, previous archive left intact): %w", ctx.Err())
	}

	for _, e := range []error{archiveErr, closeZstdErr, closeAgeErr} {
		if errors.Is(e, ErrArchiveTooLarge) {
			return nil, fmt.Errorf("circuit breaker tripped: ciphertext exceeded ceiling (%.2f GB) after %.2f GB; upload aborted, previous archive left intact: %w",
				maxGB, float64(hasher.BytesWritten())/(1024*1024*1024), ErrArchiveTooLarge)
		}
	}
	if archiveErr != nil {
		return nil, fmt.Errorf("archiving failed (upload aborted, previous archive left intact): %w", archiveErr)
	}
	if closeZstdErr != nil {
		return nil, fmt.Errorf("failed to flush compression (upload aborted): %w", closeZstdErr)
	}
	if closeAgeErr != nil {
		return nil, fmt.Errorf("failed to finalize Age encryption (upload aborted): %w", closeAgeErr)
	}
	if closeMultiErr != nil {
		// All destinations failed to write/close the archive payload
		return nil, fmt.Errorf("all destinations failed payload streaming: %w", closeMultiErr)
	}

	cipherBytes := hasher.BytesWritten()
	sha256Sum := hasher.SHA256()

	// 7. Write Sidecar Metadata Manifest (.meta.json.age)
	// Only attempt writing metadata to destinations that successfully received the archive payload
	destErrors := multiWriter.Errors()
	var metaNamedWriters []storage.NamedWriter
	for _, dest := range activeDests {
		if destErrors[dest.Name] != nil {
			continue
		}
		prov := providers[dest.Name]
		mw, err := prov.NewWriter(ctx, metaRemotePath)
		if err != nil {
			destErrors[dest.Name] = fmt.Errorf("failed to open metadata writer: %w", err)
			continue
		}
		metaNamedWriters = append(metaNamedWriters, storage.NamedWriter{Name: dest.Name, Writer: mw})
	}

	if len(metaNamedWriters) > 0 {
		metaMulti := storage.NewMultiDestinationWriter(metaNamedWriters)
		scope := "user"
		if strings.Contains(canonicalKey, "/system/") {
			scope = "system"
		}
		meta := BuildMetadata(
			cfg.Namespace, archiveFileName, cloudKey, targetName, isObfuscated,
			targetPath, target.Type, scope,
			gitMeta, compression, cfg.Performance.CompressionLevel,
			cfg.Security.Encrypt, uncompressedBytes, sha256Sum,
		)
		if pushErr := PushMetadata(ctx, metaMulti, meta, cfg.Security.AgePublicKeys); pushErr != nil {
			_ = metaMulti.Abort()
			for _, nw := range metaNamedWriters {
				if destErrors[nw.Name] == nil {
					destErrors[nw.Name] = fmt.Errorf("failed to write metadata manifest: %w", pushErr)
				}
			}
		} else {
			_ = metaMulti.Close()
			for k, v := range metaMulti.Errors() {
				destErrors[k] = v
			}
		}
	}

	// Check if at least one destination succeeded both payload and manifest
	var succeededDests []string
	for _, dest := range activeDests {
		if destErrors[dest.Name] == nil {
			succeededDests = append(succeededDests, dest.Name)
		}
	}

	if len(succeededDests) == 0 && len(activeDests) > 0 {
		var errList []string
		for d, e := range destErrors {
			errList = append(errList, fmt.Sprintf("%s: %v", d, e))
		}
		return nil, fmt.Errorf("all destinations failed: %s", strings.Join(errList, "; "))
	}

	// Clean up alternate archive if transitioning between plain and obfuscated
	alternateKey := canonicalKey
	if !isObfuscated {
		if salt := cfg.ObfuscationSalt(); salt != "" {
			alternateKey = config.ObfuscatedCloudKey(cfg.Namespace, targetName, salt)
		}
	}
	if alternateKey != cloudKey {
		altArchiveFile := config.ArchiveFileName(path.Base(alternateKey), compression, cfg.Security.Encrypt)
		altMetaFile := config.MetadataFileName(path.Base(alternateKey), cfg.Security.Encrypt)
		altArchiveRemotePath := path.Join(path.Dir(alternateKey), altArchiveFile)
		altMetaRemotePath := path.Join(path.Dir(alternateKey), altMetaFile)

		for _, dName := range succeededDests {
			if prov, ok := providers[dName]; ok {
				_ = prov.Delete(ctx, altArchiveRemotePath)
				_ = prov.Delete(ctx, altMetaRemotePath)
			}
		}
	}

	var streamedNames []string
	for _, dest := range activeDests {
		streamedNames = append(streamedNames, dest.Name)
	}

	return &ArchiveResult{
		TargetName:        targetName,
		CanonicalKey:      canonicalKey,
		CloudKey:          cloudKey,
		OriginPath:        targetPath,
		Fingerprint:       fingerprint,
		Skipped:           false,
		UncompressedBytes: uncompressedBytes,
		CipherBytes:       cipherBytes,
		ArchiveSHA256:     sha256Sum,
		Duration:          time.Since(start),
		DestErrors:        destErrors,
		StreamedDests:     streamedNames,
	}, nil
}
