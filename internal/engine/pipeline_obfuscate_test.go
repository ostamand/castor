package engine

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/crypto"
	"github.com/ostamand/castor/internal/storage"
)

func TestObfuscatedPipelineAndTransition(t *testing.T) {
	ctx := context.Background()

	kp, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("failed generating keypair: %v", err)
	}

	sourceDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(sourceDir, "hello.txt"), []byte("hello world"), 0644)

	targetCfg := config.TargetConfig{
		Name: "projects/secret-app",
		Path: sourceDir,
		Type: "directory",
	}

	cfg := &config.Config{
		Namespace: "laptop",
		Security: config.SecurityConfig{
			Encrypt:       true,
			AgePublicKeys: []string{kp.PublicKey},
		},
		Destinations: []config.DestinationConfig{
			{Name: "mem", Provider: "memory"},
		},
	}

	memProv := storage.NewMemoryProvider("mem")
	providers := map[string]storage.Provider{"mem": memProv}

	// 1. Stream with obfuscation active (default when encrypt = true)
	res1, err := StreamArchive(ctx, targetCfg, cfg, providers, nil)
	if err != nil {
		t.Fatalf("StreamArchive (obfuscated) failed: %v", err)
	}

	expectedVaultPrefix := "laptop/vault/"
	if !strings.HasPrefix(res1.CloudKey, expectedVaultPrefix) {
		t.Fatalf("expected CloudKey to start with '%s', got '%s'", expectedVaultPrefix, res1.CloudKey)
	}

	// Check storage objects
	objects, err := memProv.List(ctx, "")
	if err != nil {
		t.Fatalf("failed to list objects: %v", err)
	}
	var foundArchive, foundMeta string
	for _, obj := range objects {
		if strings.HasPrefix(obj.Name, res1.CloudKey) && strings.HasSuffix(obj.Name, ".tar.zst.age") {
			foundArchive = obj.Name
		}
		if strings.HasPrefix(obj.Name, res1.CloudKey) && strings.HasSuffix(obj.Name, ".meta.json.age") {
			foundMeta = obj.Name
		}
	}
	if foundArchive == "" || foundMeta == "" {
		t.Fatalf("expected obfuscated archive and meta in storage under '%s', got objects: %+v", res1.CloudKey, objects)
	}

	// Check metadata contents
	metaR, err := memProv.NewReader(ctx, foundMeta)
	if err != nil {
		t.Fatalf("failed to read meta: %v", err)
	}
	meta, err := ReadMetadata(metaR, kp.SecretKey, true)
	_ = metaR.Close()
	if err != nil {
		t.Fatalf("failed to parse decrypted metadata: %v", err)
	}
	if meta.TargetName != "projects/secret-app" {
		t.Errorf("expected TargetName 'projects/secret-app', got '%s'", meta.TargetName)
	}
	if !meta.Obfuscated {
		t.Errorf("expected Obfuscated=true in metadata")
	}

	// Test InspectArchive using canonical key "laptop/projects/secret-app"
	canonicalKey := config.CanonicalCloudKey(cfg.Namespace, targetCfg.Name)
	entries, readMeta, err := InspectArchive(ctx, memProv, canonicalKey, kp.SecretKey, "")
	if err != nil {
		t.Fatalf("InspectArchive failed via canonicalKey: %v", err)
	}
	if len(entries) == 0 {
		t.Fatalf("expected archive entries, got 0")
	}
	if readMeta == nil || readMeta.TargetName != "projects/secret-app" {
		t.Errorf("InspectArchive did not return expected metadata: %+v", readMeta)
	}

	// Test RestoreArchive using target name "projects/secret-app"
	restoreDir := t.TempDir()
	restoreRes, err := RestoreArchive(ctx, memProv, canonicalKey, restoreDir, kp.SecretKey, true)
	if err != nil {
		t.Fatalf("RestoreArchive failed via canonicalKey: %v", err)
	}
	if !restoreRes.SHAMatched {
		t.Errorf("RestoreArchive SHAMatched is false")
	}
	restoredContent, err := os.ReadFile(filepath.Join(restoreDir, "hello.txt"))
	if err != nil || string(restoredContent) != "hello world" {
		t.Errorf("restored file mismatch: %s (%v)", string(restoredContent), err)
	}

	// 2. Now toggle obfuscation off for this target and stream again
	noObf := false
	targetCfg.Obfuscate = &noObf

	// modify file so fingerprint changes
	_ = os.WriteFile(filepath.Join(sourceDir, "hello.txt"), []byte("hello world v2"), 0644)

	res2, err := StreamArchive(ctx, targetCfg, cfg, providers, nil)
	if err != nil {
		t.Fatalf("StreamArchive (plain) failed: %v", err)
	}

	if res2.CloudKey != canonicalKey {
		t.Fatalf("expected CloudKey '%s', got '%s'", canonicalKey, res2.CloudKey)
	}

	// Verify the plain archive exists and the old obfuscated archive was cleaned up
	objectsAfterPlain, err := memProv.List(ctx, "")
	if err != nil {
		t.Fatalf("failed listing after plain: %v", err)
	}
	for _, obj := range objectsAfterPlain {
		if strings.HasPrefix(obj.Name, res1.CloudKey) {
			t.Errorf("old obfuscated object was not cleaned up: %s", obj.Name)
		}
	}
	plainFound := false
	for _, obj := range objectsAfterPlain {
		if strings.HasPrefix(obj.Name, canonicalKey) {
			plainFound = true
		}
	}
	if !plainFound {
		t.Errorf("plain archive not found in storage: %+v", objectsAfterPlain)
	}

	// 3. Now toggle obfuscation back on and stream again
	targetCfg.Obfuscate = nil // back to default (obfuscated)
	_ = os.WriteFile(filepath.Join(sourceDir, "hello.txt"), []byte("hello world v3"), 0644)

	res3, err := StreamArchive(ctx, targetCfg, cfg, providers, nil)
	if err != nil {
		t.Fatalf("StreamArchive (re-obfuscated) failed: %v", err)
	}
	if res3.CloudKey != res1.CloudKey {
		t.Fatalf("expected CloudKey '%s', got '%s'", res1.CloudKey, res3.CloudKey)
	}

	// Verify plain object was cleaned up
	objectsAfterReObf, err := memProv.List(ctx, "")
	if err != nil {
		t.Fatalf("failed listing after re-obf: %v", err)
	}
	for _, obj := range objectsAfterReObf {
		if strings.HasPrefix(obj.Name, canonicalKey) {
			t.Errorf("plain object was not cleaned up after re-obfuscation: %s", obj.Name)
		}
	}
	_ = path.Base("")
}

