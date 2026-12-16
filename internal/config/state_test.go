package config

import (
	"path/filepath"
	"testing"
	"time"
)

func TestStateSaveAndLoad(t *testing.T) {
	tmpDir := t.TempDir()
	statePath := filepath.Join(tmpDir, "state.json")

	state, err := LoadState(statePath)
	if err != nil {
		t.Fatalf("LoadState failed on empty: %v", err)
	}

	state.Namespace = "workstation"
	state.SetTarget("workstation/user/projects/rollmind", TargetState{
		Fingerprint: "abcdef123456",
		LastPush:    time.Now().UTC(),
		Destinations: map[string]DestinationState{
			"gcp-coldline": {
				Synced:        true,
				CipherBytes:   24582910,
				ArchiveSHA256: "e3b0c44298fc...",
			},
		},
	})

	if err := SaveState(statePath, state); err != nil {
		t.Fatalf("SaveState failed: %v", err)
	}

	loaded, err := LoadState(statePath)
	if err != nil {
		t.Fatalf("LoadState failed: %v", err)
	}

	if loaded.Namespace != "workstation" {
		t.Errorf("loaded.Namespace = %s, want workstation", loaded.Namespace)
	}

	target, exists := loaded.GetTarget("workstation/user/projects/rollmind")
	if !exists {
		t.Fatalf("Target not found in loaded state")
	}
	if target.Fingerprint != "abcdef123456" {
		t.Errorf("Fingerprint = %s, want abcdef123456", target.Fingerprint)
	}
	if !target.Destinations["gcp-coldline"].Synced {
		t.Errorf("Destination not marked synced")
	}
}

func TestStateGetTargetMapIsolation(t *testing.T) {
	state := &SyncState{
		Targets: make(map[string]TargetState),
	}
	canonicalKey := "test/target"
	state.SetTarget(canonicalKey, TargetState{
		Destinations: map[string]DestinationState{
			"dest1": {Synced: true},
		},
	})

	target, exists := state.GetTarget(canonicalKey)
	if !exists {
		t.Fatalf("Target not found")
	}

	// Modify the returned map
	target.Destinations["dest1"] = DestinationState{Synced: false}
	target.Destinations["dest2"] = DestinationState{Synced: true}

	// Verify original state is unchanged
	orig, _ := state.GetTarget(canonicalKey)
	if !orig.Destinations["dest1"].Synced {
		t.Errorf("Original state was modified")
	}
	if _, ok := orig.Destinations["dest2"]; ok {
		t.Errorf("Original state gained a new destination")
	}
}

func TestConcurrentStateMutations(t *testing.T) {
	state := &SyncState{
		Targets: make(map[string]TargetState),
	}
	
	done := make(chan bool)
	for i := 0; i < 100; i++ {
		go func(id int) {
			key := "test/target"
			state.SetTarget(key, TargetState{
				Fingerprint: "fingerprint",
			})
			state.GetTarget(key)
			done <- true
		}(i)
	}
	
	for i := 0; i < 100; i++ {
		<-done
	}
}

func TestSaveConfigAtomic(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	cfg := DefaultConfig()
	cfg.Namespace = "atomic_test"
	cfg.Security.Encrypt = false
	
	if err := SaveConfig(configPath, cfg); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}

	loaded, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if loaded.Namespace != "atomic_test" {
		t.Errorf("loaded.Namespace = %s, want atomic_test", loaded.Namespace)
	}
}
