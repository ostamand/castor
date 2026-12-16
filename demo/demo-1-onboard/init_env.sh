#!/usr/bin/env bash
DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$DEMO_DIR/../.." && pwd)"
source "$REPO_ROOT/demo/common.sh"

export CASTOR_CONFIG="$DEMO_DIR/sandbox/config.toml"
mkdir -p "$HOME/projects"
ln -sfn "$DEMO_DIR/sandbox/projects/acme-service" "$HOME/projects/acme-service"
cd "$REPO_ROOT"
