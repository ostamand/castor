package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/ostamand/castor/internal/config"
	"github.com/ostamand/castor/internal/crypto"
	"github.com/ostamand/castor/internal/storage"
)

func TestEndToEndPipelineAndRestore(t *testing.T) {
	ctx := context.Background()

	// 1. Generate Age encryption keypair
	kp, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("failed generating Age keypair: %v", err)
	}

	// 2. Setup a realistic Git workspace with commits, stashes, and uncommitted edits
	sourceDir := t.TempDir()
	runGitCmd(t, sourceDir, "init")
	runGitCmd(t, sourceDir, "config", "user.name", "Castor Developer")
	runGitCmd(t, sourceDir, "config", "user.email", "dev@castor.local")

	// Commit 1
	mainGo := filepath.Join(sourceDir, "main.go")
	readme := filepath.Join(sourceDir, "README.md")
	_ = os.WriteFile(mainGo, []byte("package main\n\nfunc main() {}\n"), 0644)
	_ = os.WriteFile(readme, []byte("# My Core Project\n"), 0644)
	runGitCmd(t, sourceDir, "add", "main.go", "README.md")
	runGitCmd(t, sourceDir, "commit", "-m", "feat: initial commit")

	// Stash a WIP feature
	wipFile := filepath.Join(sourceDir, "wip.txt")
	_ = os.WriteFile(wipFile, []byte("experimental idea"), 0644)
	runGitCmd(t, sourceDir, "stash", "push", "-u", "-m", "wip-stash")

	// Commit 2
	featureGo := filepath.Join(sourceDir, "feature.go")
	_ = os.WriteFile(featureGo, []byte("package main\n\nfunc Feature() string { return \"ok\" }\n"), 0644)
	runGitCmd(t, sourceDir, "add", "feature.go")
	runGitCmd(t, sourceDir, "commit", "-m", "feat: add feature")

	// Uncommitted edits (both modified tracked file and new untracked file)
	modifiedMain := []byte("package main\n\n// Uncommitted modification\nfunc main() {}\n")
	_ = os.WriteFile(mainGo, modifiedMain, 0644)
	untrackedFile := filepath.Join(sourceDir, "config.local.json")
	untrackedContent := []byte("{\"local\": true, \"secret\": \"test-secret\"}")
	_ = os.WriteFile(untrackedFile, untrackedContent, 0644)

	// 3. Configure Castor
	targetCfg := config.TargetConfig{
		Name:            "my-core-project",
		Path:            sourceDir,
		Type:            "git",
		Compression:     "zstd",
		CreateGitBundle: true,
	}

	cfg := &config.Config{
		Namespace: "workstation",
		Security: config.SecurityConfig{
			Encrypt:       true,
			AgePublicKeys: []string{kp.PublicKey},
		},
		Performance: config.PerformanceConfig{
			CompressionLevel: 19,
			MaxWorkers:       2,
		},
		Destinations: []config.DestinationConfig{
			{Name: "mock-cloud", Provider: "memory"},
		},
	}

	memProv := storage.NewMemoryProvider("mock-cloud")
	providers := map[string]storage.Provider{
		"mock-cloud": memProv,
	}

	// 4. Run StreamArchive
	res, err := StreamArchive(ctx, targetCfg, cfg, providers, nil)
	if err != nil {
		t.Fatalf("StreamArchive failed: %v", err)
	}

	if res.Skipped {
		t.Fatalf("expected initial archive not to be skipped")
	}
	if res.UncompressedBytes == 0 || res.CipherBytes == 0 {
		t.Fatalf("expected positive byte counts, got uncompressed=%d, cipher=%d", res.UncompressedBytes, res.CipherBytes)
	}
	if res.ArchiveSHA256 == "" {
		t.Fatalf("expected non-empty ArchiveSHA256")
	}

	// Verify remote objects were created in memory provider
	objects, err := memProv.List(ctx, "")
	if err != nil {
		t.Fatalf("failed to list memory provider: %v", err)
	}
	if len(objects) < 2 {
		t.Fatalf("expected at least archive and sidecar manifest, got %d objects", len(objects))
	}

	var archiveObjName, metaObjName string
	for _, obj := range objects {
		if strings.HasSuffix(obj.Name, ".tar.zst.age") {
			archiveObjName = obj.Name
		}
		if strings.HasSuffix(obj.Name, ".meta.json.age") {
			metaObjName = obj.Name
		}
	}
	if archiveObjName == "" {
		t.Fatalf("archive object (.tar.zst.age) not found in storage")
	}
	if metaObjName == "" {
		t.Fatalf("sidecar manifest (.meta.json.age) not found in storage")
	}

	// 5. Test Decrypting Sidecar Metadata
	metaR, err := memProv.NewReader(ctx, metaObjName)
	if err != nil {
		t.Fatalf("failed to open metadata reader: %v", err)
	}
	sidecarMeta, err := ReadMetadata(metaR, kp.SecretKey, true)
	metaR.Close()
	if err != nil {
		t.Fatalf("ReadMetadata failed: %v", err)
	}

	if sidecarMeta.Namespace != "workstation" {
		t.Errorf("metadata namespace mismatch: got %s", sidecarMeta.Namespace)
	}
	if sidecarMeta.Payload.ArchiveSHA256 != res.ArchiveSHA256 {
		t.Errorf("SHA256 mismatch between result and sidecar: %s vs %s", res.ArchiveSHA256, sidecarMeta.Payload.ArchiveSHA256)
	}
	if sidecarMeta.Git == nil || !sidecarMeta.Git.Dirty || !sidecarMeta.Git.HasStash {
		t.Errorf("git metadata not recorded properly in sidecar: %+v", sidecarMeta.Git)
	}

	// 6. Test Collision Protection on Restore
	restoreDir := t.TempDir()
	collisionFile := filepath.Join(restoreDir, "main.go")
	_ = os.WriteFile(collisionFile, []byte("existing collision content"), 0644)

	_, err = RestoreArchive(ctx, memProv, res.CanonicalKey, restoreDir, kp.SecretKey, false)
	if err == nil {
		t.Fatalf("expected RestoreArchive to fail due to pre-existing file without overwrite flag")
	}

	// 7. Test Successful Restore (with overwrite=true)
	restoreRes, err := RestoreArchive(ctx, memProv, res.CanonicalKey, restoreDir, kp.SecretKey, true)
	if err != nil {
		t.Fatalf("RestoreArchive failed: %v", err)
	}

	if !restoreRes.SHAMatched {
		t.Errorf("expected ciphertext SHA-256 to match sidecar manifest")
	}
	if !restoreRes.GitRestored {
		t.Errorf("expected Git repository to be reconstituted from bundle")
	}

	// 8. Verify Restored File Contents
	restoredMain, err := os.ReadFile(filepath.Join(restoreDir, "main.go"))
	if err != nil {
		t.Fatalf("restored main.go missing: %v", err)
	}
	if string(restoredMain) != string(modifiedMain) {
		t.Errorf("uncommitted modifications were not restored! Got:\n%s\nWant:\n%s", string(restoredMain), string(modifiedMain))
	}

	restoredUntracked, err := os.ReadFile(filepath.Join(restoreDir, "config.local.json"))
	if err != nil {
		t.Fatalf("untracked file was not restored: %v", err)
	}
	if string(restoredUntracked) != string(untrackedContent) {
		t.Errorf("untracked file content mismatch: %s", string(restoredUntracked))
	}

	// Verify temporary .castor directory was cleaned up
	if _, err := os.Stat(filepath.Join(restoreDir, ".castor")); !os.IsNotExist(err) {
		t.Errorf(".castor temporary bundle directory was not cleaned up after restore")
	}

	// 9. Verify Git Commit History in Restored Repo
	logCmd := exec.Command("git", "log", "--oneline")
	logCmd.Dir = restoreDir
	logOut, err := logCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git log failed in restored repo: %s (%v)", string(logOut), err)
	}
	logStr := string(logOut)
	if !strings.Contains(logStr, "feat: initial commit") || !strings.Contains(logStr, "feat: add feature") {
		t.Errorf("git commit history was not reconstituted properly: %s", logStr)
	}

	// 10. Verify Git Stashes in Restored Repo
	stashCmd := exec.Command("git", "stash", "list")
	stashCmd.Dir = restoreDir
	stashOut, err := stashCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git stash list failed: %s (%v)", string(stashOut), err)
	}
	if !strings.Contains(string(stashOut), "wip-stash") {
		t.Errorf("stashes were not reconstituted into git repository: %s", string(stashOut))
	}

	// Recover the stash in restored repo to ensure 100% git object validity
	popCmd := exec.Command("git", "stash", "pop")
	popCmd.Dir = restoreDir
	popOut, err := popCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git stash pop failed in restored repo: %s (%v)", string(popOut), err)
	}
	recoveredWip, err := os.ReadFile(filepath.Join(restoreDir, "wip.txt"))
	if err != nil || string(recoveredWip) != "experimental idea" {
		t.Errorf("stash recovery failed: %s (%v)", string(recoveredWip), err)
	}
}

