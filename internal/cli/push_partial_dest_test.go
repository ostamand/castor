package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/crypto"
)

// TestPushSingleDestinationMarksOthersStale guards against `push -d <one>`
// silently leaving every other destination stale forever: after the content
// changes and only one destination is streamed, the others must be flagged
// unsynced so the next full push re-syncs them.
func TestPushSingleDestinationMarksOthersStale(t *testing.T) {
	testEnv := t.TempDir()
	t.Setenv("HOME", testEnv)

	cfgDir := filepath.Join(testEnv, "config")
	vaultA := filepath.Join(testEnv, "vault-a")
	vaultB := filepath.Join(testEnv, "vault-b")
	workDir := filepath.Join(testEnv, "notes")
	for _, d := range []string{cfgDir, vaultA, vaultB, workDir} {
		_ = os.MkdirAll(d, 0755)
	}
	_ = os.WriteFile(filepath.Join(workDir, "a.md"), []byte("v1"), 0644)

	configPath := filepath.Join(cfgDir, "config.toml")
	cfgPath = configPath
	t.Cleanup(func() { cfgPath = ""; pushDest = ""; pushForce = false; pushDryRun = false })

	kp, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("keypair: %v", err)
	}
	cfg := &config.Config{
		Namespace:   "ws",
		Security:    config.SecurityConfig{Encrypt: true, AgePublicKeys: []string{kp.PublicKey}},
		Performance: config.PerformanceConfig{CompressionLevel: 3, MaxWorkers: 1},
		Destinations: []config.DestinationConfig{
			{Name: "a", Provider: "local", Path: vaultA},
			{Name: "b", Provider: "local", Path: vaultB},
		},
		Targets: []config.TargetConfig{{Name: "notes", Path: workDir, Type: "generic"}},
	}
	if err := config.SaveConfig(configPath, cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	statePath := config.StatePathForConfig(configPath)
	key := config.CanonicalCloudKey("ws", "notes")

	// 1. Initial push to both destinations
	if out, err := executeCommand("push", "--no-tui", "--config", configPath); err != nil {
		t.Fatalf("initial push failed: %v\n%s", err, out)
	}
	st, _ := config.LoadState(statePath)
	ts, _ := st.GetTarget(key)
	if !ts.Destinations["a"].Synced || !ts.Destinations["b"].Synced {
		t.Fatalf("expected both destinations synced after initial push: %+v", ts.Destinations)
	}
	firstFP := ts.Fingerprint

	// 2. Change content, push only to 'a'
	_ = os.WriteFile(filepath.Join(workDir, "a.md"), []byte("v2 — changed content"), 0644)
	pushDest = ""
	if out, err := executeCommand("push", "--no-tui", "-d", "a", "--config", configPath); err != nil {
		t.Fatalf("push -d a failed: %v\n%s", err, out)
	}
	pushDest = ""

	st, _ = config.LoadState(statePath)
	ts, _ = st.GetTarget(key)
	if ts.Fingerprint == firstFP {
		t.Fatalf("fingerprint should have advanced after content change")
	}
	if !ts.Destinations["a"].Synced {
		t.Fatalf("'a' must be synced after push -d a: %+v", ts.Destinations)
	}
	if ts.Destinations["b"].Synced {
		t.Fatalf("'b' must be marked stale after content changed and only 'a' was streamed: %+v", ts.Destinations)
	}

	// 3. Dry-run plan must show 'b' pending, not 'Unchanged'
	out, err := executeCommand("push", "--no-tui", "-n", "--config", configPath)
	if err != nil {
		t.Fatalf("dry-run failed: %v\n%s", err, out)
	}
	pushDryRun = false
	if !strings.Contains(out, "Stream to b") {
		t.Fatalf("expected plan to re-sync 'b', got:\n%s", out)
	}

	// 4. Full push re-syncs 'b'
	if out, err := executeCommand("push", "--no-tui", "--config", configPath); err != nil {
		t.Fatalf("full push failed: %v\n%s", err, out)
	}
	st, _ = config.LoadState(statePath)
	ts, _ = st.GetTarget(key)
	if !ts.Destinations["a"].Synced || !ts.Destinations["b"].Synced {
		t.Fatalf("expected both destinations synced after full push: %+v", ts.Destinations)
	}
}
