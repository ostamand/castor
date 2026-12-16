package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/ostamand/castor/internal/config"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/option"
)

// Scope constants for Google Drive API
const (
	ScopeGDrive = "https://www.googleapis.com/auth/drive.file"
)

// Default Google OAuth client credentials for Castor desktop CLI.
// Can be injected at compile time via -ldflags:
//   -X github.com/ostamand/castor/internal/auth.defaultClientID=...
//   -X github.com/ostamand/castor/internal/auth.defaultClientSecret=...
var (
	defaultClientID     string
	defaultClientSecret string
)

// OAuthConfig defines the default OAuth client for Castor desktop CLI (Google Drive)
var OAuthConfig = &oauth2.Config{
	ClientID:     defaultClientID,
	ClientSecret: defaultClientSecret,
	Scopes: []string{
		ScopeGDrive,
	},
	Endpoint: google.Endpoint,
}

func init() {
	if cid := os.Getenv("CASTOR_GOOGLE_CLIENT_ID"); cid != "" {
		OAuthConfig.ClientID = cid
	}
	if csec := os.Getenv("CASTOR_GOOGLE_CLIENT_SECRET"); csec != "" {
		OAuthConfig.ClientSecret = csec
	}
}

// HasValidCredentials checks if stored Google credentials exist
func HasValidCredentials() bool {
	credsPath := config.DefaultCredentialsPath()
	data, err := os.ReadFile(credsPath)
	if err != nil {
		return false
	}
	var token oauth2.Token
	if err := json.Unmarshal(data, &token); err != nil {
		return false
	}
	return token.AccessToken != "" || token.RefreshToken != ""
}

// StoredCredentials holds OAuth tokens and optional client credentials on disk
type StoredCredentials struct {
	oauth2.Token
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
}

// generateOAuthState returns a cryptographically random URL-safe state parameter.
func generateOAuthState() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// persistingTokenSource wraps an oauth2.TokenSource and persists refreshed tokens to disk.
type persistingTokenSource struct {
	mu      sync.Mutex
	src     oauth2.TokenSource
	lastTok string
	saveFn  func(*oauth2.Token) error
}

func (p *persistingTokenSource) Token() (*oauth2.Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	tok, err := p.src.Token()
	if err != nil {
		return nil, err
	}
	if tok.AccessToken != "" && tok.AccessToken != p.lastTok {
		if p.saveFn != nil {
			if err := p.saveFn(tok); err == nil {
				p.lastTok = tok.AccessToken
			}
		} else {
			p.lastTok = tok.AccessToken
		}
	}
	return tok, nil
}

// GetGoogleClientOptions returns ClientOptions using stored OAuth token for Google Drive if present
func GetGoogleClientOptions(ctx context.Context) ([]option.ClientOption, error) {
	credsPath := config.DefaultCredentialsPath()
	data, err := os.ReadFile(credsPath)
	if err != nil {
		return nil, nil
	}

	var creds StoredCredentials
	if err := json.Unmarshal(data, &creds); err != nil {
		return nil, fmt.Errorf("corrupt credentials file: %w", err)
	}

	conf := *OAuthConfig
	if conf.ClientID == "" && creds.ClientID != "" {
		conf.ClientID = creds.ClientID
	}
	if conf.ClientSecret == "" && creds.ClientSecret != "" {
		conf.ClientSecret = creds.ClientSecret
	}

	baseSource := conf.TokenSource(ctx, &creds.Token)
	tokenSource := &persistingTokenSource{
		src:     baseSource,
		lastTok: creds.Token.AccessToken,
		saveFn: func(t *oauth2.Token) error {
			return SaveCredentials(credsPath, t, conf.ClientID, conf.ClientSecret)
		},
	}
	return []option.ClientOption{option.WithTokenSource(tokenSource)}, nil
}

