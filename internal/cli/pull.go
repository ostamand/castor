package cli

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/engine"
	"github.com/ostamand/castor/internal/storage"
	"github.com/ostamand/castor/internal/sysinfo"
	"github.com/ostamand/castor/internal/tui"
	"github.com/spf13/cobra"
)

var (
	pullNamespace string
	pullToDir     string
	pullForce     bool
	pullDest      string
	pullSecretKey string
)

var pullCmd = &cobra.Command{
	Use:     "pull [target]",
	Aliases: []string{"retrieve"},
	Short:   "Decrypt and restore an archive from cloud storage",
	Long: `Streams down, decrypts in memory, and unpacks an archive into your workspace.
If the target is a Git repository, committed history, stashes, and working tree files are 100% reconstituted.`,
	Example: `  castor pull myproject
  castor pull myproject --to ~/restore
  castor pull myproject --dest google-drive
  castor pull myproject -k AGE-SECRET-KEY-1...`,
	RunE: runPull,
}

func init() {
	pullCmd.Flags().StringVarP(&pullNamespace, "namespace", "s", "", "Namespace to restore from (default: current namespace)")
	pullCmd.Flags().StringVar(&pullToDir, "to", "", "Parent directory to restore into (e.g. --to ~/Work restores to ~/Work/<target>)")
	pullCmd.Flags().StringVar(&pullToDir, "dir", "", "Alias for --to")
	_ = pullCmd.Flags().MarkHidden("dir")
	pullCmd.Flags().BoolVarP(&pullForce, "force", "f", false, "Overwrite existing destination files without prompt")
	pullCmd.Flags().StringVar(&pullDest, "dest", "", "Cloud storage destination name from config (e.g. 'google-drive')")
	pullCmd.Flags().StringVarP(&pullSecretKey, "key", "k", "", "Age private secret key (AGE-SECRET-KEY-1...) or set CASTOR_AGE_KEY")
}

