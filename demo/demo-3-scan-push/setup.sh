#!/usr/bin/env bash
set -euo pipefail

DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$DEMO_DIR/../.." && pwd)"
SANDBOX="$DEMO_DIR/sandbox"
WORKSPACE="$SANDBOX/workspace"
VAULT_DIR="$SANDBOX/vault"
CONFIG_FILE="$SANDBOX/config.toml"

echo "🧹 Initializing Demo 3 sandbox..."
rm -rf "$SANDBOX"
mkdir -p "$WORKSPACE" "$VAULT_DIR"

PUB_KEY="age1n38y77a368j8un6j8p92u6dkuvclznwamucxrvw4d5xkwgm75y8qq9d7kg"
SEC_KEY="AGE-SECRET-KEY-1YLZ7NT7N8PHHLPS97EM9TE3XK73MZVJDZFW3CMFSSE0NR020XS5Q34ZHJG"

cat << CONF > "$CONFIG_FILE"
namespace = "workstation"

[performance]
max_workers = 4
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
CONF

# Helper to create git repos
init_project() {
    local name="$1"
    local dir="$WORKSPACE/$name"
    mkdir -p "$dir"
    cd "$dir"
    git init -q
    git config user.name "Dev Team"
    git config user.email "team@acme.corp"
}

# 1. Billing API
init_project "billing-api"
cat << 'APP' > main.go
package main
import "fmt"
func main() { fmt.Println("Billing Engine v2") }
APP
cat << 'MOD' > go.mod
module acme.corp/billing
go 1.23
MOD
git add .
git commit -q -m "feat(billing): initial billing transaction ledger"

# 2. Auth Service
init_project "auth-service"
cat << 'PY' > server.py
import os
print("OAuth2 & OIDC Identity Provider active")
PY
cat << 'REQ' > requirements.txt
fastapi>=0.110.0
pydantic>=2.0.0
REQ
git add .
git commit -q -m "feat(auth): token issuance and JWKS rotation"

# 3. Dashboard UI (with node_modules junk that Castor will auto-skip!)
init_project "dashboard-ui"
mkdir -p src "node_modules/@types/react"
cat << 'PKG' > package.json
{ "name": "dashboard-ui", "version": "1.0.0", "private": true }
PKG
cat << 'TSX' > src/App.tsx
export default function App() { return <h1>Castor Dashboard</h1>; }
TSX
cat << 'JUNK' > "node_modules/@types/react/index.d.ts"
// Heavy disposable build junk
JUNK
git add .
git commit -q -m "feat(ui): client console interface"

# 4. Infrastructure Terraform
init_project "infra-terraform"
cat << 'TF' > main.tf
resource "cloud_vault" "primary" {
  name = "production-sovereign-vault"
}
TF
git add .
git commit -q -m "infra: cloud vault provisioning"

cat << 'ENV_SH' > "$DEMO_DIR/init_env.sh"
#!/usr/bin/env bash
DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$DEMO_DIR/../.." && pwd)"
source "$REPO_ROOT/demo/common.sh"

export CASTOR_CONFIG="$DEMO_DIR/sandbox/config.toml"
export CASTOR_AGE_KEY="AGE-SECRET-KEY-1YLZ7NT7N8PHHLPS97EM9TE3XK73MZVJDZFW3CMFSSE0NR020XS5Q34ZHJG"
cd "$REPO_ROOT"
ENV_SH
chmod +x "$DEMO_DIR/init_env.sh"

echo "✔ Demo 3 environment ready with 4 projects."
