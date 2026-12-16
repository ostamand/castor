package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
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
	pushDryRun bool
	pushForce  bool
	pushWorkers int
	pushDest   string
)

var pushCmd = &cobra.Command{
	Use:     "push [target]",
	Aliases: []string{"backup"},
	Short:   "Back up changed projects to your cloud storage",
	Long: `Packages, encrypts, and streams your project workspaces directly
to your configured cloud storage destinations.`,
	Example: `  castor push
  castor push myproject
  castor push -n
  castor push --force
  castor push --dest google-drive`,
	RunE: runPush,
}

func init() {
	pushCmd.Flags().BoolVarP(&pushDryRun, "dry-run", "n", false, "Simulate push execution without sending data to cloud")
	pushCmd.Flags().BoolVarP(&pushForce, "force", "f", false, "Force push all targets, ignoring fingerprint cache")
	pushCmd.Flags().IntVarP(&pushWorkers, "workers", "w", 0, "Number of concurrent workers (default: from config)")
	pushCmd.Flags().StringVarP(&pushDest, "dest", "d", "", "Stream only to specified destination name")
}

type targetJob struct {
	target               config.TargetConfig
	canonicalKey         string
	cloudKey             string
	oldCloudKey          string
	needsMigration       bool
	contentChanged       bool
	keyMigrated          bool
	name                 string
	changed              bool
	changeReason         string
	destinationsToStream []string
	fingerprint          string
	totalBytes           int64
	packageBytes         int64
	excludeBytes         int64
	destinations         string
}