func TestSymlinkTraversalProtection(t *testing.T) {
	// Verify isPathSafe helper blocks path traversal
	baseDir := filepath.Join(os.TempDir(), "castor-restore-safe")

	safeCases := []string{
		filepath.Join(baseDir, "file.txt"),
		filepath.Join(baseDir, "sub", "file.txt"),
		baseDir,
	}
	for _, p := range safeCases {
		if !isPathSafe(baseDir, p) {
			t.Errorf("expected %q to be safe under %q", p, baseDir)
		}
	}

	dangerousCases := []string{
		filepath.Join(baseDir, "..", "escape.txt"),
		filepath.Join(baseDir, "..", "..", "etc", "passwd"),
		"/etc/passwd",
		os.TempDir(),
	}
	for _, p := range dangerousCases {
		if isPathSafe(baseDir, p) {
			t.Errorf("expected %q to be rejected under %q", p, baseDir)
		}
	}

	// Absolute symlink targets must be rejected even though filepath.Join strips leading /
	if isSymlinkTargetSafe(baseDir, filepath.Join(baseDir, "evil"), "/etc/passwd") {
		t.Errorf("expected absolute symlink target /etc/passwd to be rejected")
	}
	if isSymlinkTargetSafe(baseDir, filepath.Join(baseDir, "sub", "evil"), "../../outside") {
		t.Errorf("expected escaping relative symlink target to be rejected")
	}
	if !isSymlinkTargetSafe(baseDir, filepath.Join(baseDir, "sub", "ok"), "../file.txt") {
		t.Errorf("expected contained relative symlink target to be accepted")
	}
}

