package engine

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/klauspost/compress/zstd"
	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/crypto"
	"github.com/ostamand/castor/internal/storage"
)

// ArchiveEntry represents metadata for a single file/directory inside a remote archive
type ArchiveEntry struct {
	Name        string      `json:"name"`
	Size        int64       `json:"size"`
	Mode        os.FileMode `json:"mode"`
	ModTime     time.Time   `json:"mod_time"`
	IsDir       bool        `json:"is_dir"`
	IsGitBundle bool        `json:"is_git_bundle"`
}

// LocateRemoteArchive finds the remote archive and metadata object paths for a target or canonical key.
// Optional extraSalts (such as cfg.ObfuscationSalt() or public keys) are tried in addition to the secret key's recipient.
func LocateRemoteArchive(ctx context.Context, prov storage.Provider, targetKey string, secretKey string, extraSalts ...string) (string, string, error) {
	return locateRemoteArchiveImpl(ctx, prov, targetKey, secretKey, extraSalts...)
}

func locateRemoteArchive(ctx context.Context, prov storage.Provider, targetKey string, secretKey string, extraSalts ...string) (string, string, error) {
	return locateRemoteArchiveImpl(ctx, prov, targetKey, secretKey, extraSalts...)
}

func locateRemoteArchiveImpl(ctx context.Context, prov storage.Provider, targetKey string, secretKey string, extraSalts ...string) (string, string, error) {
	cleanKey := strings.TrimPrefix(targetKey, "archives/")
	dirScope := path.Dir(cleanKey)
	baseName := path.Base(cleanKey)

	// 1. Check direct path (handles canonical keys and explicit vault/<hash> keys)
	archiveObj, metaObj, err := findObjectsByPrefix(ctx, prov, cleanKey)
	if err == nil && archiveObj != "" {
		return archiveObj, metaObj, nil
	}

	// 2. If cleanKey is not already in vault/, check obfuscated archive candidates in vault/
	if !strings.Contains(cleanKey, "/vault/") && !strings.HasPrefix(cleanKey, "vault/") {
		var salts []string
		seenSalt := make(map[string]bool)
		addSalt := func(s string) {
			s = strings.TrimSpace(s)
			if s != "" && !seenSalt[s] {
				seenSalt[s] = true
				salts = append(salts, s)
			}
		}

		for _, s := range extraSalts {
			addSalt(s)
		}
		if secretKey != "" {
			if identity, err := age.ParseX25519Identity(strings.TrimSpace(secretKey)); err == nil {
				addSalt(identity.Recipient().String())
			}
		}

		parts := strings.Split(cleanKey, "/")
		var candidateObfKeys []string
		seenObf := make(map[string]bool)
		addObf := func(k string) {
			if k != "" && !seenObf[k] {
				seenObf[k] = true
				candidateObfKeys = append(candidateObfKeys, k)
			}
		}

		for _, salt := range salts {
			if len(parts) > 1 {
				ns1 := parts[0]
				tName1 := strings.Join(parts[1:], "/")
				addObf(config.ObfuscatedCloudKey(ns1, tName1, salt))
			}
			if dirScope != "." && dirScope != "" {
				addObf(config.ObfuscatedCloudKey(dirScope, baseName, salt))
			}
			addObf(config.ObfuscatedCloudKey("", cleanKey, salt))
		}

		for _, obfKey := range candidateObfKeys {
			aObj, mObj, err := findObjectsByPrefix(ctx, prov, obfKey)
			if err == nil && aObj != "" {
				return aObj, mObj, nil
			}
		}
	}

	return "", "", fmt.Errorf("archive not found for key '%s'", targetKey)
}

func findObjectsByPrefix(ctx context.Context, prov storage.Provider, prefix string) (string, string, error) {
	objects, err := prov.List(ctx, prefix)
	if err != nil {
		return "", "", err
	}

	var archiveObj, metaObj string
	for _, obj := range objects {
		cleanName := strings.TrimPrefix(obj.Name, "archives/")
		if strings.HasPrefix(cleanName, prefix+".tar") {
			archiveObj = cleanName
		} else if strings.HasPrefix(cleanName, prefix+".meta") {
			metaObj = cleanName
		}
	}
	return archiveObj, metaObj, nil
}