func runPush(cmd *cobra.Command, args []string) error {
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	runStarted := time.Now().UTC()
	configPath := cfgPath
	if configPath == "" {
		configPath = config.DefaultConfigPath()
	}

	cfg, err := config.LoadConfig(configPath)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w (run 'castor init' first)", err)
	}

	statePath := config.StatePathForConfig(configPath)
	state, err := config.LoadState(statePath)
	if err != nil {
		return fmt.Errorf("failed to load state: %w", err)
	}

	// Filter targets if argument specified
	targetsToProcess := cfg.Targets
	if len(args) > 0 {
		filter := strings.TrimSpace(filepath.Clean(args[0]))
		var filtered []config.TargetConfig
		for _, t := range cfg.Targets {
			key := config.CanonicalCloudKey(cfg.Namespace, t.Name)
			if t.Name == filter || path.Base(key) == filter || filepath.Clean(t.Path) == filter {
				filtered = append(filtered, t)
			}
		}
		if len(filtered) == 0 {
			return fmt.Errorf("no target matching '%s' found in config", filter)
		}
		targetsToProcess = filtered
	}

	if len(targetsToProcess) == 0 {
		fmt.Println("No targets registered in config.toml. Run 'castor add <dir>' to register targets.")
		return nil
	}

	// Initialize cloud storage providers for active destinations
	activeDests := cfg.ActiveDestinations()
	if pushDest != "" {
		var filtered []config.DestinationConfig
		for _, d := range activeDests {
			if strings.EqualFold(d.Name, pushDest) {
				filtered = append(filtered, d)
				break
			}
		}
		if len(filtered) == 0 {
			if d, _, ok := cfg.FindDestination(pushDest); ok && d.Disabled {
				return fmt.Errorf("destination '%s' is disabled. Re-enable it first with 'castor provider enable %s'", pushDest, pushDest)
			}
			return fmt.Errorf("destination '%s' not found or inactive. Run 'castor provider list' to see destinations", pushDest)
		}
		activeDests = filtered
	}

	if len(activeDests) == 0 {
		return fmt.Errorf("no active storage destinations available (all destinations are disabled or none configured). Run 'castor provider list'")
	}

	providers := make(map[string]storage.Provider)
	for _, dest := range activeDests {
		p, initErr := storage.NewProviderFromConfig(ctx, dest)
		if initErr != nil {
			return fmt.Errorf("failed to initialize provider '%s' (%s): %w", dest.Name, dest.Provider, initErr)
		}
		defer p.Close()
		providers[dest.Name] = p
	}

	// Fingerprint and identify changes
	var jobs []targetJob
	var changedTargetNames []string

	for _, t := range targetsToProcess {
		key := config.CanonicalCloudKey(cfg.Namespace, t.Name)
		cloudKey := config.TargetCloudKey(cfg, t)
		name := t.Name
		if name == "" {
			name = path.Base(key)
		}

		absPath := sysinfo.ExpandHome(t.Path)
		if _, err := os.Stat(absPath); os.IsNotExist(err) {
			fmt.Printf("⚠️  Target '%s' missing locally (%s) · skipping\n", name, absPath)
			continue
		}

		var currentFingerprint string
		if t.Type == "git" {
			currentFingerprint, _, err = engine.GitFingerprintWithExcludes(absPath, engine.ExcludesForTargetType("git", cfg.Rules))
		} else {
			currentFingerprint, _, err = engine.DirectoryFingerprint(absPath, engine.ExcludesForTargetType(t.Type, cfg.Rules))
		}
		if err != nil {
			fmt.Printf("✖ Error checking target '%s': %v\n", name, err)
			continue
		}

		activeDestNames := targetActiveDestinationNames(t, cfg)
		if pushDest != "" {
			var filtered []string
			for _, d := range activeDestNames {
				if strings.EqualFold(d, pushDest) {
					filtered = append(filtered, d)
				}
			}
			activeDestNames = filtered
		}
		existingState, exists := state.GetTarget(key)
		recordedCloudKey := existingState.CloudKey
		if recordedCloudKey == "" && exists {
			recordedCloudKey = key // legacy archives were stored under canonical key
		}
		keyMigrated := exists && recordedCloudKey != cloudKey
		contentChanged := pushForce || !exists || existingState.Fingerprint != currentFingerprint
		needsMigration := !contentChanged && keyMigrated

		var streamDestNames []string
		var changeReason string

		if contentChanged {
			streamDestNames = activeDestNames
			if !exists {
				changeReason = "New target"
			} else if pushForce {
				changeReason = "Force push"
			} else {
				changeReason = "Content modified"
			}
		} else if needsMigration {
			streamDestNames = activeDestNames
			changeReason = "Migrate to vault"
		} else {
			// Content unchanged: check if any active destination is not yet synced
			for _, dName := range activeDestNames {
				dState, dExists := existingState.Destinations[dName]
				if !dExists || !dState.Synced {
					streamDestNames = append(streamDestNames, dName)
				}
			}
			if len(streamDestNames) > 0 {
				changeReason = fmt.Sprintf("Sync to %s", strings.Join(streamDestNames, ", "))
			}
		}

		changed := len(streamDestNames) > 0
		sizeEst := engine.EstimateTargetSize(t, cfg.Rules)
		dests := resolveTargetDestinations(t, cfg)

		jobs = append(jobs, targetJob{
			target:               t,
			canonicalKey:         key,
			cloudKey:             cloudKey,
			oldCloudKey:          recordedCloudKey,
			needsMigration:       needsMigration,
			contentChanged:       contentChanged,
			keyMigrated:          keyMigrated,
			name:                 name,
			changed:              changed,
			changeReason:         changeReason,
			destinationsToStream: streamDestNames,
			fingerprint:          currentFingerprint,
			totalBytes:           sizeEst.TotalBytes,
			packageBytes:         sizeEst.PackagedBytes,
			excludeBytes:         sizeEst.ExcludedBytes,
			destinations:         dests,
		})

		if changed {
			changedTargetNames = append(changedTargetNames, name)
		}
	}

	// Dry run mode
	if pushDryRun {
		fmt.Printf("🦫 Castor · Plan for '%s' (%d total targets):\n\n", cfg.Namespace, len(jobs))
		var rows [][]string
		var toStreamCount int
		var toStreamPackageBytes int64
		var toMigrateCount int
		var unchangedCount int

		for _, j := range jobs {
			action := lipgloss.NewStyle().Foreground(tui.ColorMuted).Render("Unchanged (skip)")
			if j.needsMigration {
				action = lipgloss.NewStyle().Foreground(tui.ColorAccent).Bold(true).Render("Migrate to vault (instant move)")
				toMigrateCount++
			} else if j.changed {
				targetDestDesc := strings.Join(j.destinationsToStream, ", ")
				if len(j.destinationsToStream) == len(cfg.Destinations) && len(cfg.Destinations) > 1 {
					targetDestDesc = "all destinations"
				}
				action = lipgloss.NewStyle().Foreground(tui.ColorAccent).Bold(true).Render("Stream to " + targetDestDesc)
				toStreamCount++
				toStreamPackageBytes += j.packageBytes
			} else {
				unchangedCount++
			}
			rows = append(rows, []string{
				j.name,
				j.target.Type,
				tui.FormatBytes(j.totalBytes),
				tui.FormatBytes(j.packageBytes),
				j.destinations,
				j.cloudKey,
				action,
			})
		}
		fmt.Println(tui.RenderTable([]string{"Target", "Type", "On Disk", "To Archive", "Destination", "Cloud Key", "Planned Action"}, rows))
		if toMigrateCount > 0 {
			fmt.Printf("\nPlan Summary: %d to stream (%s payload), %d to migrate (instant move), %d unchanged\n",
				toStreamCount, tui.FormatBytes(toStreamPackageBytes), toMigrateCount, unchangedCount)
		} else {
			fmt.Printf("\nPlan Summary: %d to stream (%s payload), %d unchanged\n",
				toStreamCount, tui.FormatBytes(toStreamPackageBytes), unchangedCount)
		}
		tui.MaybePrintTip(cfg.AreTipsEnabled())
		return nil
	}

	if len(changedTargetNames) == 0 {
		fmt.Println("✔ All targets are up to date. (0 B transferred)")
		tui.MaybePrintTip(cfg.AreTipsEnabled())

		// Record up-to-date run
		historyPath := config.HistoryPathForConfig(configPath)
		trigger := "manual"
		if os.Getenv("CASTOR_SCHEDULED") == "1" {
			trigger = "scheduled"
		}
		_ = config.AppendRun(historyPath, config.RunRecord{
			StartedAt:      runStarted,
			FinishedAt:     time.Now().UTC(),
			Trigger:        trigger,
			TargetsTotal:   len(targetsToProcess),
			TargetsSkipped: len(targetsToProcess),
			Status:         "success",
		})

		return nil
	}

	// Concurrency workers setup
	numWorkers := cfg.Performance.MaxWorkers
	if pushWorkers > 0 {
		numWorkers = pushWorkers
	}
	if numWorkers > len(changedTargetNames) {
		numWorkers = len(changedTargetNames)
	}

	targetTotals := make(map[string]int64)
	targetDestinations := make(map[string]string)
	for _, j := range jobs {
		if j.changed {
			targetTotals[j.name] = j.packageBytes
			targetDestinations[j.name] = strings.Join(j.destinationsToStream, ", ")
		}
	}

	dashboard := tui.NewLiveDashboard(changedTargetNames, targetTotals, targetDestinations)
	defer dashboard.Stop()

	jobsChan := make(chan targetJob, len(jobs))
	resultsChan := make(chan *engine.ArchiveResult, len(jobs))
	var wg sync.WaitGroup

	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobsChan {
				if ctx.Err() != nil {
					return
				}
				jobTarget := job.target
				jobTarget.Destinations = job.destinationsToStream

				if job.needsMigration {
					res, err := migrateTargetAcrossDestinations(ctx, job, cfg, providers)
					if err == nil {
						dashboard.Update(job.name, res.CipherBytes, true, nil)
						resultsChan <- res
						continue
					}
					// If mover failed (e.g. source file missing on remote), fallback to full StreamArchive
				}

				res, err := engine.StreamArchive(ctx, jobTarget, cfg, providers, func(name string, bytes int64, done bool) {
					dashboard.Update(name, bytes, done, nil)
				})
				if err != nil {
					dashboard.Update(job.name, 0, true, err)
					resultsChan <- &engine.ArchiveResult{
						TargetName:    job.name,
						CanonicalKey:  job.canonicalKey,
						DestErrors:    map[string]error{"stream": err},
						StreamedDests: nil,
					}
				} else {
					if job.oldCloudKey != "" && job.oldCloudKey != job.cloudKey {
						var succeeded []string
						for _, dName := range res.StreamedDests {
							if res.DestErrors[dName] == nil {
								succeeded = append(succeeded, dName)
							}
						}
						cleanOldRemoteArtifacts(ctx, job, cfg, providers, succeeded)
					}
					dashboard.Update(job.name, res.CipherBytes, true, nil)
					resultsChan <- res
				}
			}
		}()
	}

	for _, j := range jobs {
		if j.changed {
			jobsChan <- j
		}
	}
	close(jobsChan)

	wg.Wait()
	close(resultsChan)
	dashboard.Stop()

	// Process results & update state
	var totalTransferred int64
	var migratedCount int
	var failedTargetsCount int
	var fatalErrors []string
	var partialWarnings []string

	jobsByKey := make(map[string]targetJob, len(jobs))
	for _, j := range jobs {
		jobsByKey[j.canonicalKey] = j
	}

	for res := range resultsChan {
		if res.Migrated {
			migratedCount++
		}

		// Check how many destinations succeeded for this target
		var succeededCount int
		for _, dName := range res.StreamedDests {
			if res.DestErrors[dName] == nil {
				succeededCount++
			}
		}

		if succeededCount == 0 {
			// Complete failure: no destination received the backup
			failedTargetsCount++
			if len(res.DestErrors) > 0 {
				for dest, destErr := range res.DestErrors {
					fatalErrors = append(fatalErrors, fmt.Sprintf("%s (%s): %v", res.TargetName, dest, destErr))
				}
			} else {
				fatalErrors = append(fatalErrors, fmt.Sprintf("%s: all destinations failed", res.TargetName))
			}
			continue
		}

		// At least one destination succeeded!
		if len(res.DestErrors) > 0 {
			for dest, destErr := range res.DestErrors {
				partialWarnings = append(partialWarnings, fmt.Sprintf("%s (%s): %v", res.TargetName, dest, destErr))
			}
		}

		totalTransferred += res.CipherBytes

		// Update state preserving existing synced destinations
		existingState, exists := state.GetTarget(res.CanonicalKey)
		destStates := make(map[string]config.DestinationState)
		if exists && existingState.Destinations != nil {
			for k, v := range existingState.Destinations {
				destStates[k] = v
			}
		}

		// The fingerprint and cloud key recorded below describe what was just
		// streamed. Any destination that was NOT part of this run (e.g. a
		// `push -d <one>` or a target-level destination filter) still holds the
		// previous content/key, so mark it stale to force a re-sync next time.
		job := jobsByKey[res.CanonicalKey]
		if job.contentChanged || job.keyMigrated {
			streamed := make(map[string]bool, len(res.StreamedDests))
			for _, dName := range res.StreamedDests {
				streamed[dName] = true
			}
			for dName, ds := range destStates {
				if !streamed[dName] && ds.Synced {
					ds.Synced = false
					destStates[dName] = ds
				}
			}
		}

		for _, dName := range res.StreamedDests {
			if res.DestErrors[dName] == nil {
				cipherBytes := res.CipherBytes
				archiveSHA := res.ArchiveSHA256
				if res.Migrated && exists && destStates[dName].CipherBytes > 0 {
					cipherBytes = destStates[dName].CipherBytes
					archiveSHA = destStates[dName].ArchiveSHA256
				}
				destStates[dName] = config.DestinationState{
					Synced:        true,
					CipherBytes:   cipherBytes,
					ArchiveSHA256: archiveSHA,
				}
			} else {
				destStates[dName] = config.DestinationState{
					Synced: false,
				}
			}
		}

		state.SetTarget(res.CanonicalKey, config.TargetState{
			Fingerprint:  res.Fingerprint,
			LastPush:     time.Now().UTC(),
			Destinations: destStates,
			CloudKey:     res.CloudKey,
		})
	}

	_ = config.SaveState(statePath, state)

	// Summary output
	fmt.Println()

	historyPath := config.HistoryPathForConfig(configPath)
	trigger := "manual"
	if os.Getenv("CASTOR_SCHEDULED") == "1" {
		trigger = "scheduled"
	}

	// 1. Hard/Fatal Errors (targets where 0 destinations received backup)
	if len(fatalErrors) > 0 {
		sysinfo.SendDesktopAlert("Castor Backup Alert", fmt.Sprintf("Backup completed with %d fatal error(s). Run 'castor status'.", len(fatalErrors)), true)

		syncedTargetsCount := len(changedTargetNames) - failedTargetsCount
		if syncedTargetsCount < 0 {
			syncedTargetsCount = 0
		}
		allErrors := append(fatalErrors, partialWarnings...)
		runRecord := config.RunRecord{
			StartedAt:      runStarted,
			FinishedAt:     time.Now().UTC(),
			Trigger:        trigger,
			TargetsTotal:   len(targetsToProcess),
			TargetsSynced:  syncedTargetsCount,
			TargetsSkipped: len(targetsToProcess) - len(changedTargetNames),
			TargetsFailed:  failedTargetsCount,
			BytesStreamed:  totalTransferred,
			Errors:         allErrors,
			Status:         "failed",
		}
		if runRecord.TargetsSynced > 0 {
			runRecord.Status = "partial"
		}
		_ = config.AppendRun(historyPath, runRecord)

		return fmt.Errorf("backup completed with %d fatal error(s):\n  %s", len(fatalErrors), strings.Join(allErrors, "\n  "))
	}

	// 2. Partial Destination Warnings (all targets backed up to >=1 destination, but >=1 secondary destination failed)
	if len(partialWarnings) > 0 {
		sysinfo.SendDesktopAlert("Castor Backup Warning", fmt.Sprintf("Backup partially synced with %d destination warning(s).", len(partialWarnings)), false)

		fmt.Printf("%s Synced %d target(s) (%s total ciphertext) with %d destination warning(s) in %s\n\n",
			lipgloss.NewStyle().Foreground(tui.ColorWarning).Bold(true).Render("⚠ Partial Sync:"),
			len(changedTargetNames),
			tui.FormatBytes(totalTransferred),
			len(partialWarnings),
			time.Now().Format("15:04:05"),
		)
		for _, w := range partialWarnings {
			fmt.Printf("   %s %s\n", lipgloss.NewStyle().Foreground(tui.ColorWarning).Render("•"), w)
		}
		fmt.Println()
		fmt.Printf("Healthy destinations are safely synced and recorded in state. Run 'castor status' to inspect.\n")

		runRecord := config.RunRecord{
			StartedAt:      runStarted,
			FinishedAt:     time.Now().UTC(),
			Trigger:        trigger,
			TargetsTotal:   len(targetsToProcess),
			TargetsSynced:  len(changedTargetNames),
			TargetsSkipped: len(targetsToProcess) - len(changedTargetNames),
			TargetsFailed:  0,
			BytesStreamed:  totalTransferred,
			Errors:         partialWarnings,
			Status:         "partial",
		}
		_ = config.AppendRun(historyPath, runRecord)

		tui.MaybePrintTip(cfg.AreTipsEnabled())
		return nil
	}

	// 3. 100% Clean Success
	if migratedCount > 0 {
		streamedCount := len(changedTargetNames) - migratedCount
		if streamedCount > 0 {
			fmt.Printf("%s Streamed %d target(s) (%s total ciphertext), migrated %d target(s) to vault in %s\n",
				lipgloss.NewStyle().Foreground(tui.ColorSuccess).Bold(true).Render("✔ Done!"),
				streamedCount,
				tui.FormatBytes(totalTransferred),
				migratedCount,
				time.Now().Format("15:04:05"),
			)
		} else {
			fmt.Printf("%s Migrated %d target(s) to vault in %s\n",
				lipgloss.NewStyle().Foreground(tui.ColorSuccess).Bold(true).Render("✔ Done!"),
				migratedCount,
				time.Now().Format("15:04:05"),
			)
		}
	} else {
		fmt.Printf("%s Synced %d changed target(s) (%s total ciphertext) in %s\n",
			lipgloss.NewStyle().Foreground(tui.ColorSuccess).Bold(true).Render("✔ Done!"),
			len(changedTargetNames),
			tui.FormatBytes(totalTransferred),
			time.Now().Format("15:04:05"),
		)
	}

	tui.MaybePrintTip(cfg.AreTipsEnabled())

	runRecord := config.RunRecord{
		StartedAt:      runStarted,
		FinishedAt:     time.Now().UTC(),
		Trigger:        trigger,
		TargetsTotal:   len(targetsToProcess),
		TargetsSynced:  len(changedTargetNames),
		TargetsSkipped: len(targetsToProcess) - len(changedTargetNames),
		TargetsFailed:  0,
		BytesStreamed:  totalTransferred,
		Status:         "success",
	}
	_ = config.AppendRun(historyPath, runRecord)

	return nil
}

