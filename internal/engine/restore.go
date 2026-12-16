package engine

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/ostamand/castor/internal/crypto"
	"github.com/ostamand/castor/internal/storage"
)

// RestoreResult contains metrics of a completed restore
type RestoreResult struct {
	CanonicalKey string
	DestDir      string
	FilesPushed  int
	BytesPushed  int64
	Duration     time.Duration
	GitRestored  bool
	SHAMatched   bool
}

// isPathSafe checks that a resolved path stays within the allowed base directory
func isPathSafe(base, target string) bool {
	cleanBase := filepath.Clean(base)
	cleanTarget := filepath.Clean(target)
	if cleanTarget == cleanBase {
		return true
	}
	if cleanBase == string(filepath.Separator) {
		return strings.HasPrefix(cleanTarget, string(filepath.Separator))
	}
	return strings.HasPrefix(cleanTarget, cleanBase+string(filepath.Separator))
}

// isSymlinkTargetSafe checks that a symlink target is relative and resolves inside baseDir.
func isSymlinkTargetSafe(baseDir, linkPath, linkTarget string) bool {
	if linkTarget == "" || filepath.IsAbs(linkTarget) {
		return false
	}
	resolved := filepath.Join(filepath.Dir(linkPath), linkTarget)
	return isPathSafe(baseDir, resolved)
}

// isResolvedSymlinkContained verifies that a newly created symlink at linkPath does not
// escape realBase under POSIX component-by-component resolution (defeats chained
// symlink traversal such as a/b -> .. followed by escape -> a/b/../../etc/passwd).
func isResolvedSymlinkContained(realBase, linkPath string) bool {
	resolved, ok := resolvePathWithinBase(realBase, linkPath, 0)
	return ok && isPathSafe(realBase, resolved)
}

// resolvePathWithinBase performs POSIX-style component-by-component path resolution
// starting from realBase, following symlinks step-by-step and failing immediately if
// any intermediate step leaves realBase or exceeds the symlink hop limit.
func resolvePathWithinBase(realBase, targetPath string, depth int) (string, bool) {
	if depth > 40 {
		return "", false
	}
	if !isPathSafe(realBase, targetPath) {
		return "", false
	}
	rel, err := filepath.Rel(realBase, targetPath)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	if rel == "." {
		return realBase, true
	}

	cur := realBase
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i := 0; i < len(parts); i++ {
		part := parts[i]
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			cur = filepath.Dir(cur)
			if !isPathSafe(realBase, cur) {
				return "", false
			}
			continue
		}

		next := filepath.Join(cur, part)
		if !isPathSafe(realBase, next) {
			return "", false
		}

		fi, err := os.Lstat(next)
		if err != nil {
			if os.IsNotExist(err) {
				// Remaining path doesn't exist yet; continue stepping lexically
				// through remaining components (still rejecting any ".." escaping realBase).
				cur = next
				continue
			}
			return "", false
		}

		if fi.Mode()&os.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(next)
			if err != nil || linkTarget == "" || filepath.IsAbs(linkTarget) {
				return "", false
			}
			// Walk linkTarget's raw components from cur (the symlink's parent directory)
			// without collapsing ".." before evaluating any nested symlinks.
			resolvedLink, ok := walkRawTargetWithinBase(realBase, cur, linkTarget, depth+1)
			if !ok {
				return "", false
			}
			cur = resolvedLink
			continue
		}

		cur = next
	}
	return cur, isPathSafe(realBase, cur)
}

