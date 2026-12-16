package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/crypto"
)

// TestRemovePurgeDeletesObfuscatedArchive guards against `remove --purge`
// targeting the canonical (non-vault) key while the archive actually lives under
// the obfuscated vault key.
func TestRemovePurgeDeletesObfuscatedArchive(t *testing.T) {
	testEnv := t.TempDir()
	t.Setenv("HOME", testEnv)

	cfgDir := filepath.Join(testEnv, "config")
	vaultDir := filepath.Join(testEnv, "vault")
	workDir := filepath.Join(testEnv, "app")
	for _, d := range []string{cfgDir, vaultDir, workDir} {
		_ = os.MkdirAll(d, 0755)
	}
	_ = os.WriteFile(filepath.Join(workDir, "main.go"), []byte("package main"), 0644)

	configPath := filepath.Join(cfgDir, "config.toml")
	cfgPath = configPath
	t.Cleanup(func() { cfgPath = "" })

	kp, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("keypair: %v", err)
	}
	cfg := &config.Config{
		Namespace:    "ws",
		Security:     config.SecurityConfig{Encrypt: true, AgePublicKeys: []string{kp.PublicKey}},
		Performance:  config.PerformanceConfig{CompressionLevel: 3, MaxWorkers: 1},
		Destinations: []config.DestinationConfig{{Name: "disk", Provider: "local", Path: vaultDir}},
		Targets:      []config.TargetConfig{{Name: "app", Path: workDir, Type: "generic"}},
	}
	if err := config.SaveConfig(configPath, cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	if out, err := executeCommand("push", "--no-tui", "--config", configPath); err != nil {
		t.Fatalf("push failed: %v\n%s", err, out)
	}

	// Sanity: the archive lives under the obfuscated vault key
	loaded, _ := config.LoadConfig(configPath)
	cloudKey := config.TargetCloudKey(loaded, loaded.Targets[0])
	archiveObj, metaObj := remoteObjectPaths(cloudKey, "zstd", true)
	archivePath := filepath.Join(vaultDir, filepath.FromSlash(archiveObj))
	metaPath := filepath.Join(vaultDir, filepath.FromSlash(metaObj))
	if _, err := os.Stat(archivePath); err != nil {
		t.Fatalf("expected archive at vault key %s: %v", archivePath, err)
	}
	if _, err := os.Stat(metaPath); err != nil {
		t.Fatalf("expected sidecar at vault key %s: %v", metaPath, err)
	}

	if out, err := executeCommand("remove", "app", "--purge", "-y", "--config", configPath); err != nil {
		t.Fatalf("remove --purge failed: %v\n%s", err, out)
	}

	if _, err := os.Stat(archivePath); !os.IsNotExist(err) {
		t.Fatalf("archive must be deleted by --purge, stat err=%v", err)
	}
	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Fatalf("sidecar must be deleted by --purge, stat err=%v", err)
	}

	st, _ := config.LoadState(config.StatePathForConfig(configPath))
	if _, ok := st.GetTarget(config.CanonicalCloudKey("ws", "app")); ok {
		t.Fatalf("state entry must be removed by --purge")
	}
	after, _ := config.LoadConfig(configPath)
	if len(after.Targets) != 0 {
		t.Fatalf("target must be removed from config, got %+v", after.Targets)
	}
}
