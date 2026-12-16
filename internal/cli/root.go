package cli

import (
	"fmt"
	"os"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"
)

var (
	cfgPath string
	verbose bool
	jsonOut bool
	noTUI   bool
)

// version is overridden at release build time via -ldflags "-X github.com/ostamand/castor/internal/cli.version=..."
var version = ""

// currentVersion resolves the active CLI version from ldflags first, then Go module build info, falling back to "dev".
func currentVersion() string {
	if v := strings.TrimPrefix(strings.TrimSpace(version), "v"); v != "" {
		return v
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return strings.TrimPrefix(info.Main.Version, "v")
	}
	return "dev"
}

// RootCmd is the primary CLI command for Castor
var RootCmd = &cobra.Command{
	Use:   "castor",
	Short: "🦫 Castor — Fast, encrypted cloud archiving for developers",
	Long: `🦫 Castor (Castor canadensis)
Nature's engineer and lodge builder.

Castor protects your code and project workspaces by compressing, encrypting,
and streaming them directly into cloud storage — keeping your work safe without slowing you down.`,
	Version: currentVersion(),
}

func init() {
	RootCmd.PersistentFlags().StringVarP(&cfgPath, "config", "c", "", "Path to config file (default: ~/.config/castor/config.toml)")
	RootCmd.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "Enable verbose debug output")
	RootCmd.PersistentFlags().BoolVar(&jsonOut, "json", false, "Output results in structured JSON format")
	RootCmd.PersistentFlags().BoolVar(&noTUI, "no-tui", false, "Disable interactive TUI formatting and spinners")

	RootCmd.AddCommand(initCmd)
	RootCmd.AddCommand(addCmd)
	RootCmd.AddCommand(removeCmd)
	RootCmd.AddCommand(pushCmd)
	RootCmd.AddCommand(pullCmd)
	RootCmd.AddCommand(lsCmd)
	RootCmd.AddCommand(statusCmd)
	RootCmd.AddCommand(diffCmd)
	RootCmd.AddCommand(inspectCmd)
	RootCmd.AddCommand(catCmd)
	RootCmd.AddCommand(verifyCmd)
	RootCmd.AddCommand(pruneCmd)
	RootCmd.AddCommand(authCmd)
	RootCmd.AddCommand(scheduleCmd)
	RootCmd.AddCommand(doctorCmd)
	RootCmd.AddCommand(upgradeCmd)
	RootCmd.AddCommand(uninstallCmd)
	RootCmd.AddCommand(configCmd)
	RootCmd.AddCommand(mvCmd)
	RootCmd.AddCommand(destinationCmd)
}

// Execute runs the root command
func Execute() {
	if err := RootCmd.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
