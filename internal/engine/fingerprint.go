package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ostamand/castor/internal/config"
)

// ExcludesForTargetType returns the exclusion patterns for a given target type.
func ExcludesForTargetType(targetType string, rules config.RulesConfig) []string {
	switch targetType {
	case "git":
		return rules.Git.Excludes
	case "documents":
		return rules.Documents.Excludes
	case "media":
		return rules.Media.Excludes
	default:
		return rules.Generic.Excludes
	}
}

// GitFingerprint computes a fast fingerprint (<15ms) of a Git repository using default Git exclusions.
func GitFingerprint(repoPath string) (string, *GitMeta, error) {
	return GitFingerprintWithExcludes(repoPath, config.DefaultConfig().Rules.Git.Excludes)
}

// GitFingerprintWithExcludes computes a fast fingerprint of a Git repository,
// covering all refs (branches, tags, stashes), stash reflog, working tree file state
// (status + mtime/size/mode of dirty and untracked files), and non-excluded ignored files (e.g. .env).
func GitFingerprintWithExcludes(repoPath string, excludes []string) (string, *GitMeta, error) {
	// Verify it's a git repo
	if _, err := os.Stat(filepath.Join(repoPath, ".git")); err != nil {
		return "", nil, fmt.Errorf("not a git repository: %s", repoPath)
	}

	// 1. Get HEAD commit (may be empty on unborn branches/new repos)
	headCmd := exec.Command("git", "rev-parse", "--verify", "HEAD")
	headCmd.Dir = repoPath
	headOut, err := headCmd.Output()
	headCommit := ""
	if err == nil {
		headCommit = strings.TrimSpace(string(headOut))
	}

	// 2. Get current branch (symbolic-ref works even on unborn/orphan branches)
	branch := "HEAD"
	symCmd := exec.Command("git", "symbolic-ref", "--short", "-q", "HEAD")
	symCmd.Dir = repoPath
	if symOut, symErr := symCmd.Output(); symErr == nil {
		if b := strings.TrimSpace(string(symOut)); b != "" {
			branch = b
		}
	}

	// 3. Get all refs (branches, tags, remotes, refs/stash) so non-HEAD ref changes trigger a push
	refsCmd := exec.Command("git", "for-each-ref", "--format=%(refname) %(objectname)")
	refsCmd.Dir = repoPath
	refsOut, refsErr := refsCmd.Output()
	if refsErr != nil {
		return "", nil, fmt.Errorf("git for-each-ref failed in '%s': %w", repoPath, refsErr)
	}

	// 4. Get full stash list so adding/dropping/reordering multiple stashes changes the fingerprint
	stashListCmd := exec.Command("git", "stash", "list", "--format=%H %gd")
	stashListCmd.Dir = repoPath
	stashListOut, _ := stashListCmd.Output()
	stashListStr := strings.TrimSpace(string(stashListOut))

	stashCmd := exec.Command("git", "rev-parse", "--verify", "refs/stash")
	stashCmd.Dir = repoPath
	hasStash := stashCmd.Run() == nil

	// 5. Get status --porcelain=v1 -z -uall --ignored=matching
	// (captures staged, unstaged, untracked, and non-excluded ignored files like .env)
	statusCmd := exec.Command("git", "status", "--porcelain=v1", "-z", "-uall", "--ignored=matching")
	statusCmd.Dir = repoPath
	statusOut, statusErr := statusCmd.Output()
	if statusErr != nil {
		return "", nil, fmt.Errorf("git status failed in '%s': %w", repoPath, statusErr)
	}

	// 6. Capture locally configured git remotes so restore can re-apply them
	remotes := readGitRemotes(repoPath)

	h := sha256.New()
	fmt.Fprintf(h, "head:%s\n", headCommit)
	fmt.Fprintf(h, "branch:%s\n", branch)
	fmt.Fprintf(h, "refs:\n%s\n", strings.TrimSpace(string(refsOut)))
	fmt.Fprintf(h, "stashes:\n%s\n", stashListStr)
	if hasStash {
		fmt.Fprintf(h, "has_stash:true\n")
	}

	if len(remotes) > 0 {
		remoteNames := make([]string, 0, len(remotes))
		for k := range remotes {
			remoteNames = append(remoteNames, k)
		}
		sort.Strings(remoteNames)
		for _, rn := range remoteNames {
			fmt.Fprintf(h, "remote:%s=%s\n", rn, remotes[rn])
		}
	}

	// Parse NUL-separated porcelain entries and hash each path's status + stat metadata
	uncommittedCount := 0
	tokens := bytes.Split(statusOut, []byte{0})
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if len(tok) < 4 {
			continue
		}
		xy := string(tok[:2])
		relPath := string(tok[3:])

		// Renames/copies in -z format have a second NUL-terminated original path token
		origPath := ""
		if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
			if i+1 < len(tokens) {
				i++
				origPath = string(tokens[i])
			}
		}

		// Ignored entries ("!!"): only hash if NOT excluded by Castor's git exclude rules
		// (so editing .env triggers a push, while node_modules/build junk stays ignored)
		// and do NOT count them as uncommitted dirty files.
		if xy == "!!" {
			cleanRel := strings.TrimSuffix(relPath, "/")
			isDir := strings.HasSuffix(relPath, "/")
			excluded := false
			for _, ex := range excludes {
				if matched, _ := matchExclude(cleanRel, filepath.Base(cleanRel), isDir, ex); matched {
					excluded = true
					break
				}
			}
			if excluded {
				continue
			}
			fullPath := filepath.Join(repoPath, filepath.FromSlash(cleanRel))
			if info, statErr := os.Lstat(fullPath); statErr == nil {
				if info.IsDir() {
					// Hash non-excluded files inside ignored directories
					if dirFP, _, err := DirectoryFingerprint(fullPath, excludes); err == nil {
						fmt.Fprintf(h, "ign-dir:%s:%s\n", cleanRel, dirFP)
					}
				} else {
					fmt.Fprintf(h, "ign:%s:%d:%d:%d\n", cleanRel, info.ModTime().UnixNano(), info.Size(), info.Mode())
				}
			}
			continue
		}

		uncommittedCount++
		if origPath != "" {
			fmt.Fprintf(h, "orig:%s\n", origPath)
		}

		fullPath := filepath.Join(repoPath, filepath.FromSlash(relPath))
		if info, statErr := os.Lstat(fullPath); statErr == nil {
			fmt.Fprintf(h, "wt:%s:%s:%d:%d:%d\n", xy, relPath, info.ModTime().UnixNano(), info.Size(), info.Mode())
		} else {
			fmt.Fprintf(h, "wt:%s:%s:missing\n", xy, relPath)
		}
	}

	dirty := uncommittedCount > 0
	fingerprint := hex.EncodeToString(h.Sum(nil))

	gitMeta := &GitMeta{
		Commit:           headCommit,
		Branch:           branch,
		HasStash:         hasStash,
		Dirty:            dirty,
		UncommittedCount: uncommittedCount,
		Remotes:          remotes,
	}

	return fingerprint, gitMeta, nil
}

