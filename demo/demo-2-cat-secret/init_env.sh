#!/usr/bin/env bash
DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$DEMO_DIR/../.." && pwd)"
source "$REPO_ROOT/demo/common.sh"

export CASTOR_CONFIG="$DEMO_DIR/sandbox/config.toml"
export CASTOR_AGE_KEY="AGE-SECRET-KEY-1YLZ7NT7N8PHHLPS97EM9TE3XK73MZVJDZFW3CMFSSE0NR020XS5Q34ZHJG"
cd "$DEMO_DIR/sandbox/clean-terminal"