func walkRawTargetWithinBase(realBase, startDir, rawTarget string, depth int) (string, bool) {
	if depth > 40 || rawTarget == "" || filepath.IsAbs(rawTarget) {
		return "", false
	}
	cur := startDir
	for _, part := range strings.Split(filepath.ToSlash(rawTarget), "/") {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			cur = filepath.Dir(cur)
			if !isPathSafe(realBase, cur) {
				return "", false
			}
			continue
		}
		next := filepath.Join(cur, part)
		if !isPathSafe(realBase, next) {
			return "", false
		}
		fi, err := os.Lstat(next)
		if err != nil {
			if os.IsNotExist(err) {
				cur = next
				continue
			}
			return "", false
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			subTarget, err := os.Readlink(next)
			if err != nil {
				return "", false
			}
			resolvedSub, ok := walkRawTargetWithinBase(realBase, cur, subTarget, depth+1)
			if !ok {
				return "", false
			}
			cur = resolvedSub
			continue
		}
		cur = next
	}
	return cur, isPathSafe(realBase, cur)
}

// hasSymlinkParent reports whether any existing path component strictly inside baseDir
// on the way to targetPath is a symlink, preventing write-through-symlink traversal attacks.
func hasSymlinkParent(baseDir, targetPath string) bool {
	rel, err := filepath.Rel(baseDir, targetPath)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return true
	}
	parts := strings.Split(filepath.Dir(rel), string(filepath.Separator))
	cur := baseDir
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return false
			}
			return true
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// isHexCommitSHA checks that s looks like a 40- or 64-character hexadecimal Git commit SHA.
func isHexCommitSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