// openArchiveStream creates a decrypted, decompressed tar reader over the remote archive
func openArchiveStream(ctx context.Context, prov storage.Provider, archiveObj string, secretKey string) (*tar.Reader, io.Closer, error) {
	rawReader, err := prov.NewReader(ctx, archiveObj)
	if err != nil {
		// Fallback: try without .age if looking for .age, or with .age if not
		altObj := archiveObj
		if strings.HasSuffix(archiveObj, ".age") {
			altObj = strings.TrimSuffix(archiveObj, ".age")
		} else {
			altObj = archiveObj + ".age"
		}
		var err2 error
		rawReader, err2 = prov.NewReader(ctx, altObj)
		if err2 != nil {
			return nil, nil, fmt.Errorf("failed to open archive stream for '%s': %w", archiveObj, err)
		}
		archiveObj = altObj
	}

	var closers []io.Closer
	closers = append(closers, rawReader)

	var decompressReader io.Reader = rawReader
	if strings.HasSuffix(archiveObj, ".age") {
		if secretKey == "" {
			_ = rawReader.Close()
			return nil, nil, fmt.Errorf("archive '%s' is encrypted with Age: private secret key required", archiveObj)
		}
		decReader, err := crypto.DecryptStream(rawReader, secretKey)
		if err != nil {
			_ = rawReader.Close()
			return nil, nil, fmt.Errorf("decryption failed for '%s': %w", archiveObj, err)
		}
		closers = append(closers, decReader)
		decompressReader = decReader
	}

	zstdReader, err := zstd.NewReader(decompressReader)
	if err != nil {
		for i := len(closers) - 1; i >= 0; i-- {
			_ = closers[i].Close()
		}
		return nil, nil, fmt.Errorf("failed to initialize zstd decompressor: %w", err)
	}

	cleanup := &multiCloser{closers: closers, zstdDec: zstdReader}
	return tar.NewReader(zstdReader), cleanup, nil
}

type multiCloser struct {
	closers []io.Closer
	zstdDec *zstd.Decoder
}

func (m *multiCloser) Close() error {
	if m.zstdDec != nil {
		m.zstdDec.Close()
	}
	var firstErr error
	for i := len(m.closers) - 1; i >= 0; i-- {
		if m.closers[i] != nil {
			if err := m.closers[i].Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// InspectArchive inspects the contents of a remote archive in memory without extracting to disk
func InspectArchive(ctx context.Context, prov storage.Provider, canonicalKey string, secretKey string, pattern string, extraSalts ...string) ([]ArchiveEntry, *ArchiveMetadata, error) {
	archiveObj, metaObj, err := locateRemoteArchive(ctx, prov, canonicalKey, secretKey, extraSalts...)
	if err != nil {
		return nil, nil, err
	}

	// Fetch sidecar metadata if available
	var meta *ArchiveMetadata
	if metaObj != "" {
		if metaR, err := prov.NewReader(ctx, metaObj); err == nil {
			meta, _ = ReadMetadata(metaR, secretKey, strings.HasSuffix(metaObj, ".age"))
			_ = metaR.Close()
		}
	}

	tr, closer, err := openArchiveStream(ctx, prov, archiveObj, secretKey)
	if err != nil {
		return nil, meta, err
	}
	defer closer.Close()

	var entries []ArchiveEntry
	cleanPattern := strings.TrimSpace(pattern)

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, meta, fmt.Errorf("corrupt tar stream in '%s': %w", archiveObj, err)
		}

		cleanName := filepath.ToSlash(filepath.Clean(header.Name))
		cleanName = strings.TrimPrefix(cleanName, "./")

		if cleanPattern != "" {
			matched, err := path.Match(cleanPattern, cleanName)
			if err == nil && !matched {
				matchedBase, _ := path.Match(cleanPattern, path.Base(cleanName))
				if !matchedBase {
					continue
				}
			}
		}

		entry := ArchiveEntry{
			Name:        cleanName,
			Size:        header.Size,
			Mode:        header.FileInfo().Mode(),
			ModTime:     header.ModTime,
			IsDir:       header.Typeflag == tar.TypeDir || strings.HasSuffix(cleanName, "/"),
			IsGitBundle: cleanName == ".castor/repo.bundle",
		}
		entries = append(entries, entry)
	}

	return entries, meta, nil
}

// CatFileFromArchive streams a single file from the remote archive directly to the provided writer,
// terminating the network stream immediately once the file is fully transferred.
func CatFileFromArchive(ctx context.Context, prov storage.Provider, canonicalKey string, targetFilePath string, secretKey string, w io.Writer, extraSalts ...string) (*tar.Header, error) {
	archiveObj, _, err := locateRemoteArchive(ctx, prov, canonicalKey, secretKey, extraSalts...)
	if err != nil {
		return nil, err
	}

	tr, closer, err := openArchiveStream(ctx, prov, archiveObj, secretKey)
	if err != nil {
		return nil, err
	}
	defer closer.Close()

	normTarget := filepath.ToSlash(filepath.Clean(targetFilePath))
	normTarget = strings.TrimPrefix(normTarget, "./")
	normTarget = strings.TrimPrefix(normTarget, "/")

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("error reading archive stream: %w", err)
		}

		cleanName := filepath.ToSlash(filepath.Clean(header.Name))
		cleanName = strings.TrimPrefix(cleanName, "./")
		cleanName = strings.TrimPrefix(cleanName, "/")

		if cleanName == normTarget {
			if _, err := io.Copy(w, tr); err != nil {
				return nil, fmt.Errorf("failed to stream file content: %w", err)
			}
			return header, nil
		}
	}

	return nil, fmt.Errorf("file '%s' not found in archive '%s'", targetFilePath, canonicalKey)
}