// TestRestoreBlocksMaliciousSymlinkArchive verifies that an archive containing
// an absolute symlink and a follow-up write through it cannot escape destDir.
func TestRestoreBlocksMaliciousSymlinkArchive(t *testing.T) {
	ctx := context.Background()
	outsideDir := t.TempDir()
	outsideTarget := filepath.Join(outsideDir, "pwned.txt")

	// Craft a malicious tar.zst archive with an absolute symlink to outsideDir and a write through it
	var rawBuf bytes.Buffer
	zw, err := zstd.NewWriter(&rawBuf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(zw)

	// 1. Absolute symlink: escape -> outsideDir
	_ = tw.WriteHeader(&tar.Header{
		Name:     "escape",
		Typeflag: tar.TypeSymlink,
		Linkname: outsideDir,
		Mode:     0777,
	})
	// 2. Write through symlink: escape/pwned.txt
	payload := []byte("should not land outside")
	_ = tw.WriteHeader(&tar.Header{
		Name:     "escape/pwned.txt",
		Typeflag: tar.TypeReg,
		Size:     int64(len(payload)),
		Mode:     0644,
	})
	_, _ = tw.Write(payload)
	// 3. Normal safe file
	safePayload := []byte("safe")
	_ = tw.WriteHeader(&tar.Header{
		Name:     "safe.txt",
		Typeflag: tar.TypeReg,
		Size:     int64(len(safePayload)),
		Mode:     0644,
	})
	_, _ = tw.Write(safePayload)

	_ = tw.Close()
	_ = zw.Close()

	memProv := storage.NewMemoryProvider("mem")
	w, err := memProv.NewWriter(ctx, "ns/evil.tar.zst")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(rawBuf.Bytes())
	_ = w.Close()

	destDir := t.TempDir()
	_, err = RestoreArchive(ctx, memProv, "ns/evil", destDir, "", true)
	if err != nil {
		t.Fatalf("RestoreArchive failed: %v", err)
	}

	if _, err := os.Stat(outsideTarget); !os.IsNotExist(err) {
		t.Fatalf("SECURITY FAILURE: malicious symlink wrote outside destDir to %s", outsideTarget)
	}
	if _, err := os.Lstat(filepath.Join(destDir, "escape")); !os.IsNotExist(err) {
		// If escape/pwned.txt created a real directory "escape" instead of a symlink, verify it is NOT a symlink
		fi, _ := os.Lstat(filepath.Join(destDir, "escape"))
		if fi != nil && fi.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("SECURITY FAILURE: absolute symlink was created in destDir")
		}
	}
	got, err := os.ReadFile(filepath.Join(destDir, "safe.txt"))
	if err != nil || string(got) != "safe" {
		t.Fatalf("safe file was not restored: %q (%v)", string(got), err)
	}
}