func runPull(cmd *cobra.Command, args []string) error {
	ctx := context.Background()
	configPath := cfgPath
	if configPath == "" {
		configPath = config.DefaultConfigPath()
	}

	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	targetNamespace := cfg.Namespace
	if pullNamespace != "" {
		targetNamespace = pullNamespace
	}

	// Initialize selected destination provider
	activeDest, err := resolveSingleDestination(cfg, pullDest, true)
	if err != nil {
		return err
	}

	prov, err := storage.NewProviderFromConfig(ctx, activeDest)
	if err != nil {
		return fmt.Errorf("failed to connect to provider '%s': %w", activeDest.Name, err)
	}
	defer prov.Close()

	salts := configSalts(cfg)

	var selectedTarget string
	if len(args) > 0 {
		selectedTarget = args[0]
	} else {
		// Launch interactive archive picker
		fmt.Printf("🦫 Castor · Browsing archives in '%s' (%s)...\n", activeDest.Name, targetNamespace)
		objects, err := prov.List(ctx, targetNamespace)
		if err != nil {
			return fmt.Errorf("failed to list remote archives: %w", err)
		}

		var items []tui.ArchiveItem
		for _, obj := range objects {
			if strings.HasSuffix(obj.Name, ".meta.json") || strings.HasSuffix(obj.Name, ".meta.json.age") {
				continue
			}
			cleanKey := strings.TrimPrefix(obj.Name, "archives/")
			cleanKey = strings.TrimSuffix(cleanKey, ".tar.zst.age")
			cleanKey = strings.TrimSuffix(cleanKey, ".tar.zst")
			cleanKey = strings.TrimSuffix(cleanKey, ".tar.xz.age")
			cleanKey = strings.TrimSuffix(cleanKey, ".tar.xz")

			displayName := cleanKey
			// If key is in vault/, try to map to human-readable target name from config
			if strings.Contains(cleanKey, "/vault/") || strings.HasPrefix(cleanKey, "vault/") {
			targetLoop:
				for _, t := range cfg.Targets {
					for _, s := range salts {
						if cleanKey == config.ObfuscatedCloudKey(targetNamespace, t.Name, s) {
							displayName = config.CanonicalCloudKey(targetNamespace, t.Name) + " [vault]"
							break targetLoop
						}
					}
				}
			}

			items = append(items, tui.ArchiveItem{
				CanonicalKey: displayName,
				ArchiveName:  path.Base(obj.Name),
				Namespace:    targetNamespace,
				Size:         obj.Size,
				Updated:      obj.Updated,
				Status:       "Healthy",
			})
		}

		if len(items) == 0 {
			fmt.Println("No archives found in cloud storage.")
			return nil
		}

		chosen, err := tui.RunArchivePicker(items, targetNamespace)
		if err != nil || chosen == nil {
			fmt.Println("Restore cancelled.")
			return nil
		}
		selectedTarget = strings.TrimSuffix(chosen.CanonicalKey, " [vault]")
	}

	// Canonical key resolution
	cleanSelected := strings.TrimSuffix(config.CleanArchiveKey(strings.TrimSpace(selectedTarget)), " [vault]")
	canonicalKey := config.ResolveCanonicalKey(cleanSelected, targetNamespace, cfg.Targets)

	// Check if matching target exists in config to determine restore directory
	var matchedTarget *config.TargetConfig
	for _, t := range cfg.Targets {
		tCanon := config.CanonicalCloudKey(targetNamespace, t.Name)
		matchedObf := false
		for _, s := range salts {
			if config.ObfuscatedCloudKey(targetNamespace, t.Name, s) == cleanSelected {
				matchedObf = true
				break
			}
		}
		if t.Name == cleanSelected || filepath.Base(t.Name) == cleanSelected || tCanon == cleanSelected || matchedObf || tCanon == canonicalKey {
			tCopy := t
			matchedTarget = &tCopy
			canonicalKey = tCanon
			break
		}
	}

	// Determine restore destination directory
	destPath := pullToDir
	if destPath != "" {
		// --to specifies a parent directory; append the target basename
		destPath = sysinfo.ExpandHome(destPath)
		baseFolder := path.Base(canonicalKey)
		if matchedTarget != nil {
			baseFolder = path.Base(matchedTarget.Name)
		}
		destPath = filepath.Join(destPath, baseFolder)
	} else if matchedTarget != nil {
		destPath = sysinfo.ExpandHome(matchedTarget.Path)
	} else {
		// Restore relative to current directory
		baseFolder := path.Base(canonicalKey)
		destPath = filepath.Join(".", baseFolder)
	}
	destPath, _ = filepath.Abs(destPath)

	// Local collision protection
	overwrite := pullForce
	if _, err := os.Stat(destPath); err == nil && !overwrite {
		if noTUI || !tui.IsTTY() {
			return fmt.Errorf("destination directory '%s' already exists (pass --force to overwrite or --to <dir> to restore elsewhere)", destPath)
		}
		fmt.Printf("\n⚠️  Destination directory '%s' already exists!\n", destPath)
		action, err := tui.ConflictResolutionPrompt(path.Base(destPath), "Local directory already exists on disk")
		if err != nil {
			return fmt.Errorf("conflict resolution cancelled: %w", err)
		}
		if action == 3 {
			fmt.Println("Restore aborted to protect existing files.")
			return nil
		}
		if action == 1 {
			candidate := destPath + "-restored"
			for idx := 2; ; idx++ {
				if _, statErr := os.Stat(candidate); os.IsNotExist(statErr) {
					break
				}
				candidate = fmt.Sprintf("%s-restored-%d", destPath, idx)
			}
			destPath = candidate
			fmt.Printf("Restoring to alternate directory: %s\n", destPath)
		} else if action == 2 {
			overwrite = true
		}
	}

	// Resolve Age secret key (flag -> env -> key file -> interactive prompt)
	secretKey, err := resolveSecretKey(pullSecretKey, cfg, false, true)
	if err != nil {
		return err
	}

	fmt.Printf("\n🦫 Castor · Restoring '%s' into '%s'...\n", canonicalKey, destPath)

	res, err := engine.RestoreArchive(ctx, prov, canonicalKey, destPath, secretKey, overwrite, salts...)
	if err != nil {
		return fmt.Errorf("restore failed: %w", err)
	}

	fmt.Println(lipgloss.NewStyle().Foreground(tui.ColorSuccess).Bold(true).Render("✔ Successfully restored!"))
	fmt.Printf("  • Destination: %s\n", res.DestDir)
	fmt.Printf("  • Files Unpacked: %d (%s)\n", res.FilesPushed, tui.FormatBytes(res.BytesPushed))
	fmt.Printf("  • Duration: %s\n", res.Duration.Round(time.Millisecond))
	if res.GitRestored {
		fmt.Printf("  • Git: %s\n", lipgloss.NewStyle().Foreground(tui.ColorAccent).Render("Reconstituted repository from bundle"))
	}
	if res.SHAMatched {
		fmt.Printf("  • Integrity: %s\n", lipgloss.NewStyle().Foreground(tui.ColorSuccess).Render("Ciphertext SHA-256 verified against sidecar"))
	}

	return nil
}
