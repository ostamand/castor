#!/usr/bin/env bash
set -euo pipefail

DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$DEMO_DIR/../.." && pwd)"
SANDBOX="$DEMO_DIR/sandbox"
PROJECTS_DIR="$SANDBOX/projects"
VAULT_DIR="$SANDBOX/vault"
CONFIG_FILE="$SANDBOX/config.toml"

echo "🧹 Initializing Demo 4 sandbox..."
rm -rf "$SANDBOX"
mkdir -p "$PROJECTS_DIR/web-api" "$PROJECTS_DIR/analytics" "$PROJECTS_DIR/dotfiles" "$VAULT_DIR"

PUB_KEY="age1n38y77a368j8un6j8p92u6dkuvclznwamucxrvw4d5xkwgm75y8qq9d7kg"
SEC_KEY="AGE-SECRET-KEY-1YLZ7NT7N8PHHLPS97EM9TE3XK73MZVJDZFW3CMFSSE0NR020XS5Q34ZHJG"

cat << CONF > "$CONFIG_FILE"
namespace = "workstation"

[performance]
max_workers = 3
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
name = "web-api"
path = "$PROJECTS_DIR/web-api"
type = "git"
compression = "zstd"
create_git_bundle = true

[[targets]]
name = "analytics"
path = "$PROJECTS_DIR/analytics"
type = "git"
compression = "zstd"
create_git_bundle = true

[[targets]]
name = "dotfiles"
path = "$PROJECTS_DIR/dotfiles"
type = "generic"
compression = "zstd"
CONF

# Initialize mock repositories
cd "$PROJECTS_DIR/web-api"
git init -q
git config user.name "Platform Team"
git config user.email "platform@acme.corp"
printf 'package main\n\nfunc main() {}\n' > main.go
git add . && git commit -q -m "feat: core service"

cd "$PROJECTS_DIR/analytics"
git init -q
git config user.name "Data Team"
git config user.email "data@acme.corp"
echo 'import polars as pl' > pipeline.py
git add . && git commit -q -m "feat: data pipeline"

cd "$PROJECTS_DIR/dotfiles"
echo 'alias k=kubectl' > .bashrc
echo 'set -o vi' >> .bashrc

# Seed the initial vault state via push
export PATH="$REPO_ROOT/bin:$REPO_ROOT:$PATH"
export CASTOR_CONFIG="$CONFIG_FILE"
export CASTOR_AGE_KEY="$SEC_KEY"
cd "$REPO_ROOT"
"$REPO_ROOT/bin/castor" push >/dev/null 2>&1

# Populate realistic history of previous daily scheduled backup runs
cat << 'HIST' > "$SANDBOX/history.json"
{
  "runs": [
    {
      "started_at": "2026-09-07T03:00:00Z",
      "finished_at": "2026-09-07T03:01:42Z",
      "trigger": "scheduled",
      "targets_total": 3,
      "targets_synced": 3,
      "targets_skipped": 0,
      "targets_failed": 0,
      "bytes_streamed": 15420000,
      "status": "success"
    },
    {
      "started_at": "2026-09-08T03:00:00Z",
      "finished_at": "2026-09-08T03:00:54Z",
      "trigger": "scheduled",
      "targets_total": 3,
      "targets_synced": 1,
      "targets_skipped": 2,
      "targets_failed": 0,
      "bytes_streamed": 4200000,
      "status": "success"
    },
    {
      "started_at": "2026-09-09T03:00:00Z",
      "finished_at": "2026-09-09T03:00:38Z",
      "trigger": "scheduled",
      "targets_total": 3,
      "targets_synced": 1,
      "targets_skipped": 2,
      "targets_failed": 0,
      "bytes_streamed": 1200000,
      "status": "success"
    },
    {
      "started_at": "2026-09-10T03:00:00Z",
      "finished_at": "2026-09-10T03:00:15Z",
      "trigger": "scheduled",
      "targets_total": 3,
      "targets_synced": 0,
      "targets_skipped": 3,
      "targets_failed": 0,
      "bytes_streamed": 0,
      "status": "success"
    },
    {
      "started_at": "2026-09-11T03:00:00Z",
      "finished_at": "2026-09-11T03:01:05Z",
      "trigger": "scheduled",
      "targets_total": 3,
      "targets_synced": 2,
      "targets_skipped": 1,
      "targets_failed": 0,
      "bytes_streamed": 8900000,
      "status": "success"
    }
  ]
}
HIST

# Create environment loader for VHS
cat << 'ENV_SH' > "$DEMO_DIR/init_env.sh"
#!/usr/bin/env bash
DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$DEMO_DIR/../.." && pwd)"
source "$REPO_ROOT/demo/common.sh"

export CASTOR_CONFIG="$DEMO_DIR/sandbox/config.toml"
export CASTOR_AGE_KEY="AGE-SECRET-KEY-1YLZ7NT7N8PHHLPS97EM9TE3XK73MZVJDZFW3CMFSSE0NR020XS5Q34ZHJG"

# Ensure timer starts inactive for the demo to show enablement
systemctl --user disable --now castor.timer >/dev/null 2>&1 || true

cd "$REPO_ROOT"
ENV_SH
chmod +x "$DEMO_DIR/init_env.sh"
chmod +x "$DEMO_DIR/setup.sh"

echo "✔ Demo 4 environment ready."