// TestRestorePreservesRemotesAndDetachedHead verifies H4:
// - Original git remotes are preserved and bundle origin is removed
// - Detached HEAD repositories restore cleanly without failing on 'main'
// - Existing .git is preserved if bundle reconstitution fails
func TestRestorePreservesRemotesAndDetachedHead(t *testing.T) {
	ctx := context.Background()
	kp, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}

	sourceDir := t.TempDir()
	runGitCmd(t, sourceDir, "init", "-b", "custom-trunk")
	runGitCmd(t, sourceDir, "config", "user.name", "Castor Dev")
	runGitCmd(t, sourceDir, "config", "user.email", "dev@castor.local")
	runGitCmd(t, sourceDir, "remote", "add", "origin", "git@github.com:ostamand/example.git")

	_ = os.WriteFile(filepath.Join(sourceDir, "a.txt"), []byte("v1\n"), 0644)
	runGitCmd(t, sourceDir, "add", "a.txt")
	runGitCmd(t, sourceDir, "commit", "-m", "c1")

	_ = os.WriteFile(filepath.Join(sourceDir, "a.txt"), []byte("v2\n"), 0644)
	runGitCmd(t, sourceDir, "add", "a.txt")
	runGitCmd(t, sourceDir, "commit", "-m", "c2")

	// Detach HEAD at c1
	runGitCmd(t, sourceDir, "checkout", "HEAD~1")
	c1Out, err := exec.Command("git", "-C", sourceDir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	c1SHA := strings.TrimSpace(string(c1Out))

	targetCfg := config.TargetConfig{
		Name:            "detached-repo",
		Path:            sourceDir,
		Type:            "git",
		Compression:     "zstd",
		CreateGitBundle: true,
	}
	cfg := &config.Config{
		Namespace: "workstation",
		Security: config.SecurityConfig{
			Encrypt:       true,
			AgePublicKeys: []string{kp.PublicKey},
		},
		Performance: config.PerformanceConfig{CompressionLevel: 19, MaxWorkers: 1},
		Destinations: []config.DestinationConfig{
			{Name: "mem", Provider: "memory"},
		},
	}

	memProv := storage.NewMemoryProvider("mem")
	res, err := StreamArchive(ctx, targetCfg, cfg, map[string]storage.Provider{"mem": memProv}, nil)
	if err != nil {
		t.Fatalf("StreamArchive failed: %v", err)
	}

	restoreDir := t.TempDir()
	if _, err := RestoreArchive(ctx, memProv, res.CanonicalKey, restoreDir, kp.SecretKey, true, cfg.ObfuscationSalt()); err != nil {
		t.Fatalf("RestoreArchive failed on detached HEAD repo: %v", err)
	}

	// Verify detached HEAD matches c1SHA
	restoredHeadOut, err := exec.Command("git", "-C", restoreDir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD failed: %v", err)
	}
	if strings.TrimSpace(string(restoredHeadOut)) != c1SHA {
		t.Errorf("expected detached HEAD %s, got %s", c1SHA, strings.TrimSpace(string(restoredHeadOut)))
	}

	// Verify origin remote was restored to original URL (not bundle path) and mirror=true is gone
	remoteOut, err := exec.Command("git", "-C", restoreDir, "remote", "get-url", "origin").Output()
	if err != nil {
		t.Fatalf("git remote get-url origin failed: %v", err)
	}
	if got := strings.TrimSpace(string(remoteOut)); got != "git@github.com:ostamand/example.git" {
		t.Errorf("expected restored origin remote 'git@github.com:ostamand/example.git', got %q", got)
	}
	if mirrorOut, err := exec.Command("git", "-C", restoreDir, "config", "--get", "remote.origin.mirror").Output(); err == nil && strings.TrimSpace(string(mirrorOut)) != "" {
		t.Errorf("expected remote.origin.mirror to be unset, got %q", string(mirrorOut))
	}
}