// TestObfuscatedCustomSaltAndMultiRecipient verifies H3: archives pushed with a
// custom obfuscation_salt and multiple Age recipients can be inspected, catted,
// diffed, and restored using the 2nd recipient's secret key.
func TestObfuscatedCustomSaltAndMultiRecipient(t *testing.T) {
	ctx := context.Background()

	kp1, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("failed generating keypair 1: %v", err)
	}
	kp2, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("failed generating keypair 2: %v", err)
	}

	sourceDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(sourceDir, ".env"), []byte("SECRET_TOKEN=ok\n"), 0644)

	targetCfg := config.TargetConfig{
		Name: "multi-rec-app",
		Path: sourceDir,
		Type: "generic",
	}

	cfg := &config.Config{
		Namespace: "workstation",
		Security: config.SecurityConfig{
			Encrypt:         true,
			AgePublicKeys:   []string{kp1.PublicKey, kp2.PublicKey},
			ObfuscationSalt: "custom-random-salt-hex-9876543210",
		},
		Destinations: []config.DestinationConfig{
			{Name: "mem", Provider: "memory"},
		},
	}

	memProv := storage.NewMemoryProvider("mem")
	providers := map[string]storage.Provider{"mem": memProv}

	res, err := StreamArchive(ctx, targetCfg, cfg, providers, nil)
	if err != nil {
		t.Fatalf("StreamArchive failed: %v", err)
	}

	expectedObf := config.ObfuscatedCloudKey("workstation", "multi-rec-app", cfg.Security.ObfuscationSalt)
	if res.CloudKey != expectedObf {
		t.Fatalf("expected CloudKey %q, got %q", expectedObf, res.CloudKey)
	}

	canonicalKey := config.CanonicalCloudKey("workstation", "multi-rec-app")
	salt := cfg.ObfuscationSalt()

	// Inspect using 2nd recipient secret key + config salt
	entries, meta, err := InspectArchive(ctx, memProv, canonicalKey, kp2.SecretKey, "", salt)
	if err != nil {
		t.Fatalf("InspectArchive with 2nd recipient + custom salt failed: %v", err)
	}
	if len(entries) == 0 || meta == nil {
		t.Fatalf("expected entries and metadata, got entries=%d meta=%v", len(entries), meta)
	}

	// Cat using 2nd recipient secret key + config salt
	var buf strings.Builder
	if _, err := CatFileFromArchive(ctx, memProv, canonicalKey, ".env", kp2.SecretKey, &buf, salt); err != nil {
		t.Fatalf("CatFileFromArchive with 2nd recipient + custom salt failed: %v", err)
	}
	if buf.String() != "SECRET_TOKEN=ok\n" {
		t.Fatalf("unexpected cat output: %q", buf.String())
	}

	// Diff using 2nd recipient secret key + config salt
	diffRes, err := CompareTargetWithRemote(ctx, memProv, targetCfg, "workstation", kp2.SecretKey, salt)
	if err != nil {
		t.Fatalf("CompareTargetWithRemote failed: %v", err)
	}
	if diffRes.Status != StatusSynced {
		t.Fatalf("expected StatusSynced, got %s (%s)", diffRes.Status, diffRes.Summary)
	}

	// Restore using 2nd recipient secret key + config salt
	restoreDir := t.TempDir()
	restoreRes, err := RestoreArchive(ctx, memProv, canonicalKey, restoreDir, kp2.SecretKey, true, salt)
	if err != nil {
		t.Fatalf("RestoreArchive with 2nd recipient + custom salt failed: %v", err)
	}
	if !restoreRes.SHAMatched {
		t.Errorf("expected SHA match on restore")
	}
	got, err := os.ReadFile(filepath.Join(restoreDir, ".env"))
	if err != nil || string(got) != "SECRET_TOKEN=ok\n" {
		t.Fatalf("restored .env mismatch: %q (%v)", string(got), err)
	}
}
