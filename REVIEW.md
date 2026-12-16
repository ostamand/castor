# Castor Code Review — 2026-09-15

Scope: full read of `internal/engine`, `internal/storage`, `internal/config`, the main CLI
commands (`push`, `pull`, `prune`, `remove`, `init`, `upgrade`), `sysinfo/systemd`, `auth`,
`install.sh`, and the CI/release workflows. `go vet ./...` and `go test -race ./...` were green
at the time of review.

Overall the codebase is in good shape: clean package boundaries, atomic config/state writes,
sensible test coverage. The findings below are ordered by how much they threaten the core
promise of a backup tool — *the previous good copy survives a failed run*.

Status legend: `[ ]` open · `[x]` fixed.

### Fixed in this pass (C1–C4, H1)

| Change | Files | Regression test |
|---|---|---|
| `storage.Aborter` + `AbortWriter`; temp-file+rename local writer; `Abort()` on GCS/GDrive/Dropbox/memory writers; `MultiDestinationWriter.Abort()` and abort-on-Close for failed destinations | `internal/storage/{provider,local,gcs,gdrive,dropbox,memory,multiwriter}.go` | `internal/storage/abort_test.go` |
| Pipeline aborts instead of committing on archive/flush/encrypt failure; in-stream size circuit breaker (`ErrArchiveTooLarge`); hard error on `encrypt=true` without keys | `internal/engine/pipeline.go` | `internal/engine/pipeline_abort_test.go` |
| Non-streamed destinations marked `Synced=false` when content/key changed | `internal/cli/push.go` | `internal/cli/push_partial_dest_test.go` |
| Old-key cleanup only on destinations that succeeded | `internal/cli/push.go` | `internal/cli/push_migration_test.go` |
| `remove --purge` deletes under state/obfuscated/canonical keys without the legacy `archives/` prefix | `internal/cli/remove.go` | `internal/cli/remove_purge_test.go` |

---

## Critical — can destroy the last good backup

### C1. A failed push overwrites the previous good archive on every provider `[x]`

`StreamArchive` always calls `multiWriter.Close()` even when `ArchiveTarget` returned an error
(`internal/engine/pipeline.go`). Every provider commits on `Close()`:

- **Local**: `NewWriter` opens the real path with `O_TRUNC` (`internal/storage/local.go`), so
  the old archive is truncated the moment the push *starts*. Ctrl-C, a crash, laptop sleep, or an
  unreadable file mid-walk leaves a corrupt file and the old one is gone.
- **GDrive**: `pw.Close()` sends EOF → the resumable upload finalizes with partial content over
  the existing file ID (`internal/storage/gdrive.go`).
- **Dropbox**: `upload_session/finish` with `mode: overwrite` commits the partial session
  (`internal/storage/dropbox.go`).
- **GCS**: `Writer.Close()` commits; `CloseWithError` is never used.

The function then returns before writing metadata, so the remote ends up with a corrupt archive
plus the *stale* sidecar (SHA mismatch on verify).

**Fix**: introduce `storage.AbortableWriter` (`Abort() error`). Local writes to a temp file in the
same directory and renames on `Close()`; GCS uses `CloseWithError`; GDrive closes the pipe with an
error so the upload never finalizes; Dropbox drops the upload session without `finish`.
`MultiDestinationWriter.Abort()` fans out, and the pipeline aborts instead of closing whenever
archiving, compression, or encryption failed. The circuit breaker (H1) uses the same path.

### C2. `castor push -d <one>` silently makes every other destination stale forever `[x]`

Fingerprint is stored per target, `Synced` per destination. After a `-d local-nas` push of changed
content the state fingerprint is updated and the untouched `google-drive` entry keeps
`Synced: true` (`internal/cli/push.go`). The next full push sees "content unchanged, all synced"
and skips it. Nothing ever re-syncs until content changes again. The per-target `CloudKey` field
has the analogous problem for vault migration with `-d`.

**Fix**: when content changed (or the cloud key migrated), mark every destination that was *not*
streamed in this run as `Synced: false` so the next push picks it up via the "Sync to X" path.

### C3. `cleanOldRemoteArtifacts` deletes old archives on destinations that just failed `[x]`

It iterates `job.destinationsToStream` rather than the destinations that succeeded
(`internal/cli/push.go`), so a key migration + upload failure on one destination deletes that
destination's only copy.

**Fix**: only delete on destinations with `res.DestErrors[d] == nil`.

### C4. `castor remove --purge` doesn't delete the real archive `[x]`

It targets `"archives/" + canonicalKey` (`internal/cli/remove.go`). With obfuscation on by default
the archive is at `<ns>/vault/<hash>`, and GCS/GDrive/Dropbox never strip the legacy `archives/`
prefix — so on cloud providers purge is a no-op even for non-obfuscated targets.
`remove_test.go` doesn't cover `--purge`.

**Fix**: derive the remote paths from `state.CloudKey` (falling back to `config.TargetCloudKey`),
and also delete the canonical/alternate key to clean up pre-migration leftovers. Add a test using
the in-memory provider.

---

## High

### H1. Circuit breaker fires after the upload completes `[x]`

`internal/engine/pipeline.go` checks `cipherBytes > maxBytes` only after `Close()`. A 50 GB
archive is fully streamed and *then* rejected — and the previous archive is already overwritten
(C1). **Fix**: enforce the ceiling inside the stream (a bounded writer) and abort.

