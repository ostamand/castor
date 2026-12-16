#!/usr/bin/env bash
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

# Run setup
"$SCRIPT_DIR/setup_demo.sh" >/dev/null 2>&1

# Export environment variables for the demo
export PATH="$REPO_ROOT/bin:$REPO_ROOT:$PATH"
export CASTOR_CONFIG="$SCRIPT_DIR/config.toml"
export CASTOR_AGE_KEY="AGE-SECRET-KEY-1YLZ7NT7N8PHHLPS97EM9TE3XK73MZVJDZFW3CMFSSE0NR020XS5Q34ZHJG"
export PS1='\[\033[0;37m\]~\[\033[0m\] \[\033[1;36m\]❯\[\033[0m\] '
rm -rf "$REPO_ROOT/restored-app"
