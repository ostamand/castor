package auth

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ostamand/castor/internal/config"
	"golang.org/x/oauth2"
)

func TestAuthCredentialsLifecycle(t *testing.T) {
	tmp := t.TempDir()
	credsFile := filepath.Join(tmp, "credentials.json")

	// Point default credentials path check to temp directory
	t.Setenv("HOME", tmp)

	// In empty directory, HasValidCredentials should return false
	if HasValidCredentials() {
		t.Errorf("expected HasValidCredentials to be false when no credentials exist")
	}

	opts, err := GetGoogleClientOptions(context.Background())
	if err != nil {
		t.Fatalf("unexpected error from GetGoogleClientOptions: %v", err)
	}
	if len(opts) != 0 {
		t.Errorf("expected 0 options when no credentials exist, got %d", len(opts))
	}

	// Save token
	testToken := &oauth2.Token{
		AccessToken:  "mock-access-token",
		RefreshToken: "mock-refresh-token",
		TokenType:    "Bearer",
		Expiry:       time.Now().Add(1 * time.Hour),
	}

	actualPath := config.DefaultCredentialsPath()
	if err := SaveToken(actualPath, testToken); err != nil {
		t.Fatalf("SaveToken failed: %v", err)
	}

	// Verify permissions
	fi, err := os.Stat(actualPath)
	if err != nil {
		t.Fatalf("failed to stat saved credentials: %v", err)
	}
	if fi.Mode().Perm() != 0600 {
		t.Errorf("expected mode 0600, got %v", fi.Mode().Perm())
	}

	// HasValidCredentials should now return true
	if !HasValidCredentials() {
		t.Errorf("expected HasValidCredentials to be true after saving token")
	}

	// GetGoogleClientOptions should return option
	opts, err = GetGoogleClientOptions(context.Background())
	if err != nil {
		t.Fatalf("GetGoogleClientOptions failed: %v", err)
	}
	if len(opts) != 1 {
		t.Errorf("expected 1 client option, got %d", len(opts))
	}
	_ = credsFile
}

type staticTokenSource struct {
	tok *oauth2.Token
}

func (s *staticTokenSource) Token() (*oauth2.Token, error) {
	return s.tok, nil
}

func TestOAuthStateAndPersistingTokenSource(t *testing.T) {
	s1, err := generateOAuthState()
	if err != nil {
		t.Fatalf("generateOAuthState failed: %v", err)
	}
	s2, err := generateOAuthState()
	if err != nil {
		t.Fatalf("generateOAuthState failed: %v", err)
	}
	if len(s1) < 24 || s1 == s2 {
		t.Fatalf("expected distinct high-entropy OAuth states, got %q and %q", s1, s2)
	}

	savedCount := 0
	var savedTok string
	inner := &staticTokenSource{tok: &oauth2.Token{AccessToken: "tok-1"}}
	pts := &persistingTokenSource{
		src:     inner,
		lastTok: "tok-0",
		saveFn: func(tok *oauth2.Token) error {
			savedCount++
			savedTok = tok.AccessToken
			return nil
		},
	}

	// First call observes changed token -> persists once
	if _, err := pts.Token(); err != nil {
		t.Fatal(err)
	}
	if savedCount != 1 || savedTok != "tok-1" {
		t.Fatalf("expected 1 save of tok-1, got count=%d tok=%q", savedCount, savedTok)
	}

	// Second call with same token -> does not rewrite disk
	if _, err := pts.Token(); err != nil {
		t.Fatal(err)
	}
	if savedCount != 1 {
		t.Fatalf("expected no duplicate save for unchanged token, got count=%d", savedCount)
	}

	// Rotated token -> persists again
	inner.tok = &oauth2.Token{AccessToken: "tok-2"}
	if _, err := pts.Token(); err != nil {
		t.Fatal(err)
	}
	if savedCount != 2 || savedTok != "tok-2" {
		t.Fatalf("expected 2nd save of tok-2, got count=%d tok=%q", savedCount, savedTok)
	}
}