### H2. Git fingerprint misses real changes `[ ]`

`GitFingerprint` (`internal/engine/fingerprint.go`) hashes HEAD + branch + `status --porcelain`
+ a stash *bool*. So: editing an already-modified file again, editing an untracked file, adding a
second stash, updating a non-checked-out branch or a tag → no re-push, contradicting the
"uncommitted WIP edits" fidelity claim. **Fix**: hash `git for-each-ref` output plus `mtime:size`
of each path in the status output.

### H3. Pull can't find vault archives with `obfuscation_salt` set or multi-recipient keys `[ ]`

`TargetCloudKey` prefers `ObfuscationSalt`, but pipeline cleanup, pull, prune, and
`locateRemoteArchiveImpl` all hard-code `AgePublicKeys[0]` — and `locate` derives it from the
*secret key* (`internal/engine/inspect.go`), so restoring with the 2nd recipient's key fails.
**Fix**: pull already has `cfg`; compute the cloud key once and pass it through.

### H4. Restore is destructive on the live repo `[ ]`

`pull` defaults to the target's real path and does `os.RemoveAll(.git)` before
`git clone --mirror` (`internal/engine/restore.go`). If the clone fails, the live repo's history
is gone. Also: the mirror clone leaves `remote.origin` pointing at the deleted bundle with
`mirror=true`; the original remotes, `.git/config`, and hooks are lost; and `branch := "main"`
with `symbolic-ref` (which doesn't validate) leaves a dangling HEAD for `master` repos without
metadata or detached HEADs, after which `reset --mixed` fails.
**Fix**: restore into a temp dir and swap (or rename `.git` aside); store `git remote -v` in
metadata and re-apply; use the commit SHA with `update-ref --no-deref HEAD` for detached HEADs.

### H5. Pull's "Overwrite" option is broken `[ ]`

Choosing option 2 in the conflict prompt leaves `pullForce=false`, so `RestoreArchive` errors on
the first existing file (`internal/cli/pull.go`). The prompt text also says "cloud archive" for
a local-dir conflict.

---

## Medium

- **Git bundle is buffered entirely in RAM** (`internal/engine/archive.go`). A multi-GB repo
  means multi-GB RSS. The temp-file fallback is the safer default; relax the "zero disk"
  principle to "no intermediate tarballs".
- **`castor cat` must stream past the bundle first.** `.castor/repo.bundle` is the first tar
  entry, so plucking `.env` decrypts the whole git history. Write the bundle last.
- **Symlink traversal in restore** (`internal/engine/restore.go`): `filepath.Join(dir, "/etc")`
  makes absolute link targets look contained, then a later `link/x` entry writes through the
  symlink. Reject absolute `Linkname`s and lstat path components (or `os.Root` on Go 1.24+).
- **Submodules / nested repos**: `.git` inside subdirs is skipped and `bundle --all` only covers
  the superproject, so submodule history is lost.
- **Scheduled runs are logged as "manual"**: nothing sets `CASTOR_SCHEDULED=1`; add
  `Environment=CASTOR_SCHEDULED=1` to the unit (`internal/sysinfo/systemd.go`). Quote
  `ExecStart` too.
- **Google Drive revisions**: `Files.Update` on the same file ID keeps up to 30 days of
  revisions that count against quota — a daily 1 GB archive can consume ~30 GB. Delete prior
  revisions or create-then-delete.
- **No context cancellation / signal handling**: `push` uses `context.Background()`;
  SIGINT/SIGTERM (systemd stop) kills mid-upload with no cleanup. No retry/backoff on Dropbox
  429/5xx either.
- **No checksum verification** in `install.sh` or `castor upgrade` even though the release
  publishes `checksums.txt`; `upgrade` doesn't check the download's HTTP status, and
  `os.Rename` from `/tmp` to `/usr/local/bin` fails on EXDEV (works only because it falls through
  to `sudo install`).
- **OAuth `state` is the constant `"castor-state"`** and never checked on the callback
  (`internal/auth/auth.go`); the Google flow has no PKCE while Dropbox does.

---

## Low / gaps

- `compression = "xz"` is accepted and used for the *filename*, but the payload is always zstd —
  `restore.sh` will fail on it. Reject it in `Validate`.
- `TargetConfig.Namespace` is dead config; `age_private_key_file` works for `cat/diff/inspect`
  but not `pull/verify`, doesn't expand `~`, and doesn't skip `age-keygen` comment lines.
- Non-git fingerprints always use `Rules.Generic.Excludes` regardless of target type → spurious
  re-pushes for `documents`/`media`.
- `TargetsSynced: len(changedTargetNames) - len(fatalErrors)` (`push.go`) goes negative when one
  target fails on multiple destinations.
- `GitFingerprint` runs three times per target (push, `StreamArchive`, `writeGitBundle`).
- Obfuscation salt defaults to the age *public* key; the README's "cannot rainbow-table" claim
  only holds if that key never leaks. Generating a random `obfuscation_salt` at `init` would make
  the claim true.
- `demo/` is untracked and contains nested `.git` dirs, a throwaway `AGE-SECRET-KEY` (label it as
  a demo key), and Go files that `go test ./...` compiles. Give `demo/**` a build-ignore or its
  own module before committing it.
- `security.encrypt = true` + `age_public_keys = []` is caught by `Validate`, but `pipeline.go`
  would still silently upload plaintext with a `.age` name if it ever got past — worth a hard
  error there too.