// RestoreArchive streams down, decrypts, and reconstitutes an archive into destDir
func RestoreArchive(
	ctx context.Context,
	prov storage.Provider,
	canonicalKey string,
	destDir string,
	secretKey string,
	overwrite bool,
	extraSalts ...string,
) (*RestoreResult, error) {
	start := time.Now()

	// 1. Locate archive object
	archiveObj, metaObj, err := locateRemoteArchive(ctx, prov, canonicalKey, secretKey, extraSalts...)
	if err != nil {
		return nil, fmt.Errorf("failed to locate archive '%s': %w", canonicalKey, err)
	}

	// 2. Fetch and parse sidecar metadata if available
	var meta *ArchiveMetadata
	if metaObj != "" {
		if metaR, err := prov.NewReader(ctx, metaObj); err == nil {
			meta, _ = ReadMetadata(metaR, secretKey, strings.HasSuffix(metaObj, ".age"))
			_ = metaR.Close()
		}
	}

	// 3. Open archive reader from cloud
	rawReader, err := prov.NewReader(ctx, archiveObj)
	if err != nil {
		return nil, fmt.Errorf("failed to open archive stream for '%s': %w", archiveObj, err)
	}
	defer rawReader.Close()

	// Tee reader into sha256 hasher to verify ciphertext
	hasher := sha256.New()
	teeReader := io.TeeReader(rawReader, hasher)

	// 4. In-memory decryption & decompression pipeline
	var decompressReader io.Reader = teeReader
	isEncrypted := strings.HasSuffix(archiveObj, ".age")
	if isEncrypted {
		decReader, err := crypto.DecryptStream(teeReader, secretKey)
		if err != nil {
			return nil, fmt.Errorf("decryption failed: %w", err)
		}
		defer decReader.Close()
		decompressReader = decReader
	}

	zstdReader, err := zstd.NewReader(decompressReader)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize zstd decompressor: %w", err)
	}
	defer zstdReader.Close()

	// 5. Unpack tar archive into destDir
	cleanDestDir := filepath.Clean(destDir)
	if err := os.MkdirAll(cleanDestDir, 0755); err != nil {
		return nil, err
	}
	realDestDir, err := filepath.EvalSymlinks(cleanDestDir)
	if err != nil {
		realDestDir = cleanDestDir
	}

	tr := tar.NewReader(zstdReader)
	var filesCount int
	var bytesCount int64
	var foundBundlePath string

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("corrupt tar stream: %w", err)
		}

		cleanRel := filepath.Clean(header.Name)
		if filepath.IsAbs(cleanRel) || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
			continue // Prevent path traversal attack
		}
		targetPath := filepath.Join(cleanDestDir, cleanRel)
		if !isPathSafe(cleanDestDir, targetPath) {
			continue
		}
		if hasSymlinkParent(cleanDestDir, targetPath) {
			continue // Refuse writing through an extracted symlink directory
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(targetPath, 0755); err != nil {
				return nil, err
			}

		case tar.TypeReg:
			if !overwrite {
				if _, err := os.Lstat(targetPath); err == nil {
					return nil, fmt.Errorf("destination file '%s' already exists (use --force to overwrite)", targetPath)
				}
			} else {
				// If an existing symlink sits at targetPath, remove it so we don't write through it
				if fi, err := os.Lstat(targetPath); err == nil && fi.Mode()&os.ModeSymlink != 0 {
					_ = os.Remove(targetPath)
				}
			}
			if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
				return nil, err
			}
			f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(header.Mode))
			if err != nil {
				return nil, err
			}
			n, err := io.Copy(f, tr)
			closeErr := f.Close()
			if err != nil {
				return nil, err
			}
			if closeErr != nil {
				return nil, fmt.Errorf("failed to flush file '%s': %w", targetPath, closeErr)
			}
			filesCount++
			bytesCount += n

			if cleanRel == filepath.Join(".castor", "repo.bundle") {
				foundBundlePath = targetPath
			}

		case tar.TypeSymlink:
			// Reject absolute symlink targets and relative targets escaping cleanDestDir
			if !isSymlinkTargetSafe(cleanDestDir, targetPath, header.Linkname) {
				continue
			}
			if !overwrite {
				if _, err := os.Lstat(targetPath); err == nil {
					return nil, fmt.Errorf("destination file '%s' already exists (use --force to overwrite)", targetPath)
				}
			}
			if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
				return nil, err
			}
			_ = os.Remove(targetPath)
			if err := os.Symlink(header.Linkname, targetPath); err != nil {
				return nil, err
			}
			// Verify the newly created symlink cannot traverse through existing symlinks to escape realDestDir
			if !isResolvedSymlinkContained(realDestDir, filepath.Join(realDestDir, cleanRel)) {
				_ = os.Remove(targetPath)
				continue
			}

		case tar.TypeLink:
			// Reject hardlinks that are absolute, escape cleanDestDir, or point to non-regular files/symlinks
			cleanLink := filepath.Clean(header.Linkname)
			if filepath.IsAbs(cleanLink) || cleanLink == ".." || strings.HasPrefix(cleanLink, ".."+string(filepath.Separator)) {
				continue
			}
			linkTarget := filepath.Join(cleanDestDir, cleanLink)
			if !isPathSafe(cleanDestDir, linkTarget) || hasSymlinkParent(cleanDestDir, linkTarget) {
				continue
			}
			linkInfo, statErr := os.Lstat(linkTarget)
			if statErr != nil || !linkInfo.Mode().IsRegular() {
				continue
			}
			if !overwrite {
				if _, err := os.Lstat(targetPath); err == nil {
					return nil, fmt.Errorf("destination file '%s' already exists (use --force to overwrite)", targetPath)
				}
			}
			if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
				return nil, err
			}
			_ = os.Remove(targetPath)
			if err := os.Link(linkTarget, targetPath); err != nil {
				return nil, err
			}
		}
	}

	// 6. If .castor/repo.bundle was found, reconstitute Git repository safely
	gitRestored := false
	if foundBundlePath != "" {
		if err := reconstituteGitRepo(cleanDestDir, foundBundlePath, meta); err != nil {
			_ = os.RemoveAll(filepath.Join(cleanDestDir, ".castor"))
			return nil, err
		}
		gitRestored = true
		_ = os.RemoveAll(filepath.Join(cleanDestDir, ".castor"))
	}

	// Drain remaining bytes through decompressor/decryptor/tee for full authentication & SHA verification
	_, _ = io.Copy(io.Discard, zstdReader)
	_, _ = io.Copy(io.Discard, decompressReader)
	_, _ = io.Copy(io.Discard, teeReader)
	calculatedSHA := hex.EncodeToString(hasher.Sum(nil))
	shaMatched := true
	if meta != nil && meta.Payload.ArchiveSHA256 != "" {
		shaMatched = strings.EqualFold(calculatedSHA, meta.Payload.ArchiveSHA256)
	}

	return &RestoreResult{
		CanonicalKey: canonicalKey,
		DestDir:      cleanDestDir,
		FilesPushed:  filesCount,
		BytesPushed:  bytesCount,
		Duration:     time.Since(start),
		GitRestored:  gitRestored,
		SHAMatched:   shaMatched,
	}, nil
}

