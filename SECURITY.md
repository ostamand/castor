# Security Policy

## Cryptographic Design

Castor is designed around client-side, zero-knowledge archiving:

- **Encryption:** Archives and sidecar manifests (`.tar.zst.age`, `.meta.json.age`) are encrypted locally before leaving your machine using [Age](https://age-encryption.org/) (`filippo.io/age`, X25519 + ChaCha20-Poly1305).
- **Write-Only Backup Hosts:** Only your Age public recipient key (`age1...`) is stored in `config.toml` for backups. Castor never writes your private secret key (`AGE-SECRET-KEY-1...`) to disk.
- **Zero-Metadata Cloud Vaults:** By default when encryption is enabled, remote paths are obfuscated using HMAC-SHA256 keyed by `security.obfuscation_salt` (randomly generated on `castor init`) and namespace (`<namespace>/vault/<hash>`), preventing storage providers from observing repository names or folder hierarchies.
- **Integrity Verification:** Ciphertext SHA-256 checksums are stored inside the encrypted `.meta.json.age` sidecar manifest and verified on `castor verify` and `castor pull`.
- **Restore Safety:** Tar extraction blocks path traversal (`..`), rejects absolute symlink targets, rejects escaping hardlinks, and refuses writing through extracted symlink directories.
- **OAuth & Credentials:** OAuth 2.0 loopback flows use PKCE (`S256`) and random `state` verification. Stored OAuth tokens are written atomically with mode `0600`.
- **Supply Chain:** GitHub Releases publish `checksums.txt`, which both `install.sh` and `castor upgrade` verify via SHA-256 before installing binaries.

## Supported Versions

Security fixes are applied to the latest release on the `main` branch.

## Reporting a Vulnerability

If you discover a security vulnerability in Castor (including cryptographic flaws, path traversal issues, credential leaks, or data-loss bugs):

1. **Please do not open a public GitHub issue.**
2. Report it privately via [GitHub Security Advisories](https://github.com/ostamand/castor/security/advisories/new) on `ostamand/castor`.
3. Include a clear description, reproduction steps or proof-of-concept, and affected version/commit.

We aim to acknowledge reports within 48 hours and coordinate a fix and disclosure timeline with you.
