package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/crypto"
)

// TestPushTotalStreamFailureReturnsErrorAndPreservesState verifies that when
// engine.StreamArchive returns a fatal error (e.g. circuit breaker tripped),
// runPush returns a non-nil error and does NOT corrupt state.json by marking
// destinations as Synced=true with an empty Fingerprint/CloudKey.
func TestPushTotalStreamFailureReturnsErrorAndPreservesState(t *testing.T) {
	tmp := t.TempDir()
	localVault := filepath.Join(tmp, "vault")
	targetDir := filepath.Join(tmp, "bigproj")
	_ = os.MkdirAll(localVault, 0755)
	_ = os.MkdirAll(targetDir, 0755)

	// Write ~200 KB of random-ish incompressible bytes so ciphertext easily exceeds 1 KB ceiling
	data := make([]byte, 200*1024)
	for i := range data {
		data[i] = byte((i*31 + 17) ^ (i >> 3))
	}
	if err := os.WriteFile(filepath.Join(targetDir, "blob.bin"), data, 0644); err != nil {
		t.Fatal(err)
	}

	kp, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.Namespace = "testns"
	cfg.Safety.MaxArchiveSizeGB = 0.000001 // ~1 KB ceiling -> trips ErrArchiveTooLarge
	cfg.Security.AgePublicKeys = []string{kp.PublicKey}
	cfg.Destinations = []config.DestinationConfig{
		{Name: "local-vault", Provider: "local", Path: localVault},
	}
	cfg.Targets = []config.TargetConfig{
		{Name: "bigproj", Path: targetDir, Type: "generic"},
	}

	cfgFile := filepath.Join(tmp, "config.toml")
	if err := config.SaveConfig(cfgFile, cfg); err != nil {
		t.Fatal(err)
	}

	// Pre-populate prior good state so we can verify it is not wiped or corrupted
	stateFile := config.StatePathForConfig(cfgFile)
	priorState, err := config.LoadState(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	priorKey := config.CanonicalCloudKey("testns", "bigproj")
	priorState.SetTarget(priorKey, config.TargetState{
		Fingerprint: "prior-good-fp",
		CloudKey:    "testns/vault/priorkey",
		Destinations: map[string]config.DestinationState{
			"local-vault": {Synced: true, CipherBytes: 1234, ArchiveSHA256: "deadbeef"},
		},
	})
	if err := config.SaveState(stateFile, priorState); err != nil {
		t.Fatal(err)
	}

	prevCfg := cfgPath
	prevDry := pushDryRun
	prevForce := pushForce
	prevWorkers := pushWorkers
	prevDest := pushDest
	defer func() {
		cfgPath = prevCfg
		pushDryRun = prevDry
		pushForce = prevForce
		pushWorkers = prevWorkers
		pushDest = prevDest
	}()

	cfgPath = cfgFile
	pushDryRun = false
	pushForce = false
	pushWorkers = 1
	pushDest = ""

	if err := runPush(pushCmd, nil); err == nil {
		t.Fatalf("expected runPush to return non-nil error when StreamArchive trips circuit breaker")
	}

	// Verify state.json still holds the prior good fingerprint and cloud key untouched
	afterState, err := config.LoadState(stateFile)
	if err != nil {
		t.Fatalf("failed loading state after failed push: %v", err)
	}
	ts, ok := afterState.GetTarget(priorKey)
	if !ok {
		t.Fatalf("expected prior target state to remain intact")
	}
	if ts.Fingerprint != "prior-good-fp" || ts.CloudKey != "testns/vault/priorkey" {
		t.Fatalf("state.json was corrupted by failed push: got fp=%q cloudKey=%q", ts.Fingerprint, ts.CloudKey)
	}
	if ds := ts.Destinations["local-vault"]; ds.CipherBytes != 1234 || ds.ArchiveSHA256 != "deadbeef" {
		t.Fatalf("destination state was overwritten on failed push: %+v", ds)
	}
}