// reconstituteGitRepo safely clones the bundle into a staging directory before swapping
// it into place as .git, preserving any existing .git if cloning fails, cleaning up the
// temporary bundle origin, re-applying saved remotes, and aligning HEAD accurately
// (including non-main default branches and detached HEADs).
func reconstituteGitRepo(destDir, bundlePath string, meta *ArchiveMetadata) error {
	castorDir := filepath.Join(destDir, ".castor")
	stagingGitDir := filepath.Join(castorDir, "git-staging")
	backupGitDir := filepath.Join(castorDir, "git-backup")
	gitDir := filepath.Join(destDir, ".git")

	_ = os.RemoveAll(stagingGitDir)
	_ = os.RemoveAll(backupGitDir)
	defer func() {
		_ = os.RemoveAll(stagingGitDir)
		_ = os.RemoveAll(backupGitDir)
	}()

	// 1. Clone bundle into staging dir first (existing .git is untouched if this fails)
	cloneCmd := exec.Command("git", "clone", "--mirror", "--", bundlePath, stagingGitDir)
	if out, err := cloneCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git clone --mirror failed: %s: %w", string(out), err)
	}

	// 2. Clean up temporary mirror remote pointing at the bundle file
	_ = exec.Command("git", "--git-dir", stagingGitDir, "remote", "remove", "origin").Run()
	_ = exec.Command("git", "--git-dir", stagingGitDir, "config", "--unset-all", "remote.origin.mirror").Run()

	// 3. Re-apply saved remotes from sidecar metadata (rejecting flag-like values)
	if meta != nil && meta.Git != nil && len(meta.Git.Remotes) > 0 {
		for name, urlVal := range meta.Git.Remotes {
			if name == "" || urlVal == "" || strings.HasPrefix(name, "-") || strings.HasPrefix(urlVal, "-") {
				continue
			}
			_ = exec.Command("git", "--git-dir", stagingGitDir, "remote", "add", "--", name, urlVal).Run()
		}
	}

	// 4. Convert bare mirror to working-tree repository
	cfgCmd := exec.Command("git", "--git-dir", stagingGitDir, "config", "core.bare", "false")
	if out, err := cfgCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git config core.bare=false failed: %s: %w", string(out), err)
	}

	// 5. Swap stagingGitDir into .git atomically (preserving backup until swap succeeds)
	hadExistingGit := false
	if _, err := os.Lstat(gitDir); err == nil {
		if err := os.Rename(gitDir, backupGitDir); err != nil {
			return fmt.Errorf("failed to stage existing .git backup: %w", err)
		}
		hadExistingGit = true
	}

	rollbackGit := func() {
		if hadExistingGit {
			_ = os.RemoveAll(gitDir)
			_ = os.Rename(backupGitDir, gitDir)
		}
	}

	if err := os.Rename(stagingGitDir, gitDir); err != nil {
		rollbackGit()
		return fmt.Errorf("failed to move reconstituted .git into place: %w", err)
	}

	// 6. Align HEAD without modifying unpacked working tree files
	if err := alignRestoredGitHead(destDir, meta); err != nil {
		rollbackGit()
		return err
	}

	// 7. Reset index to HEAD to reconcile with unpacked working tree files (if HEAD resolves)
	if exec.Command("git", "-C", destDir, "rev-parse", "--verify", "HEAD").Run() == nil {
		resetCmd := exec.Command("git", "-C", destDir, "reset", "--mixed")
		if out, err := resetCmd.CombinedOutput(); err != nil {
			rollbackGit()
			return fmt.Errorf("git reset --mixed failed: %s: %w", string(out), err)
		}
	}

	// 8. Re-enable stash reflog if refs/stash was preserved
	stashVerify := exec.Command("git", "-C", destDir, "rev-parse", "--verify", "refs/stash")
	if stashOut, err := stashVerify.Output(); err == nil {
		stashOID := strings.TrimSpace(string(stashOut))
		if isHexCommitSHA(stashOID) {
			stashMsg := "restored stash"
			if msgOut, err := exec.Command("git", "-C", destDir, "log", "-1", "--format=%s", stashOID).Output(); err == nil {
				trimmed := strings.TrimSpace(string(msgOut))
				if trimmed != "" {
					stashMsg = trimmed
				}
			}
			_ = exec.Command("git", "-C", destDir, "update-ref", "-d", "refs/stash").Run()
			if err := exec.Command("git", "-C", destDir, "stash", "store", "-m", stashMsg, "--", stashOID).Run(); err != nil {
				// Restore bare ref if stash store failed so the stash commit is never lost
				_ = exec.Command("git", "-C", destDir, "update-ref", "refs/stash", stashOID).Run()
			}
		}
	}

	return nil
}

