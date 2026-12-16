package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/ostamand/castor/internal/tui"
	"github.com/spf13/cobra"
)

var upgradeCmd = &cobra.Command{
	Use:   "upgrade",
	Short: "Self-update the Castor binary in-place from GitHub Releases",
	Long: `Queries GitHub Releases for the latest version, downloads the precompiled binary for your
operating system and architecture, verifies its SHA-256 checksum, atomically swaps the binary in-place,
and refreshes LLM agent skills.`,
	RunE: runUpgrade,
}

type gitHubRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// parseChecksumForAsset extracts the expected SHA-256 hex digest for assetName from checksums.txt content.
func parseChecksumForAsset(checksumsText, assetName string) (string, bool) {
	for _, line := range strings.Split(checksumsText, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			name := strings.TrimPrefix(fields[1], "*")
			if name == assetName {
				return strings.ToLower(fields[0]), true
			}
		}
	}
	return "", false
}

func formatVersionDisplay(v string) string {
	if len(v) > 0 && v[0] >= '0' && v[0] <= '9' {
		return "v" + v
	}
	return v
}

func runUpgrade(cmd *cobra.Command, args []string) error {
	curVer := currentVersion()
	fmt.Printf("🦫 Castor · Current version: %s (%s/%s)\n", formatVersionDisplay(curVer), runtime.GOOS, runtime.GOARCH)
	fmt.Println("Checking GitHub Releases for updates...")

	httpClient := &http.Client{Timeout: 2 * time.Minute}
	resp, err := httpClient.Get("https://api.github.com/repos/ostamand/castor/releases/latest")
	if err != nil {
		return fmt.Errorf("failed to check latest release: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		fmt.Printf("Up to date or no GitHub release assets found (HTTP %d).\n", resp.StatusCode)
		refreshAgentSkills(httpClient)
		return nil
	}

	var rel gitHubRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return fmt.Errorf("failed to parse release metadata: %w", err)
	}

	cleanTag := strings.TrimPrefix(rel.TagName, "v")
	if cleanTag == curVer {
		fmt.Println(lipgloss.NewStyle().Foreground(tui.ColorSuccess).Bold(true).Render(
			fmt.Sprintf("✔ Castor is already up to date (%s).", formatVersionDisplay(curVer)),
		))
		refreshAgentSkills(httpClient)
		return nil
	}

	targetAsset := fmt.Sprintf("castor-%s-%s", runtime.GOOS, runtime.GOARCH)
	var downloadURL, checksumsURL string
	for _, a := range rel.Assets {
		if a.Name == targetAsset {
			downloadURL = a.BrowserDownloadURL
		} else if a.Name == "checksums.txt" {
			checksumsURL = a.BrowserDownloadURL
		}
	}

	if downloadURL == "" {
		fmt.Printf("Release %s exists, but no precompiled binary found for %s/%s.\n", rel.TagName, runtime.GOOS, runtime.GOARCH)
		refreshAgentSkills(httpClient)
		return nil
	}

	// Fail closed: require checksums.txt in release assets to verify binary integrity
	if checksumsURL == "" {
		return fmt.Errorf("release %s is missing checksums.txt; refusing unverified binary upgrade", rel.TagName)
	}

	csResp, err := httpClient.Get(checksumsURL)
	if err != nil {
		return fmt.Errorf("failed to download checksums.txt: %w", err)
	}
	csBody, readErr := io.ReadAll(csResp.Body)
	csResp.Body.Close()
	if csResp.StatusCode != http.StatusOK || readErr != nil {
		return fmt.Errorf("failed to fetch checksums.txt (HTTP %d)", csResp.StatusCode)
	}
	expectedSHA, ok := parseChecksumForAsset(string(csBody), targetAsset)
	if !ok {
		return fmt.Errorf("checksums.txt does not contain an entry for %s", targetAsset)
	}

	execPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to locate current executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(execPath); err == nil && resolved != "" {
		execPath = resolved
	}

	fmt.Printf("Downloading %s from %s...\n", rel.TagName, downloadURL)
	binResp, err := httpClient.Get(downloadURL)
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	defer binResp.Body.Close()

	if binResp.StatusCode != http.StatusOK {
		return fmt.Errorf("binary download failed with HTTP %d", binResp.StatusCode)
	}

	// Stage in the same directory as execPath when writable to avoid cross-device EXDEV on os.Rename.
	var tmpFile string
	var out *os.File
	sameDirTmp, err := os.CreateTemp(filepath.Dir(execPath), ".castor-update-*")
	if err == nil {
		out = sameDirTmp
		tmpFile = sameDirTmp.Name()
		_ = out.Chmod(0755)
	} else {
		fallbackTmp, err2 := os.CreateTemp("", "castor-update-*")
		if err2 != nil {
			return fmt.Errorf("failed to create update file: %w", err2)
		}
		out = fallbackTmp
		tmpFile = fallbackTmp.Name()
		_ = out.Chmod(0755)
	}
	defer os.Remove(tmpFile)

	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, hasher), binResp.Body); err != nil {
		out.Close()
		return fmt.Errorf("failed to write update: %w", err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("failed to flush update file: %w", err)
	}

	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(actualSHA, expectedSHA) {
		return fmt.Errorf("SHA-256 checksum mismatch for %s! expected %s, got %s (aborting upgrade)", targetAsset, expectedSHA, actualSHA)
	}
	fmt.Printf("✔ Verified SHA-256 checksum (%s...)\n", actualSHA[:12])

	// Replace current executable
	if err := os.Rename(tmpFile, execPath); err != nil {
		// Attempt elevated replacement if permission denied (e.g. /usr/local/bin)
		if _, lookErr := exec.LookPath("sudo"); lookErr == nil {
			cmd := exec.Command("sudo", "install", "-m", "755", tmpFile, execPath)
			cmd.Stdin = os.Stdin
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("atomic in-place binary swap failed for %s: %w (re-run with sudo: sudo castor upgrade)", execPath, err)
			}
		} else {
			return fmt.Errorf("permission denied writing to %s: %w", execPath, err)
		}
	}

	refreshAgentSkills(httpClient)

	fmt.Println(lipgloss.NewStyle().Foreground(tui.ColorSuccess).Bold(true).Render(
		fmt.Sprintf("✔ Successfully upgraded Castor to %s in-place!", rel.TagName),
	))
	return nil
}

func refreshAgentSkills(client *http.Client) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	skillsDir := filepath.Join(home, ".gemini", "config", "skills")
	_ = os.MkdirAll(filepath.Join(skillsDir, "castor-cli"), 0755)
	_ = os.MkdirAll(filepath.Join(skillsDir, "castor-customizer"), 0755)

	rawURL := "https://raw.githubusercontent.com/ostamand/castor/main"
	downloadSkillFile(client, rawURL+"/skills/castor-cli/SKILL.md", filepath.Join(skillsDir, "castor-cli", "SKILL.md"))
	downloadSkillFile(client, rawURL+"/skills/castor-customizer/SKILL.md", filepath.Join(skillsDir, "castor-customizer", "SKILL.md"))
}

func downloadSkillFile(client *http.Client, url, destPath string) {
	resp, err := client.Get(url)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	data, err := io.ReadAll(resp.Body)
	if err == nil && len(data) > 0 {
		_ = os.WriteFile(destPath, data, 0644)
	}
}
