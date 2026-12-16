package cli

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/klauspost/compress/zstd"
	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/crypto"
	"github.com/ostamand/castor/internal/engine"
	"github.com/ostamand/castor/internal/storage"
	"github.com/ostamand/castor/internal/tui"
	"github.com/spf13/cobra"
)

var (
	verifyNamespace string
	verifyDest      string
	verifySecretKey string
)

var verifyCmd = &cobra.Command{
	Use:     "verify [target]",
	Aliases: []string{"check"},
	Short:   "Verify archive integrity and decryptability in-memory",
	Long: `Streams down the remote archive, tests Age decryption and decompression in-memory,
and verifies the ciphertext SHA-256 against the sidecar metadata manifest without unpacking to disk.`,
	Example: `  castor verify
  castor verify myproject
  castor verify -k AGE-SECRET-KEY-1...`,
	RunE: runVerify,
}

func init() {
	verifyCmd.Flags().StringVarP(&verifyNamespace, "namespace", "s", "", "Namespace to inspect")
	verifyCmd.Flags().StringVar(&verifyDest, "dest", "", "Specific destination to verify against")
	verifyCmd.Flags().StringVarP(&verifySecretKey, "key", "k", "", "Age private secret key or export CASTOR_AGE_KEY")
}

func runVerify(cmd *cobra.Command, args []string) error {
	ctx := context.Background()
	configPath := cfgPath
	if configPath == "" {
		configPath = config.DefaultConfigPath()
	}

	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	targetNamespace := cfg.Namespace
	if verifyNamespace != "" {
		targetNamespace = verifyNamespace
	}

	dest, err := resolveSingleDestination(cfg, verifyDest, false)
	if err != nil {
		return err
	}

	prov, err := storage.NewProviderFromConfig(ctx, dest)
	if err != nil {
		return fmt.Errorf("failed to connect to provider '%s': %w", dest.Name, err)
	}
	defer prov.Close()

	// Resolve secret key (flag -> env -> key file -> interactive prompt)
	secretKey, err := resolveSecretKey(verifySecretKey, cfg, false, true)
	if err != nil {
		return err
	}

	// Identify targets to verify
	var targetsToVerify []string
	if len(args) > 0 {
		targetsToVerify = []string{args[0]}
	} else {
		for _, t := range cfg.Targets {
			key := config.CanonicalCloudKey(targetNamespace, t.Name)
			targetsToVerify = append(targetsToVerify, key)
		}
	}

	if len(targetsToVerify) == 0 {
		fmt.Println("No targets to verify.")
		return nil
	}

	fmt.Printf("🦫 Castor · Verifying %d archive(s) in '%s' (Namespace: %s)...\n\n",
		len(targetsToVerify), dest.Name, targetNamespace)

	salts := configSalts(cfg)
	failures := 0

	for _, rawTarget := range targetsToVerify {
		targetKey := config.ResolveCanonicalKey(rawTarget, targetNamespace, cfg.Targets)

		archiveObj, metaObj, err := engine.LocateRemoteArchive(ctx, prov, targetKey, secretKey, salts...)
		if err != nil {
			fmt.Printf("✖ %s: not found in cloud (%v)\n", targetKey, err)
			failures++
			continue
		}

		// 1. Read and validate sidecar metadata when present
		var meta *engine.ArchiveMetadata
		if metaObj != "" {
			metaR, openErr := prov.NewReader(ctx, metaObj)
			if openErr != nil {
				fmt.Printf("✖ %s: failed to open sidecar metadata '%s': %v\n", targetKey, metaObj, openErr)
				failures++
				continue
			}
			parsedMeta, readErr := engine.ReadMetadata(metaR, secretKey, strings.HasSuffix(metaObj, ".age"))
			_ = metaR.Close()
			if readErr != nil {
				fmt.Printf("✖ %s: failed to read/decrypt sidecar metadata '%s': %v\n", targetKey, metaObj, readErr)
				failures++
				continue
			}
			meta = parsedMeta
		}

		// 2. Stream and verify archive
		rawReader, err := prov.NewReader(ctx, archiveObj)
		if err != nil {
			fmt.Printf("✖ %s: failed to open remote archive '%s': %v\n", targetKey, archiveObj, err)
			failures++
			continue
		}

		hasher := sha256.New()
		teeReader := io.TeeReader(rawReader, hasher)

		var decompressReader io.Reader = teeReader
		var decCloser io.Closer
		if strings.HasSuffix(archiveObj, ".age") {
			decReader, err := crypto.DecryptStream(teeReader, secretKey)
			if err != nil {
				rawReader.Close()
				fmt.Printf("✖ %s: Age decryption failed: %v\n", targetKey, err)
				failures++
				continue
			}
			decCloser = decReader
			decompressReader = decReader
		}

		zstdReader, err := zstd.NewReader(decompressReader)
		if err != nil {
			if decCloser != nil {
				_ = decCloser.Close()
			}
			rawReader.Close()
			fmt.Printf("✖ %s: zstd decompression failed: %v\n", targetKey, err)
			failures++
			continue
		}

		// Validate tar stream
		tr := tar.NewReader(zstdReader)
		entriesCount := 0
		var tarErr error
		for {
			_, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				tarErr = err
				break
			}
			entriesCount++
		}

		// Drain zstd, Age decryptor, and raw ciphertext to EOF so zstd frame checksums,
		// final Age AEAD chunk authentication, and full SHA-256 are all verified.
		var drainErr error
		if tarErr == nil {
			if _, err := io.Copy(io.Discard, zstdReader); err != nil {
				drainErr = fmt.Errorf("zstd trailer verification failed: %w", err)
			}
		}
		if tarErr == nil && drainErr == nil && decCloser != nil {
			if _, err := io.Copy(io.Discard, decompressReader); err != nil {
				drainErr = fmt.Errorf("Age stream authentication failed: %w", err)
			}
		}
		if tarErr == nil && drainErr == nil {
			if _, err := io.Copy(io.Discard, teeReader); err != nil {
				drainErr = fmt.Errorf("archive stream read failed: %w", err)
			}
		}

		zstdReader.Close()
		if decCloser != nil {
			_ = decCloser.Close()
		}
		rawReader.Close()

		if tarErr != nil {
			fmt.Printf("✖ %s: corrupt tar structure: %v\n", targetKey, tarErr)
			failures++
			continue
		}
		if drainErr != nil {
			fmt.Printf("✖ %s: %v\n", targetKey, drainErr)
			failures++
			continue
		}

		shaSum := hex.EncodeToString(hasher.Sum(nil))
		shaStatus := "no sidecar SHA"
		if meta != nil && meta.Payload.ArchiveSHA256 != "" {
			if !strings.EqualFold(shaSum, meta.Payload.ArchiveSHA256) {
				fmt.Printf("✖ %s: SHA-256 mismatch! (computed: %s, expected: %s)\n",
					targetKey, engine.ShortCommit(shaSum), engine.ShortCommit(meta.Payload.ArchiveSHA256))
				failures++
				continue
			}
			shaStatus = "SHA-256 verified"
		}

		successMsg := fmt.Sprintf("✔ %-36s Decrypted · %s · %d entries · %s",
			targetKey, shaStatus, entriesCount, lipgloss.NewStyle().Foreground(tui.ColorSuccess).Render("100% HEALTHY"))
		fmt.Println(successMsg)
	}

	if failures > 0 {
		return fmt.Errorf("%d of %d archive(s) failed verification", failures, len(targetsToVerify))
	}

	return nil
}
