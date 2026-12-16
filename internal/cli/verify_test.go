package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/crypto"
)

func TestResolveSingleDestinationSkipsDisabled(t *testing.T) {
	cfg := &config.Config{
		Destinations: []config.DestinationConfig{
			{Name: "old-nas", Provider: "local", Path: "/tmp/old", Disabled: true},
			{Name: "active-nas", Provider: "local", Path: "/tmp/active", Disabled: false},
		},
	}

	d, err := resolveSingleDestination(cfg, "", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d.Name != "active-nas" {
		t.Fatalf("expected active-nas, got %s", d.Name)
	}

	if _, err := resolveSingleDestination(cfg, "old-nas", false); err == nil {
		t.Fatalf("expected error selecting disabled destination explicitly")
	}

	if _, err := resolveSingleDestination(cfg, "nonexistent", false); err == nil {
		t.Fatalf("expected error selecting nonexistent destination")
	}
}

func TestLoadAgePrivateKeyFileSkipsComments(t *testing.T) {
	kp, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}

	keyFile := filepath.Join(t.TempDir(), "keys.txt")
	content := "# created: 2026-12-16T00:00:00Z\n# public key: " + kp.PublicKey + "\n\n" + kp.SecretKey + "\n"
	if err := os.WriteFile(keyFile, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}

	got, err := loadAgePrivateKeyFile(keyFile)
	if err != nil {
		t.Fatalf("loadAgePrivateKeyFile failed: %v", err)
	}
	if got != kp.SecretKey {
		t.Fatalf("expected %q, got %q", kp.SecretKey, got)
	}
}

func TestVerifyReturnsErrorOnMissingArchive(t *testing.T) {
	tmp := t.TempDir()
	localVault := filepath.Join(tmp, "vault")
	targetDir := filepath.Join(tmp, "proj")
	_ = os.MkdirAll(localVault, 0755)
	_ = os.MkdirAll(targetDir, 0755)
	_ = os.WriteFile(filepath.Join(targetDir, "main.go"), []byte("package main\n"), 0644)

	kp, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.Namespace = "testns"
	cfg.Security.AgePublicKeys = []string{kp.PublicKey}
	cfg.Destinations = []config.DestinationConfig{
		{Name: "local", Provider: "local", Path: localVault},
	}
	cfg.Targets = []config.TargetConfig{
		{Name: "missing-proj", Path: targetDir, Type: "generic"},
	}

	cfgFile := filepath.Join(tmp, "config.toml")
	if err := config.SaveConfig(cfgFile, cfg); err != nil {
		t.Fatal(err)
	}

	prevCfg := cfgPath
	prevDest := verifyDest
	prevKey := verifySecretKey
	prevNs := verifyNamespace
	defer func() {
		cfgPath = prevCfg
		verifyDest = prevDest
		verifySecretKey = prevKey
		verifyNamespace = prevNs
	}()

	cfgPath = cfgFile
	verifyDest = ""
	verifySecretKey = kp.SecretKey
	verifyNamespace = ""

	if err := runVerify(verifyCmd, nil); err == nil {
		t.Fatalf("expected runVerify to return non-nil error when archive is missing")
	}
}

func TestParseChecksumForAsset(t *testing.T) {
	manifest := "abcdef0123456789  castor-linux-amd64\n1122334455667788 *castor-darwin-arm64\n"

	got, ok := parseChecksumForAsset(manifest, "castor-linux-amd64")
	if !ok || got != "abcdef0123456789" {
		t.Fatalf("expected abcdef0123456789, got %q (ok=%v)", got, ok)
	}

	got, ok = parseChecksumForAsset(manifest, "castor-darwin-arm64")
	if !ok || got != "1122334455667788" {
		t.Fatalf("expected 1122334455667788, got %q (ok=%v)", got, ok)
	}

	if _, ok := parseChecksumForAsset(manifest, "castor-windows-amd64"); ok {
		t.Fatalf("expected missing asset to return ok=false")
	}
}
