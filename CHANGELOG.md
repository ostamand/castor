# Changelog

All notable changes to Castor are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- **Zero-Metadata Cloud Vaults:** Obfuscates remote archive paths into keyed HMAC-SHA256 hashes (`<namespace>/vault/<hash>`) by default when encryption is enabled, with random `obfuscation_salt` generated on `castor init` and automatic server-side vault migration during `castor push`.
- **Atomic, Abort-Safe Streaming Writers:** Failed or interrupted uploads (including `SIGINT`/`SIGTERM` or circuit-breaker trips) now abort cleanly across Local, Google Drive, Dropbox, and GCS without overwriting the previous good archive.
- **In-Stream Size Circuit Breaker:** Enforces `max_archive_size_gb` mid-stream and aborts before committing oversized archives.
- **Release Supply-Chain Verification:** `install.sh` and `castor upgrade` now verify SHA-256 checksums against the release `checksums.txt`.
- **Git Remote Preservation:** Captures configured Git remotes in encrypted sidecar metadata and restores them cleanly on `castor pull`.
- **Feature Walkthrough Demos:** Added 4 reproducible VHS terminal demos and updated README/skills.
- **Security Policy:** Added `SECURITY.md` documenting Castor's cryptographic design and vulnerability disclosure process.

### Fixed
- **Dropbox File-Prefix Lookup:** `DropboxProvider.List` now falls back to listing the parent folder when given a file prefix, fixing `pull`, `cat`, `diff`, `inspect`, and `verify` on Dropbox.
- **Dropbox Transient Resilience:** Added exponential backoff retries for Dropbox HTTP 429 and 5xx responses.
- **Git Fingerprinting Accuracy:** `GitFingerprint` now hashes all refs (`git for-each-ref`), full stash list, and file metadata (`mtime`, `size`, `mode`) for modified and untracked working-tree files.
- **Vault Lookup with Custom Salt & Multi-Recipient Keys:** `pull`, `cat`, `diff`, `inspect`, `verify`, `ls`, and `prune` now honor `security.obfuscation_salt` and multi-recipient Age keys.
- **Non-Destructive Git Restore:** `RestoreArchive` and `restore.sh` clone into a staging directory before swapping `.git`, remove the temporary bundle `origin`, and properly handle non-`main` default branches and detached HEADs.
- **Symlink Traversal Hardening:** `RestoreArchive` rejects absolute symlink targets, escaping hardlinks, and writes through extracted symlink parent directories.
- **`castor verify` Correctness:** Drains the full ciphertext stream before SHA-256 verification, accurately reports when sidecar SHA is absent, and exits non-zero when any archive fails verification.
- **`castor pull` Overwrite Prompt:** Selecting "Overwrite" in the interactive collision prompt now properly overwrites local files.
- **Partial `-d` Push & Cleanup Safety:** Non-streamed destinations are marked stale when content or cloud keys change, old-key cleanup only runs on destinations that succeeded, and `remove --purge` deletes obfuscated vault artifacts accurately.
- **Active Destination Selection:** `pull`, `verify`, `cat`, `diff`, and `ls` now skip disabled destinations by default and fail explicitly on unknown or disabled `--dest` flags.
- **OAuth Hardening:** Added cryptographically random `state` validation to Google and Dropbox OAuth flows, PKCE to Google OAuth, and automatic persistence of refreshed OAuth tokens to disk (`0600`).
- **Google Drive Revision Cleanup:** Best-effort pruning of superseded Drive file revisions after archive updates to prevent quota multiplication.
- **Systemd Scheduling & Run History:** Added `Environment=CASTOR_SCHEDULED=1` and quoted `ExecStart` to systemd units; fixed negative `TargetsSynced` counts on multi-destination failures.
- **Config & Key File Handling:** Rejects unsupported `compression = "xz"` in validation; expands `~` and skips `age-keygen` comments in `age_private_key_file` across all read/restore commands; uses target-type-specific excludes in non-git fingerprinting.
- **Fast `castor cat` Ordering:** Writes `.castor/repo.bundle` last in archives and streams bundles via a short-lived temp file rather than buffering multi-GB bundles in RAM.

## [0.1.0] - 2026-09-01

### Added
- Initial preview release of Castor CLI with Age encryption, Zstandard streaming, Git bundle support, Local/Google Drive/Dropbox/GCS providers, Lipgloss TUI, systemd timer management, and standalone `restore.sh`.
