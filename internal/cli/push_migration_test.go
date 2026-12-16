package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/storage"
)

func TestMigrateTargetAcrossDestinations(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	localProv, err := storage.NewLocalProvider("local", tmpDir)
	if err != nil {
		t.Fatalf("failed creating local provider: %v", err)
	}
	defer localProv.Close()

	providers := map[string]storage.Provider{"local": localProv}

	// 1. Create dummy old archive and metadata sidecar under "test-ns/my-app"
	oldDir := filepath.Join(tmpDir, "test-ns")
	_ = os.MkdirAll(oldDir, 0755)
	oldArchive := filepath.Join(oldDir, "my-app.tar.zst.age")
	oldMeta := filepath.Join(oldDir, "my-app.meta.json.age")
	_ = os.WriteFile(oldArchive, []byte("dummy-archive-bytes"), 0644)
	_ = os.WriteFile(oldMeta, []byte("dummy-meta-bytes"), 0644)

	job := targetJob{
		target: config.TargetConfig{
			Name:        "my-app",
			Path:        tmpDir,
			Type:        "directory",
			Compression: "zstd",
		},
		canonicalKey:         "test-ns/my-app",
		cloudKey:             "test-ns/vault/deadbeefcafe1234",
		oldCloudKey:          "test-ns/my-app",
		needsMigration:       true,
		name:                 "my-app",
		destinationsToStream: []string{"local"},
		fingerprint:          "fp123",
	}

	cfg := &config.Config{
		Namespace: "test-ns",
		Security: config.SecurityConfig{
			Encrypt:       true,
			AgePublicKeys: []string{"age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"},
		},
	}

	// 2. Perform migration
	res, err := migrateTargetAcrossDestinations(ctx, job, cfg, providers)
	if err != nil {
		t.Fatalf("migrateTargetAcrossDestinations failed: %v", err)
	}

	if !res.Migrated {
		t.Errorf("expected res.Migrated to be true")
	}
	if res.CipherBytes != 0 {
		t.Errorf("expected res.CipherBytes to be 0, got %d", res.CipherBytes)
	}
	if len(res.DestErrors) > 0 {
		t.Errorf("expected 0 DestErrors, got %v", res.DestErrors)
	}

	// 3. Verify destination files
	newVaultDir := filepath.Join(tmpDir, "test-ns", "vault")
	newArchive := filepath.Join(newVaultDir, "deadbeefcafe1234.tar.zst.age")
	newMeta := filepath.Join(newVaultDir, "deadbeefcafe1234.meta.json.age")

	if _, err := os.Stat(newArchive); err != nil {
		t.Errorf("new archive not found at %s: %v", newArchive, err)
	}
	if _, err := os.Stat(newMeta); err != nil {
		t.Errorf("new meta not found at %s: %v", newMeta, err)
	}

	// Verify old files were moved and no longer exist at source
	if _, err := os.Stat(oldArchive); !os.IsNotExist(err) {
		t.Errorf("old archive still exists at %s", oldArchive)
	}
	if _, err := os.Stat(oldMeta); !os.IsNotExist(err) {
		t.Errorf("old meta still exists at %s", oldMeta)
	}
}

func TestCleanOldRemoteArtifacts(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	localProv, err := storage.NewLocalProvider("local", tmpDir)
	if err != nil {
		t.Fatalf("failed creating local provider: %v", err)
	}
	defer localProv.Close()

	providers := map[string]storage.Provider{"local": localProv}

	// Create dummy old files
	oldDir := filepath.Join(tmpDir, "test-ns")
	_ = os.MkdirAll(oldDir, 0755)
	oldArchive := filepath.Join(oldDir, "old-app.tar.zst.age")
	oldMeta := filepath.Join(oldDir, "old-app.meta.json.age")
	_ = os.WriteFile(oldArchive, []byte("old-archive"), 0644)
	_ = os.WriteFile(oldMeta, []byte("old-meta"), 0644)

	job := targetJob{
		target: config.TargetConfig{
			Name:        "old-app",
			Compression: "zstd",
		},
		oldCloudKey:          "test-ns/old-app",
		cloudKey:             "test-ns/vault/newhash123",
		destinationsToStream: []string{"local"},
	}

	cfg := &config.Config{
		Namespace: "test-ns",
		Security: config.SecurityConfig{
			Encrypt: true,
		},
	}

	// A destination that did NOT succeed must keep its old copy
	cleanOldRemoteArtifacts(ctx, job, cfg, providers, nil)
	if _, err := os.Stat(oldArchive); err != nil {
		t.Fatalf("oldArchive must be preserved when destination did not succeed: %v", err)
	}

	cleanOldRemoteArtifacts(ctx, job, cfg, providers, []string{"local"})

	if _, err := os.Stat(oldArchive); !os.IsNotExist(err) {
		t.Errorf("oldArchive was not cleaned up")
	}
	if _, err := os.Stat(oldMeta); !os.IsNotExist(err) {
		t.Errorf("oldMeta was not cleaned up")
	}
}