// alignRestoredGitHead points HEAD to the recorded branch, detached commit, or bundle default branch.
func alignRestoredGitHead(destDir string, meta *ArchiveMetadata) error {
	// Case A: Detached HEAD recorded in metadata
	if meta != nil && meta.Git != nil && meta.Git.Branch == "HEAD" && isHexCommitSHA(meta.Git.Commit) {
		cmd := exec.Command("git", "-C", destDir, "update-ref", "--no-deref", "HEAD", meta.Git.Commit)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("failed to restore detached HEAD %s: %s: %w", meta.Git.Commit, string(out), err)
		}
		return nil
	}

	// Case B: Specific branch recorded in metadata and present in bundle
	if meta != nil && meta.Git != nil && meta.Git.Branch != "" && meta.Git.Branch != "HEAD" && !strings.HasPrefix(meta.Git.Branch, "-") {
		ref := "refs/heads/" + meta.Git.Branch
		if exec.Command("git", "-C", destDir, "rev-parse", "--verify", ref).Run() == nil {
			cmd := exec.Command("git", "-C", destDir, "symbolic-ref", "HEAD", ref)
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("git symbolic-ref HEAD %s failed: %s: %w", ref, string(out), err)
			}
			return nil
		}
	}

	// Case C: Bundle's own HEAD already points to a valid commit/ref (e.g. master or custom branch)
	if exec.Command("git", "-C", destDir, "rev-parse", "--verify", "HEAD").Run() == nil {
		return nil
	}

	// Case D: Pick main, master, or the first available branch head
	for _, candidate := range []string{"refs/heads/main", "refs/heads/master"} {
		if exec.Command("git", "-C", destDir, "rev-parse", "--verify", candidate).Run() == nil {
			if out, err := exec.Command("git", "-C", destDir, "symbolic-ref", "HEAD", candidate).CombinedOutput(); err != nil {
				return fmt.Errorf("git symbolic-ref HEAD %s failed: %s: %w", candidate, string(out), err)
			}
			return nil
		}
	}

	refsOut, err := exec.Command("git", "-C", destDir, "for-each-ref", "--format=%(refname)", "refs/heads").Output()
	if err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(refsOut)), "\n") {
			ref := strings.TrimSpace(line)
			if ref != "" {
				if out, err := exec.Command("git", "-C", destDir, "symbolic-ref", "HEAD", ref).CombinedOutput(); err != nil {
					return fmt.Errorf("git symbolic-ref HEAD %s failed: %s: %w", ref, string(out), err)
				}
				return nil
			}
		}
	}

	return nil
}
