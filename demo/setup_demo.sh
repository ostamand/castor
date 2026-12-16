#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

DEMO_DIR="$REPO_ROOT/demo"
SAMPLE_DATA="$DEMO_DIR/sample_data/acme-service"
STORAGE_DIR="$DEMO_DIR/storage"
RESTORE_DIR="$DEMO_DIR/restored-app"
KEYS_FILE="$DEMO_DIR/keys.txt"
CONFIG_FILE="$DEMO_DIR/config.toml"

echo "🧹 Resetting Castor demo environment..."

# 1. Clean previous state
rm -rf "$STORAGE_DIR" "$RESTORE_DIR" "$REPO_ROOT/restored-app" "$SAMPLE_DATA" "$DEMO_DIR/state.json"
mkdir -p "$STORAGE_DIR" "$DEMO_DIR/sample_data"

# 2. Setup Age keys
PUB_KEY="age1n38y77a368j8un6j8p92u6dkuvclznwamucxrvw4d5xkwgm75y8qq9d7kg"
SEC_KEY="AGE-SECRET-KEY-1YLZ7NT7N8PHHLPS97EM9TE3XK73MZVJDZFW3CMFSSE0NR020XS5Q34ZHJG"

cat << EOF > "$KEYS_FILE"
# Castor Demo Age Keypair
# public key: $PUB_KEY
$SEC_KEY
EOF
chmod 600 "$KEYS_FILE"

# 3. Write demo config.toml
cat << EOF > "$CONFIG_FILE"
namespace = "workstation"

[performance]
max_workers = 2
compression_level = 19

[safety]
max_archive_size_gb = 5.0

[security]
encrypt = true
obfuscate = true
encryption_method = "age"
age_public_keys = [
    "$PUB_KEY"
]

[[destinations]]
name = "local-vault"
provider = "local"
path = "$STORAGE_DIR"

[[targets]]
name = "acme-service"
path = "$SAMPLE_DATA"
type = "git"
compression = "zstd"
create_git_bundle = true
EOF

# 4. Create sample Git project
mkdir -p "$SAMPLE_DATA/config"

cat << 'EOF' > "$SAMPLE_DATA/README.md"
# Acme Cloud Service 🦫

High-throughput distributed ledger and payment orchestration microservice.

## Core Features
- Zero-disk streaming cryptography
- Asynchronous reconciliation pipeline
- Vault tokenization & tamper verification
EOF

cat << 'EOF' > "$SAMPLE_DATA/main.go"
package main

import "fmt"

func main() {
	fmt.Println("Acme Service v2.4.0 listening on :8080")
}
EOF

cat << 'EOF' > "$SAMPLE_DATA/config/app.json"
{
  "service": "acme-service",
  "environment": "production",
  "workers": 8,
  "telemetry": true
}
EOF

# Initialize git with commits, branch, and stash
cd "$SAMPLE_DATA"
git init -q
git config user.name "Castor Demo"
git config user.email "demo@castor.local"
git add .
git commit -q -m "feat(core): initial microservice architecture"

git checkout -q -b feature/crypto-settlement
echo 'export const CRYPTO_ENABLED = true;' > settlement.ts
git add settlement.ts
git commit -q -m "feat(crypto): add multi-currency settlement rails"

git checkout -q main
echo "// WIP: performance tracing" >> main.go
git stash push -q -m "WIP: tracing instrumentation"

# Add an uncommitted working tree modification
echo "// Uncommitted fix for billing edge-case" >> main.go

echo "✔ Demo environment ready in $DEMO_DIR"
