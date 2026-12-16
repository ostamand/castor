#!/usr/bin/env bash
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

# Ensure bin is in PATH
export PATH="$REPO_ROOT/bin:$REPO_ROOT:$PATH"

# Starship-styled bash prompt matching user terminal
export PS1='\[\033[0;37m\]~\[\033[0m\] \[\033[1;36m\]❯\[\033[0m\] '

# Ensure terminal behaves well
export TERM=xterm-256color