func resolveTargetDestinations(target config.TargetConfig, cfg *config.Config) string {
	names := targetActiveDestinationNames(target, cfg)
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

func targetActiveDestinationNames(target config.TargetConfig, cfg *config.Config) []string {
	activeDests := cfg.ActiveDestinations()
	activeMap := make(map[string]bool)
	for _, d := range activeDests {
		activeMap[d.Name] = true
	}

	var names []string
	if len(target.Destinations) > 0 {
		for _, d := range target.Destinations {
			if activeMap[d] {
				names = append(names, d)
			}
		}
		return names
	}
	for _, d := range activeDests {
		names = append(names, d.Name)
	}
	return names
}

// cleanOldRemoteArtifacts removes the pre-migration archive and sidecar, but only
// on destinations that successfully received the new archive: a destination that
// failed this push must keep its old copy.
func cleanOldRemoteArtifacts(
	ctx context.Context,
	job targetJob,
	cfg *config.Config,
	providers map[string]storage.Provider,
	succeededDests []string,
) {
	compression := job.target.Compression
	if compression == "" {
		compression = "zstd"
	}
	oldArchiveFile := config.ArchiveFileName(path.Base(job.oldCloudKey), compression, cfg.Security.Encrypt)
	oldMetaFile := config.MetadataFileName(path.Base(job.oldCloudKey), cfg.Security.Encrypt)
	oldArchiveRemote := path.Join(path.Dir(job.oldCloudKey), oldArchiveFile)
	oldMetaRemote := path.Join(path.Dir(job.oldCloudKey), oldMetaFile)

	for _, dName := range succeededDests {
		if prov, ok := providers[dName]; ok {
			_ = prov.Delete(ctx, oldArchiveRemote)
			_ = prov.Delete(ctx, oldMetaRemote)
		}
	}
}

func migrateTargetAcrossDestinations(
	ctx context.Context,
	job targetJob,
	cfg *config.Config,
	providers map[string]storage.Provider,
) (*engine.ArchiveResult, error) {
	compression := job.target.Compression
	if compression == "" {
		compression = "zstd"
	}
	oldArchiveFile := config.ArchiveFileName(path.Base(job.oldCloudKey), compression, cfg.Security.Encrypt)
	oldMetaFile := config.MetadataFileName(path.Base(job.oldCloudKey), cfg.Security.Encrypt)
	oldArchiveRemote := path.Join(path.Dir(job.oldCloudKey), oldArchiveFile)
	oldMetaRemote := path.Join(path.Dir(job.oldCloudKey), oldMetaFile)

	newArchiveFile := config.ArchiveFileName(path.Base(job.cloudKey), compression, cfg.Security.Encrypt)
	newMetaFile := config.MetadataFileName(path.Base(job.cloudKey), cfg.Security.Encrypt)
	newArchiveRemote := path.Join(path.Dir(job.cloudKey), newArchiveFile)
	newMetaRemote := path.Join(path.Dir(job.cloudKey), newMetaFile)

	destErrors := make(map[string]error)
	var succeededDests []string

	for _, dName := range job.destinationsToStream {
		prov, ok := providers[dName]
		if !ok {
			destErrors[dName] = fmt.Errorf("provider '%s' not found", dName)
			continue
		}
		mover, isMover := prov.(storage.Mover)
		if !isMover {
			destErrors[dName] = fmt.Errorf("provider '%s' does not support server-side move", dName)
			continue
		}

		// Move archive
		err := mover.Move(ctx, oldArchiveRemote, newArchiveRemote)
		if err != nil {
			// Check if already at new location
			if r, err2 := prov.NewReader(ctx, newArchiveRemote); err2 == nil {
				_ = r.Close()
				err = nil
			}
		}
		if err != nil {
			destErrors[dName] = err
			continue
		}

		// Move metadata sidecar
		errMeta := mover.Move(ctx, oldMetaRemote, newMetaRemote)
		if errMeta != nil {
			// Check if metadata already exists at destination
			if r, err2 := prov.NewReader(ctx, newMetaRemote); err2 == nil {
				_ = r.Close()
			} else {
				destErrors[dName] = fmt.Errorf("archive moved but metadata sidecar migration failed: %w", errMeta)
				continue
			}
		}
		succeededDests = append(succeededDests, dName)
	}

	if len(succeededDests) == 0 {
		return nil, fmt.Errorf("migration failed on all destinations")
	}

	return &engine.ArchiveResult{
		TargetName:    job.name,
		CanonicalKey:  job.canonicalKey,
		CloudKey:      job.cloudKey,
		OriginPath:    sysinfo.ExpandHome(job.target.Path),
		Fingerprint:   job.fingerprint,
		Skipped:       false,
		Migrated:      true,
		CipherBytes:   0,
		StreamedDests: job.destinationsToStream,
		DestErrors:    destErrors,
	}, nil
}
