#!/usr/bin/env bash
set -euo pipefail

DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$DEMO_DIR/../.." && pwd)"
SANDBOX="$DEMO_DIR/sandbox"

echo "🧹 Initializing Demo 1 sandbox..."
rm -rf "$SANDBOX"
mkdir -p "$SANDBOX/projects/acme-service" "$SANDBOX/nas-mirror"

# Create sample git repository
cd "$SANDBOX/projects/acme-service"
git init -q
git config user.name "Dev Lead"
git config user.email "lead@acme.corp"
cat << 'APP' > main.go
package main

import "fmt"

func main() {
	fmt.Println("Acme Service v1.0 running")
}
APP
cat << 'README' > README.md
# Acme Core Microservice
Critical payment pipeline and ledger components.
README
git add .
git commit -q -m "feat: initial service scaffold"

mkdir -p "$HOME/projects"
ln -sfn "$SANDBOX/projects/acme-service" "$HOME/projects/acme-service"

cat << 'ENV_SH' > "$DEMO_DIR/init_env.sh"
#!/usr/bin/env bash
DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$DEMO_DIR/../.." && pwd)"
source "$REPO_ROOT/demo/common.sh"

export CASTOR_CONFIG="$DEMO_DIR/sandbox/config.toml"
mkdir -p "$HOME/projects"
ln -sfn "$DEMO_DIR/sandbox/projects/acme-service" "$HOME/projects/acme-service"
cd "$REPO_ROOT"
ENV_SH
chmod +x "$DEMO_DIR/init_env.sh"

echo "✔ Demo 1 environment ready."