// TestRestoreBlocksChainedSymlinkEscape verifies that a multi-hop symlink chain
// (a/b -> .. followed by escape -> a/b/../../outside) cannot escape destDir.
func TestRestoreBlocksChainedSymlinkEscape(t *testing.T) {
	ctx := context.Background()
	var rawBuf bytes.Buffer
	zw, err := zstd.NewWriter(&rawBuf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(zw)

	_ = tw.WriteHeader(&tar.Header{Name: "a/", Typeflag: tar.TypeDir, Mode: 0755})
	_ = tw.WriteHeader(&tar.Header{Name: "a/b", Typeflag: tar.TypeSymlink, Linkname: "..", Mode: 0777})
	_ = tw.WriteHeader(&tar.Header{Name: "escape", Typeflag: tar.TypeSymlink, Linkname: "a/b/../../etc/passwd", Mode: 0777})
	_ = tw.Close()
	_ = zw.Close()

	memProv := storage.NewMemoryProvider("mem")
	w, err := memProv.NewWriter(ctx, "ns/chain.tar.zst")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(rawBuf.Bytes())
	_ = w.Close()

	destDir := t.TempDir()
	if _, err := RestoreArchive(ctx, memProv, "ns/chain", destDir, "", true); err != nil {
		t.Fatalf("RestoreArchive failed: %v", err)
	}

	if _, err := os.Lstat(filepath.Join(destDir, "escape")); !os.IsNotExist(err) {
		t.Fatalf("SECURITY FAILURE: chained symlink 'escape' was allowed to survive extraction")
	}
}

// TestGitFingerprintDetectsIgnoredEnvFile verifies that editing a .gitignored
// secret file (.env) that is NOT in Castor's exclude list changes the fingerprint.
func TestGitFingerprintDetectsIgnoredEnvFile(t *testing.T) {
	repoDir := t.TempDir()
	runGitCmd(t, repoDir, "init")
	runGitCmd(t, repoDir, "config", "user.name", "Castor Dev")
	runGitCmd(t, repoDir, "config", "user.email", "dev@castor.local")
	_ = os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte(".env\nnode_modules/\n"), 0644)
	_ = os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n"), 0644)
	runGitCmd(t, repoDir, "add", ".")
	runGitCmd(t, repoDir, "commit", "-m", "init")

	fp1, meta1, err := GitFingerprint(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	if meta1.Dirty {
		t.Fatalf("expected clean repo")
	}

	// Create .env (gitignored, NOT excluded by Castor) -> fingerprint MUST change, Dirty stays false
	_ = os.WriteFile(filepath.Join(repoDir, ".env"), []byte("API_KEY=v1\n"), 0600)
	fp2, meta2, err := GitFingerprint(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	if fp2 == fp1 {
		t.Fatalf("expected fingerprint to change when .gitignored .env is created")
	}
	if meta2.Dirty {
		t.Fatalf("expected .gitignored .env not to mark repo Dirty")
	}

	// Create node_modules/pkg.js (gitignored AND excluded by Castor) -> fingerprint MUST NOT change
	_ = os.MkdirAll(filepath.Join(repoDir, "node_modules"), 0755)
	_ = os.WriteFile(filepath.Join(repoDir, "node_modules", "pkg.js"), []byte("module.exports={}\n"), 0644)
	fp3, _, err := GitFingerprint(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	if fp3 != fp2 {
		t.Fatalf("expected excluded node_modules/ not to change fingerprint")
	}
}

