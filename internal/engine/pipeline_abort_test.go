package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/crypto"
	"github.com/ostamand/castor/internal/storage"
)

// TestStreamArchiveAbortPreservesPreviousArchive verifies that when a push fails
// mid-stream (here: the size circuit breaker trips), no destination commits the
// partial payload and the previously stored archive + sidecar remain intact.
func TestStreamArchiveAbortPreservesPreviousArchive(t *testing.T) {
	ctx := context.Background()

	kp, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("keypair: %v", err)
	}

	testDir := t.TempDir()
	// 512 KiB of random (incompressible) data so the ciphertext clearly exceeds the ceiling
	big := make([]byte, 512*1024)
	_, _ = rand.Read(big)
	_ = os.WriteFile(filepath.Join(testDir, "blob.bin"), big, 0644)

	target := config.TargetConfig{
		Name:        "app",
		Path:        testDir,
		Type:        "generic",
		Compression: "zstd",
		MaxSizeGB:   64.0 / (1024 * 1024), // 64 KiB
	}
	cfg := &config.Config{
		Namespace: "ws",
		Security: config.SecurityConfig{
			Encrypt:       true,
			AgePublicKeys: []string{kp.PublicKey},
		},
		Performance: config.PerformanceConfig{CompressionLevel: 3, MaxWorkers: 1},
		Destinations: []config.DestinationConfig{
			{Name: "mem", Provider: "memory"},
			{Name: "disk", Provider: "local"},
		},
	}

	vaultDir := t.TempDir()
	memProv := storage.NewMemoryProvider("mem")
	localProv, err := storage.NewLocalProvider("disk", vaultDir)
	if err != nil {
		t.Fatalf("local provider: %v", err)
	}
	providers := map[string]storage.Provider{"mem": memProv, "disk": localProv}

	// Seed a previous good archive + sidecar on both destinations
	cloudKey := config.TargetCloudKey(cfg, target)
	archiveObj := filepath.ToSlash(filepath.Join(filepath.Dir(cloudKey), config.ArchiveFileName(filepath.Base(cloudKey), "zstd", true)))
	metaObj := filepath.ToSlash(filepath.Join(filepath.Dir(cloudKey), config.MetadataFileName(filepath.Base(cloudKey), true)))
	seed := func(prov storage.Provider, name string, payload []byte) {
		w, err := prov.NewWriter(ctx, name)
		if err != nil {
			t.Fatalf("seed writer %s: %v", name, err)
		}
		_, _ = w.Write(payload)
		if err := w.Close(); err != nil {
			t.Fatalf("seed close %s: %v", name, err)
		}
	}
	for _, p := range []storage.Provider{memProv, localProv} {
		seed(p, archiveObj, []byte("PREVIOUS-GOOD-ARCHIVE"))
		seed(p, metaObj, []byte("PREVIOUS-GOOD-META"))
	}

	_, err = StreamArchive(ctx, target, cfg, providers, nil)
	if err == nil {
		t.Fatalf("expected circuit breaker error, got nil")
	}
	if !errors.Is(err, ErrArchiveTooLarge) {
		t.Fatalf("expected ErrArchiveTooLarge, got: %v", err)
	}

	// Memory destination: previous archive and sidecar untouched
	if data, ok := memProv.GetData(archiveObj); !ok || !bytes.Equal(data, []byte("PREVIOUS-GOOD-ARCHIVE")) {
		t.Fatalf("memory archive was clobbered by aborted push: ok=%v data=%q", ok, data)
	}
	if data, ok := memProv.GetData(metaObj); !ok || !bytes.Equal(data, []byte("PREVIOUS-GOOD-META")) {
		t.Fatalf("memory sidecar was clobbered by aborted push: ok=%v data=%q", ok, data)
	}

	// Local destination: previous archive untouched and no temp files left behind
	data, err := os.ReadFile(filepath.Join(vaultDir, filepath.FromSlash(archiveObj)))
	if err != nil {
		t.Fatalf("local archive missing after aborted push: %v", err)
	}
	if !bytes.Equal(data, []byte("PREVIOUS-GOOD-ARCHIVE")) {
		t.Fatalf("local archive was clobbered by aborted push: %q", data)
	}
	_ = filepath.Walk(vaultDir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && bytes.Contains([]byte(info.Name()), []byte(".castor-tmp-")) {
			t.Errorf("temp file left behind after abort: %s", p)
		}
		return nil
	})
}

// TestStreamArchiveRefusesPlaintextWhenEncryptEnabledWithoutKeys guards the pipeline
// against silently uploading plaintext under a .age name.
func TestStreamArchiveRefusesPlaintextWhenEncryptEnabledWithoutKeys(t *testing.T) {
	ctx := context.Background()
	testDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(testDir, "a.txt"), []byte("hello"), 0644)

	target := config.TargetConfig{Name: "app", Path: testDir, Type: "generic", Compression: "zstd"}
	cfg := &config.Config{
		Namespace:    "ws",
		Security:     config.SecurityConfig{Encrypt: true, AgePublicKeys: nil},
		Performance:  config.PerformanceConfig{CompressionLevel: 3, MaxWorkers: 1},
		Destinations: []config.DestinationConfig{{Name: "mem", Provider: "memory"}},
	}
	memProv := storage.NewMemoryProvider("mem")

	_, err := StreamArchive(ctx, target, cfg, map[string]storage.Provider{"mem": memProv}, nil)
	if err == nil {
		t.Fatalf("expected error when encrypt=true with no keys")
	}
	if objs, _ := memProv.List(ctx, ""); len(objs) != 0 {
		t.Fatalf("nothing must be uploaded, got %d objects", len(objs))
	}
}
