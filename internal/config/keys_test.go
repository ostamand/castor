package config

import (
	"testing"
)

func TestCanonicalCloudKey(t *testing.T) {
	tests := []struct {
		name       string
		namespace  string
		targetName string
		want       string
	}{
		{"Simple target", "test", "castor", "test/castor"},
		{"Hierarchical target", "test", "git/castor", "test/git/castor"},
		{"Trimmed slashes", "test/", "/castor/", "test/castor"},
		{"Empty namespace", "", "castor", "castor"},
		{"Empty target", "test", "", "test"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CanonicalCloudKey(tt.namespace, tt.targetName)
			if got != tt.want {
				t.Errorf("CanonicalCloudKey(%q, %q) = %q, want %q", tt.namespace, tt.targetName, got, tt.want)
			}
		})
	}
}

func TestArchiveFileName(t *testing.T) {
	tests := []struct {
		name        string
		compression string
		encrypted   bool
		want        string
	}{
		{"castor", "zstd", true, "castor.tar.zst.age"},
		{"docs", "xz", false, "docs.tar.xz"},
		{"app", "", true, "app.tar.zst.age"},
	}
	for _, tt := range tests {
		got := ArchiveFileName(tt.name, tt.compression, tt.encrypted)
		if got != tt.want {
			t.Errorf("ArchiveFileName(%q, %q, %v) = %q, want %q", tt.name, tt.compression, tt.encrypted, got, tt.want)
		}
	}
}

func TestCleanArchiveKey(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"archives/test/castor.tar.zst.age", "test/castor"},
		{"test/castor.tar.zst.age", "test/castor"},
		{"test/castor", "test/castor"},
		{"archives/test/git/castor.tar.xz.age", "test/git/castor"},
	}
	for _, tt := range tests {
		got := CleanArchiveKey(tt.input)
		if got != tt.want {
			t.Errorf("CleanArchiveKey(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestResolveCanonicalKey(t *testing.T) {
	ns := "test"
	targets := []TargetConfig{
		{Name: "castor", Path: "~/Work/git/castor"},
		{Name: "git/private", Path: "~/Work/git/private"},
	}

	tests := []struct {
		name       string
		identifier string
		want       string
	}{
		{"Resolve by name", "castor", "test/castor"},
		{"Resolve hierarchical name", "git/private", "test/git/private"},
		{"Resolve by canonical key", "test/castor", "test/castor"},
		{"Resolve with archive extension", "test/castor.tar.zst.age", "test/castor"},
		{"Resolve unknown target", "unknown", "test/unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResolveCanonicalKey(tt.identifier, ns, targets)
			if got != tt.want {
				t.Errorf("ResolveCanonicalKey(%q, %q) = %q, want %q", tt.identifier, ns, got, tt.want)
			}
		})
	}
}

func TestObfuscatedCloudKey(t *testing.T) {
	k1 := ObfuscatedCloudKey("ostamand", "ai-images/castor", "salt1")
	k2 := ObfuscatedCloudKey("ostamand", "ai-images/castor", "salt1")
	k3 := ObfuscatedCloudKey("ostamand", "ai-images/castor", "salt2")
	k4 := ObfuscatedCloudKey("ostamand", "git/castor", "salt1")

	// Deterministic
	if k1 != k2 {
		t.Errorf("expected deterministic hash: %s != %s", k1, k2)
	}

	// Different salt yields different hash
	if k1 == k3 {
		t.Errorf("expected different hash with different salt: %s == %s", k1, k3)
	}

	// Different target yields different hash
	if k1 == k4 {
		t.Errorf("expected different hash with different target: %s == %s", k1, k4)
	}

	// Format check: ostamand/vault/<16 hex chars>
	if len(k1) != len("ostamand/vault/")+16 {
		t.Errorf("expected length %d, got %d for %s", len("ostamand/vault/")+16, len(k1), k1)
	}
}

func TestTargetCloudKey(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Namespace = "ostamand"
	cfg.Security.Encrypt = true
	cfg.Security.AgePublicKeys = []string{"age1lu4m2262yxwt5wehqc7f6pj7msncluh4j8pe6lw49206v3amuefsxcj40s"}

	// Default: obfuscated
	tDefault := TargetConfig{Name: "git/castor"}
	if !cfg.IsTargetObfuscated(tDefault) {
		t.Errorf("expected default target to be obfuscated")
	}
	keyDefault := TargetCloudKey(cfg, tDefault)
	if keyDefault == "ostamand/git/castor" {
		t.Errorf("expected obfuscated key, got plain: %s", keyDefault)
	}

	// Explicitly false: plain
	bFalse := false
	tPlain := TargetConfig{Name: "git/castor", Obfuscate: &bFalse}
	if cfg.IsTargetObfuscated(tPlain) {
		t.Errorf("expected target with Obfuscate=false to not be obfuscated")
	}
	keyPlain := TargetCloudKey(cfg, tPlain)
	if keyPlain != "ostamand/git/castor" {
		t.Errorf("expected plain key 'ostamand/git/castor', got: %s", keyPlain)
	}

	// Encryption disabled: always plain
	cfg.Security.Encrypt = false
	if cfg.IsTargetObfuscated(tDefault) {
		t.Errorf("expected target to not be obfuscated when encryption is disabled")
	}
	keyNoEnc := TargetCloudKey(cfg, tDefault)
	if keyNoEnc != "ostamand/git/castor" {
		t.Errorf("expected plain key when encryption is disabled, got: %s", keyNoEnc)
	}
}