// readGitRemotes returns a map of locally configured remote name -> fetch URL from .git/config.
func readGitRemotes(repoPath string) map[string]string {
	cmd := exec.Command("git", "config", "--local", "--get-regexp", `^remote\..+\.url$`)
	cmd.Dir = repoPath
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	remotes := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}
		key := parts[0]
		urlVal := strings.TrimSpace(parts[1])
		// key format: remote.<name>.url
		name := strings.TrimPrefix(key, "remote.")
		name = strings.TrimSuffix(name, ".url")
		if name != "" && urlVal != "" {
			remotes[name] = urlVal
		}
	}
	if len(remotes) == 0 {
		return nil
	}
	return remotes
}

// DirectoryFingerprint fast-walks a directory tree hashing paths, mtimes, and sizes (<20ms)
func DirectoryFingerprint(dirPath string, excludes []string) (string, int64, error) {
	h := sha256.New()
	var totalBytes int64

	err := filepath.WalkDir(dirPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil // Skip unreadable paths without failing walk
		}

		rel, err := filepath.Rel(dirPath, p)
		if err != nil {
			return nil
		}
		if rel == "." {
			return nil
		}

		// Check exclusions
		name := d.Name()
		for _, ex := range excludes {
			if matched, skipDir := matchExclude(rel, name, d.IsDir(), ex); matched {
				if skipDir {
					return filepath.SkipDir
				}
				return nil
			}
		}

		info, err := d.Info()
		if err != nil {
			return nil
		}

		// Hash: relative path + mtime nano + size
		fmt.Fprintf(h, "%s:%d:%d\n", rel, info.ModTime().UnixNano(), info.Size())
		if !d.IsDir() {
			totalBytes += info.Size()
		}

		return nil
	})

	if err != nil {
		return "", 0, fmt.Errorf("failed directory fingerprint walk for '%s': %w", dirPath, err)
	}

	return hex.EncodeToString(h.Sum(nil)), totalBytes, nil
}
