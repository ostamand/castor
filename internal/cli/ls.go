package cli

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/storage"
	"github.com/ostamand/castor/internal/tui"
	"github.com/spf13/cobra"
)

var (
	lsNamespace     string
	lsAllNamespaces bool
	lsDest          string
	lsInteractive   bool
)

var lsCmd = &cobra.Command{
	Use:     "ls",
	Aliases: []string{"list"},
	Short:   "List cloud archives, sizes, and backup dates",
	Long:    "Displays all backed-up project archives across your cloud destinations.",
	Example: `  castor ls
  castor ls --dest google-drive
  castor ls --all-namespaces`,
	RunE:    runLs,
}

func init() {
	lsCmd.Flags().StringVarP(&lsNamespace, "namespace", "s", "", "List archives for a specific namespace")
	lsCmd.Flags().BoolVar(&lsAllNamespaces, "all-namespaces", false, "List archives across all namespaces")
	lsCmd.Flags().StringVar(&lsDest, "dest", "", "Filter to a specific storage destination")
	lsCmd.Flags().BoolVarP(&lsInteractive, "interactive", "i", false, "Open an interactive archive browser")
}

func runLs(cmd *cobra.Command, args []string) error {
	ctx := context.Background()
	configPath := cfgPath
	if configPath == "" {
		configPath = config.DefaultConfigPath()
	}

	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	dest, err := resolveSingleDestination(cfg, lsDest, false)
	if err != nil {
		return err
	}

	prov, err := storage.NewProviderFromConfig(ctx, dest)
	if err != nil {
		return fmt.Errorf("failed to connect to '%s': %w", dest.Name, err)
	}
	defer prov.Close()

	prefix := cfg.Namespace
	if lsAllNamespaces {
		prefix = ""
	} else if lsNamespace != "" {
		prefix = lsNamespace
	}

	objects, err := prov.List(ctx, prefix)
	if err != nil {
		return fmt.Errorf("failed to list archives: %w", err)
	}

	if len(objects) == 0 {
		fmt.Printf("No archives found in destination '%s' (prefix: '%s').\n", dest.Name, prefix)
		return nil
	}

	var rows [][]string
	var items []tui.ArchiveItem

	salts := configSalts(cfg)

	for _, obj := range objects {
		if strings.HasSuffix(obj.Name, ".meta.json") || strings.HasSuffix(obj.Name, ".meta.json.age") {
			continue // Hide raw sidecars from primary listing
		}

		cleanKey := config.CleanArchiveKey(obj.Name)
		targetName := path.Base(cleanKey)
		for _, t := range cfg.Targets {
			tKey := config.CanonicalCloudKey(cfg.Namespace, t.Name)
			obfMatched := config.TargetCloudKey(cfg, t) == cleanKey
			if !obfMatched {
				for _, s := range salts {
					if config.ObfuscatedCloudKey(cfg.Namespace, t.Name, s) == cleanKey {
						obfMatched = true
						break
					}
				}
			}
			if tKey == cleanKey || obfMatched || (t.Name != "" && (t.Name == targetName || path.Base(t.Name) == targetName)) {
				if t.Name != "" {
					targetName = t.Name
				}
				break
			}
		}

		tier := obj.StorageClass
		if tier == "" {
			tier = "STANDARD"
		}

		rows = append(rows, []string{
			targetName,
			cleanKey,
			tui.FormatBytes(obj.Size),
			obj.Updated.Format("2006-01-02 15:04"),
			tier,
		})

		items = append(items, tui.ArchiveItem{
			CanonicalKey: cleanKey,
			ArchiveName:  targetName,
			Namespace:    cfg.Namespace,
			Size:         obj.Size,
			Updated:      obj.Updated,
			Status:       "Healthy",
		})
	}

	if lsInteractive && tui.IsTTY() {
		_, _ = tui.RunArchivePicker(items, cfg.Namespace)
		return nil
	}

	fmt.Printf("🦫 Castor · Archives in '%s' (%d archives):\n\n", dest.Name, len(rows))
	table := tui.RenderTable([]string{"Target", "Cloud Key", "Size", "Last Pushed (UTC)", "Storage Tier"}, rows)
	fmt.Println(table)

	return nil
}
