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
	"golang.org/x/term"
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
	if len(cfg.Destinations) == 0 {
		return fmt.Errorf("no cloud destinations configured in config.toml")
	}

	var activeDest *config.DestinationConfig
	for _, d := range cfg.Destinations {
		if pullDest == "" || d.Name == pullDest {
			activeDest = &d
			break
		}
	}
	if activeDest == nil {
		if strings.HasPrefix(pullDest, "/") || strings.HasPrefix(pullDest, "~") || strings.HasPrefix(pullDest, ".") {
			return fmt.Errorf("'%s' is a local folder path, but '--dest' selects a cloud storage provider from config.toml (e.g. 'google-drive')\n💡 Use '--to %s' to specify the local restore directory", pullDest, pullDest)
		}
		return fmt.Errorf("cloud destination '%s' not found in config", pullDest)
	}

	prov, err := storage.NewProviderFromConfig(ctx, *activeDest)
	if err != nil {
		return fmt.Errorf("failed to connect to provider '%s': %w", activeDest.Name, err)
	}
	defer prov.Close()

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

		salt := ""
		if len(cfg.Security.AgePublicKeys) > 0 {
			salt = cfg.Security.AgePublicKeys[0]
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
				for _, t := range cfg.Targets {
					obfKey := config.ObfuscatedCloudKey(targetNamespace, t.Name, salt)
					if cleanKey == obfKey {
						displayName = config.CanonicalCloudKey(targetNamespace, t.Name) + " [vault]"
						break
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
	salt := ""
	if len(cfg.Security.AgePublicKeys) > 0 {
		salt = cfg.Security.AgePublicKeys[0]
	}
	for _, t := range cfg.Targets {
		tCanon := config.CanonicalCloudKey(targetNamespace, t.Name)
		tObf := config.ObfuscatedCloudKey(targetNamespace, t.Name, salt)
		if t.Name == cleanSelected || filepath.Base(t.Name) == cleanSelected || tCanon == cleanSelected || tObf == cleanSelected || tCanon == canonicalKey {
			matchedTarget = &t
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
	if _, err := os.Stat(destPath); err == nil && !pullForce {
		fmt.Printf("\n⚠️  Destination directory '%s' already exists!\n", destPath)
		action, err := tui.ConflictResolutionPrompt(path.Base(destPath), "Local directory already exists on disk")
		if err != nil || action == 3 {
			fmt.Println("Restore aborted to protect existing files.")
			return nil
		}
		if action == 1 {
			destPath = destPath + "-restored"
			fmt.Printf("Restoring to alternate directory: %s\n", destPath)
		}
	}

	// Prompt for Age secret key if needed
	secretKey := pullSecretKey
	if secretKey == "" {
		secretKey = os.Getenv("CASTOR_AGE_KEY")
	}
	if secretKey == "" && cfg.Security.Encrypt {
		fmt.Print("🔑 Enter Age Secret Key (AGE-SECRET-KEY-1...): ")
		keyBytes, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		if err != nil {
			return fmt.Errorf("failed to read secret key: %w", err)
		}
		secretKey = strings.TrimSpace(string(keyBytes))
	}

	fmt.Printf("\n🦫 Castor · Restoring '%s' into '%s'...\n", canonicalKey, destPath)

	res, err := engine.RestoreArchive(ctx, prov, canonicalKey, destPath, secretKey, pullForce)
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
