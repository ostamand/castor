package cli

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/storage"
	"github.com/ostamand/castor/internal/tui"
	"github.com/spf13/cobra"
)

var (
	pruneDryRun bool
	pruneYes    bool
)

var pruneCmd = &cobra.Command{
	Use:     "prune",
	Aliases: []string{"gc"},
	Short:   "Interactively remove cloud archives no longer registered in config.toml",
	Long:    "Discovers orphaned remote archives that were removed from config.toml and safely garbage-collects them.",
	Example: `  castor prune
  castor prune -n
  castor prune -y`,
	RunE:    runPrune,
}

func init() {
	pruneCmd.Flags().BoolVarP(&pruneDryRun, "dry-run", "n", false, "List orphaned archives without deleting")
	pruneCmd.Flags().BoolVarP(&pruneYes, "yes", "y", false, "Confirm deletion without interactive prompt")
}

func runPrune(cmd *cobra.Command, args []string) error {
	defer func() {
		pruneDryRun = false
		pruneYes = false
	}()
	ctx := context.Background()
	configPath := cfgPath
	if configPath == "" {
		configPath = config.DefaultConfigPath()
	}

	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	statePath := config.StatePathForConfig(configPath)
	state, err := config.LoadState(statePath)
	if err != nil {
		return fmt.Errorf("failed to load state: %w", err)
	}

	if len(cfg.Destinations) == 0 {
		return fmt.Errorf("no cloud destinations configured")
	}

	// Active targets set (canonical, active obfuscated, legacy public-key obfuscated, and recorded state keys)
	validKeys := make(map[string]bool)
	salts := configSalts(cfg)
	for _, t := range cfg.Targets {
		canon := config.CanonicalCloudKey(cfg.Namespace, t.Name)
		validKeys[canon] = true
		validKeys[config.TargetCloudKey(cfg, t)] = true
		for _, s := range salts {
			validKeys[config.ObfuscatedCloudKey(cfg.Namespace, t.Name, s)] = true
		}
		if ts, ok := state.GetTarget(canon); ok && ts.CloudKey != "" {
			validKeys[ts.CloudKey] = true
		}
	}

	// Connect to active providers
	providers := make(map[string]storage.Provider)
	for _, dest := range cfg.ActiveDestinations() {
		p, initErr := storage.NewProviderFromConfig(ctx, dest)
		if initErr == nil {
			defer p.Close()
			providers[dest.Name] = p
		}
	}

	// Identify orphaned archives across destinations
	type orphanObj struct {
		canonicalKey string
		displayKey   string
		archivePath  string
		metaPath     string
		destName     string
		size         int64
	}

	var orphans []orphanObj
	for destName, prov := range providers {
		objects, err := prov.List(ctx, cfg.Namespace)
		if err != nil {
			continue
		}

		for _, obj := range objects {
			if strings.HasSuffix(obj.Name, ".meta.json") || strings.HasSuffix(obj.Name, ".meta.json.age") {
				continue
			}

			cleanKey := strings.TrimPrefix(obj.Name, "archives/")
			cleanKey = strings.TrimSuffix(cleanKey, ".tar.zst.age")
			cleanKey = strings.TrimSuffix(cleanKey, ".tar.zst")
			cleanKey = strings.TrimSuffix(cleanKey, ".tar.xz.age")
			cleanKey = strings.TrimSuffix(cleanKey, ".tar.xz")

			if !validKeys[cleanKey] {
				dirScope := path.Dir(cleanKey)
				baseName := path.Base(cleanKey)
				metaObj := path.Join(dirScope, baseName+".meta.json.age")

				displayKey := cleanKey
				if strings.Contains(cleanKey, "/vault/") || strings.HasPrefix(cleanKey, "vault/") {
					for k, v := range state.Targets {
						if v.CloudKey == cleanKey {
							displayKey = fmt.Sprintf("%s (%s)", cleanKey, path.Base(k))
							break
						}
					}
				}

				orphans = append(orphans, orphanObj{
					canonicalKey: cleanKey,
					displayKey:   displayKey,
					archivePath:  obj.Name,
					metaPath:     metaObj,
					destName:     destName,
					size:         obj.Size,
				})
			}
		}
	}

	if len(orphans) == 0 {
		fmt.Println("✔ No orphaned archives found in cloud storage. Everything is clean!")
		return nil
	}

	fmt.Printf("⚠️  Found %d orphaned archive(s) no longer registered in config.toml:\n\n", len(orphans))
	var rows [][]string
	var totalReclaim int64
	for _, o := range orphans {
		rows = append(rows, []string{o.displayKey, o.destName, tui.FormatBytes(o.size)})
		totalReclaim += o.size
	}
	fmt.Println(tui.RenderTable([]string{"Orphan Key", "Destination", "Size"}, rows))
	fmt.Printf("\nTotal space to reclaim: %s\n", tui.FormatBytes(totalReclaim))

	if pruneDryRun {
		fmt.Println("\n[DRY-RUN] No archives were deleted.")
		return nil
	}

	confirmed := pruneYes
	if !confirmed {
		confirmed, err = tui.ConfirmPrompt(
			"Permanently delete orphaned archives?",
			fmt.Sprintf("This will permanently remove %d archives and free %s.", len(orphans), tui.FormatBytes(totalReclaim)),
			false,
		)
		if err != nil || !confirmed {
			fmt.Println("Prune cancelled.")
			return nil
		}
	}

	// Execute deletion
	deletedCount := 0
	for _, o := range orphans {
		prov, ok := providers[o.destName]
		if !ok {
			continue
		}
		_ = prov.Delete(ctx, o.archivePath)
		_ = prov.Delete(ctx, o.metaPath)
		state.DeleteTarget(o.canonicalKey)
		for k, v := range state.Targets {
			if v.CloudKey == o.canonicalKey {
				state.DeleteTarget(k)
			}
		}
		deletedCount++
	}

	_ = config.SaveState(statePath, state)

	fmt.Println()
	fmt.Println(lipgloss.NewStyle().Foreground(tui.ColorSuccess).Bold(true).Render(
		fmt.Sprintf("✔ Pruned %d orphaned archive(s) across all destinations!", deletedCount),
	))

	return nil
}