// SaveCredentials persists an OAuth token and client credentials to ~/.config/castor/credentials.json
func SaveCredentials(path string, token *oauth2.Token, clientID, clientSecret string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	creds := StoredCredentials{
		Token:        *token,
		ClientID:     clientID,
		ClientSecret: clientSecret,
	}
	data, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".credentials.tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// SaveToken persists an OAuth token to ~/.config/castor/credentials.json with mode 0600
func SaveToken(path string, token *oauth2.Token) error {
	var clientID, clientSecret string
	if existing, err := os.ReadFile(path); err == nil {
		var old StoredCredentials
		if err := json.Unmarshal(existing, &old); err == nil {
			clientID = old.ClientID
			clientSecret = old.ClientSecret
		}
	}
	if clientID == "" {
		clientID = OAuthConfig.ClientID
	}
	if clientSecret == "" {
		clientSecret = OAuthConfig.ClientSecret
	}
	return SaveCredentials(path, token, clientID, clientSecret)
}

// OpenBrowser opens a URL in the user's default browser
func OpenBrowser(url string) {
	var cmd string
	var args []string

	switch runtime.GOOS {
	case "windows":
		cmd = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", url}
	case "darwin":
		cmd = "open"
		args = []string{url}
	default:
		cmd = "xdg-open"
		args = []string{url}
	}

	_ = exec.Command(cmd, args...).Start()
}

// Login runs the browser-based OAuth 2.0 loopback authentication flow
func Login(ctx context.Context, scopes ...string) (*oauth2.Token, error) {
	if OAuthConfig.ClientID == "" || OAuthConfig.ClientSecret == "" {
		return nil, fmt.Errorf("Google OAuth credentials not configured: set CASTOR_GOOGLE_CLIENT_ID and CASTOR_GOOGLE_CLIENT_SECRET environment variables or build with -ldflags")
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("failed to start local loopback listener: %w", err)
	}
	defer listener.Close()

	port := listener.Addr().(*net.TCPAddr).Port
	redirectURL := fmt.Sprintf("http://127.0.0.1:%d/callback", port)

	conf := *OAuthConfig
	if len(scopes) > 0 {
		conf.Scopes = scopes
	}
	conf.RedirectURL = redirectURL

	state, err := generateOAuthState()
	if err != nil {
		return nil, fmt.Errorf("failed to generate OAuth state: %w", err)
	}
	verifier, challenge, err := generatePKCE()
	if err != nil {
		return nil, fmt.Errorf("failed to generate PKCE challenge: %w", err)
	}

	authURL := conf.AuthCodeURL(
		state,
		oauth2.AccessTypeOffline,
		oauth2.ApprovalForce,
		oauth2.SetAuthURLParam("code_challenge", challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	)

	codeChan := make(chan string, 1)
	errChan := make(chan error, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		gotState := r.URL.Query().Get("state")
		if subtle.ConstantTimeCompare([]byte(gotState), []byte(state)) != 1 {
			http.Error(w, "Invalid OAuth state parameter", http.StatusBadRequest)
			return
		}
		code := r.URL.Query().Get("code")
		if code == "" {
			http.Error(w, "Authorization code missing", http.StatusBadRequest)
			select {
			case errChan <- fmt.Errorf("missing authorization code"):
			default:
			}
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<html><body style="font-family: sans-serif; text-align: center; padding-top: 50px;">
			<h2>🦫 Castor Authorization Successful!</h2>
			<p>You may now close this browser tab and return to your terminal.</p>
		</body></html>`)
		select {
		case codeChan <- code:
		default:
		}
	})

	srv := &http.Server{Handler: mux}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	go func() {
		_ = srv.Serve(listener)
	}()

	OpenBrowser(authURL)

	select {
	case code := <-codeChan:
		token, err := conf.Exchange(ctx, code, oauth2.SetAuthURLParam("code_verifier", verifier))
		if err != nil {
			return nil, fmt.Errorf("token exchange failed: %w", err)
		}
		credsPath := config.DefaultCredentialsPath()
		if err := SaveToken(credsPath, token); err != nil {
			return nil, fmt.Errorf("failed to save token: %w", err)
		}
		return token, nil
	case err := <-errChan:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(3 * time.Minute):
		return nil, fmt.Errorf("authentication timed out after 3 minutes")
	}
}
