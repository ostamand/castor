#!/usr/bin/env bash
set -euo pipefail

DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$DEMO_DIR/../.." && pwd)"
SANDBOX="$DEMO_DIR/sandbox"
PROJECT_DIR="$SANDBOX/projects/api-backend"
VAULT_DIR="$SANDBOX/vault"
CONFIG_FILE="$SANDBOX/config.toml"

echo "🧹 Initializing Demo 2 sandbox..."
rm -rf "$SANDBOX"
mkdir -p "$PROJECT_DIR" "$VAULT_DIR" "$SANDBOX/clean-terminal"

PUB_KEY="age1n38y77a368j8un6j8p92u6dkuvclznwamucxrvw4d5xkwgm75y8qq9d7kg"
SEC_KEY="AGE-SECRET-KEY-1YLZ7NT7N8PHHLPS97EM9TE3XK73MZVJDZFW3CMFSSE0NR020XS5Q34ZHJG"

cat << CONF > "$CONFIG_FILE"
namespace = "production"

[performance]
max_workers = 2
compression_level = 19

[security]
encrypt = true
obfuscate = true
encryption_method = "age"
age_public_keys = [
    "$PUB_KEY"
]

[[destinations]]
name = "cloud-vault"
provider = "local"
path = "$VAULT_DIR"

[[targets]]
name = "api-backend"
path = "$PROJECT_DIR"
type = "git"
compression = "zstd"
create_git_bundle = true
CONF

cd "$PROJECT_DIR"
git init -q
git config user.name "Platform Eng"
git config user.email "platform@cloud.internal"

cat << 'APP' > main.go
package main

import "fmt"

func main() {
	fmt.Println("Payment Gateway API v3.2.0")
}
APP

cat << 'ENV' > .env
# Production Environment Secrets
DATABASE_URL="postgres://prod_admin:k9#mP$2vL@db-primary.internal:5432/fintech"
STRIPE_SECRET_KEY="demo_placeholder_castor_cold_storage_key"
JWT_SIGNING_SECRET="3b9a5f7c81d2e4a60b8c7d9e1f3a5b7c9d0e2f4a6b8c"
SENTRY_DSN="https://0a1b2c3d@sentry.internal/42"
REDIS_TOKEN="a8f9c0e2b1d3"
ENV

git add .
git commit -q -m "feat(api): production deployment config with .env"

cat << 'ENV_SH' > "$DEMO_DIR/init_env.sh"
#!/usr/bin/env bash
DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$DEMO_DIR/../.." && pwd)"
source "$REPO_ROOT/demo/common.sh"

export CASTOR_CONFIG="$DEMO_DIR/sandbox/config.toml"
export CASTOR_AGE_KEY="AGE-SECRET-KEY-1YLZ7NT7N8PHHLPS97EM9TE3XK73MZVJDZFW3CMFSSE0NR020XS5Q34ZHJG"
cd "$DEMO_DIR/sandbox/clean-terminal"
ENV_SH
chmod +x "$DEMO_DIR/init_env.sh"

# Seed the encrypted vault by running push
export PATH="$REPO_ROOT/bin:$REPO_ROOT:$PATH"
export CASTOR_CONFIG="$CONFIG_FILE"
export CASTOR_AGE_KEY="$SEC_KEY"
cd "$REPO_ROOT"
"$REPO_ROOT/bin/castor" push >/dev/null 2>&1

echo "✔ Demo 2 environment seeded and ready."
