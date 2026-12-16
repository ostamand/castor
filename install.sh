#!/usr/bin/env bash
# 🦫 Castor Installer
# One-liner install:
#   curl -fsSL https://raw.githubusercontent.com/ostamand/castor/main/install.sh | bash

set -euo pipefail

REPO="ostamand/castor"
RAW_URL="https://raw.githubusercontent.com/${REPO}/main"
API_URL="https://api.github.com/repos/${REPO}/releases/latest"
BINARY_NAME="castor"

# Colors
BOLD="$(tput bold 2>/dev/null || echo '')"
ORANGE="$(tput setaf 208 2>/dev/null || tput setaf 214 2>/dev/null || echo '')"
GREEN="$(tput setaf 34 2>/dev/null || echo '')"
RESET="$(tput sgr0 2>/dev/null || echo '')"

echo "${BOLD}${ORANGE}"
cat << 'EOF'
   ____          _             
  / ___|__ _ ___| |_ ___  _ __ 
 | |   / _` / __| __/ _ \| '__|
 | |__| (_| \__ \ || (_) | |   
  \____\__,_|___/\__\___/|_|   
EOF
echo "${RESET}"
echo "${BOLD}🦫 Installing Castor — Fast, Encrypted Cloud Archiving for Developers...${RESET}"
echo

# 1. Detect OS and Architecture
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"

case "$ARCH" in
  x86_64)  ARCH="amd64" ;;
  aarch64) ARCH="arm64" ;;
  arm64)   ARCH="arm64" ;;
  *)
    echo "Unsupported architecture: $ARCH" >&2
    exit 1
    ;;
esac

case "$OS" in
  linux|darwin) ;;
  *)
    echo "Unsupported operating system: $OS" >&2
    exit 1
    ;;
esac

echo "Detected platform: ${BOLD}${OS}/${ARCH}${RESET}"

# 2. Determine installation directory
INSTALL_DIR="${CASTOR_INSTALL_DIR:-}"
USE_SUDO=false

if [ -z "$INSTALL_DIR" ]; then
  if [ -w "/usr/local/bin" ]; then
    INSTALL_DIR="/usr/local/bin"
  elif sudo -n true 2>/dev/null; then
    INSTALL_DIR="/usr/local/bin"
    USE_SUDO=true
  else
    INSTALL_DIR="${HOME}/.local/bin"
  fi
fi

mkdir -p "$INSTALL_DIR"

if [ ! -w "$INSTALL_DIR" ] && command -v sudo >/dev/null 2>&1; then
  USE_SUDO=true
fi

case ":$PATH:" in
  *:"$INSTALL_DIR":*) ;;
  *)
    echo "Note: ${INSTALL_DIR} is not currently in your \$PATH. Consider adding it to your ~/.bashrc or ~/.zshrc."
    ;;
esac

TMP_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

TARGET_BIN="${TMP_DIR}/${BINARY_NAME}"
DOWNLOADED=false

# 3. Check if running inside local castor repository
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]:-.}")" 2>/dev/null && pwd || pwd)"
if [ -f "${SCRIPT_DIR}/go.mod" ] && grep -q "github.com/${REPO}" "${SCRIPT_DIR}/go.mod" 2>/dev/null; then
  if command -v make >/dev/null 2>&1; then
    echo "Detected local Castor repository at ${SCRIPT_DIR}."
    echo "Building binary with Makefile..."
    (cd "$SCRIPT_DIR" && make build >/dev/null && cp bin/castor "$TARGET_BIN")
    DOWNLOADED=true
  elif command -v go >/dev/null 2>&1; then
    echo "Detected local Castor repository at ${SCRIPT_DIR}."
    echo "Building binary from local source..."
    (cd "$SCRIPT_DIR" && go build -ldflags="-s -w" -o "$TARGET_BIN" ./cmd/castor)
    DOWNLOADED=true
  fi
fi

# 4. Attempt to download latest precompiled release binary if not built locally
if [ "$DOWNLOADED" = false ]; then
  echo "Fetching latest release information from GitHub..."
  RELEASE_JSON="$(curl -sSL -H "Accept: application/vnd.github.v3+json" "$API_URL" 2>/dev/null || echo '{}')"

  ASSET_NAME="castor-${OS}-${ARCH}"
  TAG_NAME=""
  DOWNLOAD_URL=""
  CHECKSUMS_URL=""

  if command -v jq >/dev/null 2>&1; then
    TAG_NAME="$(printf '%s' "$RELEASE_JSON" | jq -r '.tag_name // empty' 2>/dev/null || echo '')"
    DOWNLOAD_URL="$(printf '%s' "$RELEASE_JSON" | jq -r --arg name "$ASSET_NAME" '.assets[]? | select(.name == $name) | .browser_download_url' 2>/dev/null | head -n1 || echo '')"
    CHECKSUMS_URL="$(printf '%s' "$RELEASE_JSON" | jq -r '.assets[]? | select(.name == "checksums.txt") | .browser_download_url' 2>/dev/null | head -n1 || echo '')"
  elif command -v python3 >/dev/null 2>&1; then
    eval "$(printf '%s' "$RELEASE_JSON" | python3 -c '
import json, shlex, sys
asset = sys.argv[1]
try:
    d = json.load(sys.stdin)
except Exception:
    d = {}
tag = d.get("tag_name") or ""
dl = ""
cs = ""
for a in d.get("assets") or []:
    if a.get("name") == asset and not dl:
        dl = a.get("browser_download_url") or ""
    elif a.get("name") == "checksums.txt" and not cs:
        cs = a.get("browser_download_url") or ""
print(f"TAG_NAME={shlex.quote(tag)}")
print(f"DOWNLOAD_URL={shlex.quote(dl)}")
print(f"CHECKSUMS_URL={shlex.quote(cs)}")
' "$ASSET_NAME" 2>/dev/null || true)"
  else
    TAG_NAME="$(printf '%s' "$RELEASE_JSON" | grep -Eo '"tag_name"[[:space:]]*:[[:space:]]*"[^"]+"' | head -n1 | sed -E 's/.*"([^"]+)"$/\1/' || echo '')"
    DOWNLOAD_URL="$(printf '%s' "$RELEASE_JSON" | grep -Eo "\"browser_download_url\"[[:space:]]*:[[:space:]]*\"[^\"]+/${ASSET_NAME}\"" | head -n1 | sed -E 's/.*"([^"]+)"$/\1/' || echo '')"
    CHECKSUMS_URL="$(printf '%s' "$RELEASE_JSON" | grep -Eo '"browser_download_url"[[:space:]]*:[[:space:]]*"[^"]+/checksums\.txt"' | head -n1 | sed -E 's/.*"([^"]+)"$/\1/' || echo '')"
  fi

  if [ -n "$DOWNLOAD_URL" ]; then
    # Fail closed: require checksums.txt and a local SHA-256 tool before installing precompiled binary
    if [ -z "$CHECKSUMS_URL" ]; then
      echo "Error: Release ${TAG_NAME} is missing checksums.txt; refusing unverified binary download." >&2
      exit 1
    fi
    echo "Downloading ${TAG_NAME} (${ASSET_NAME})..."
    if ! curl -fsSL "$DOWNLOAD_URL" -o "$TARGET_BIN"; then
      echo "Error: Failed to download ${ASSET_NAME} from ${DOWNLOAD_URL}." >&2
      exit 1
    fi
    CHECKSUMS_FILE="${TMP_DIR}/checksums.txt"
    if ! curl -fsSL "$CHECKSUMS_URL" -o "$CHECKSUMS_FILE"; then
      echo "Error: Failed to download checksums.txt from ${CHECKSUMS_URL}; refusing unverified install." >&2
      exit 1
    fi
    EXPECTED_SHA="$(awk -v asset="$ASSET_NAME" '{ sub(/\r$/, ""); f=$2; sub(/^\*/, "", f); if (f == asset) { print tolower($1); exit } }' "$CHECKSUMS_FILE")"
    if [ -z "$EXPECTED_SHA" ]; then
      echo "Error: checksums.txt did not contain an entry for ${ASSET_NAME}." >&2
      exit 1
    fi
    ACTUAL_SHA=""
    if command -v sha256sum >/dev/null 2>&1; then
      ACTUAL_SHA="$(sha256sum "$TARGET_BIN" | awk '{print tolower($1)}')"
    elif command -v shasum >/dev/null 2>&1; then
      ACTUAL_SHA="$(shasum -a 256 "$TARGET_BIN" | awk '{print tolower($1)}')"
    elif command -v openssl >/dev/null 2>&1; then
      ACTUAL_SHA="$(openssl dgst -sha256 "$TARGET_BIN" | awk '{print tolower($NF)}')"
    else
      echo "Error: No SHA-256 tool (sha256sum, shasum, or openssl) found to verify ${ASSET_NAME}." >&2
      exit 1
    fi
    if [ "$ACTUAL_SHA" != "$EXPECTED_SHA" ]; then
      echo "Error: SHA-256 checksum mismatch for ${ASSET_NAME}!" >&2
      echo "  Expected: ${EXPECTED_SHA}" >&2
      echo "  Actual:   ${ACTUAL_SHA}" >&2
      exit 1
    fi
    echo "✔ Verified SHA-256 checksum (${ACTUAL_SHA:0:12}...)"
    chmod +x "$TARGET_BIN"
    DOWNLOADED=true
  fi
fi

# 5. Fallback if precompiled release asset is not yet available: build from Go remote
if [ "$DOWNLOADED" = false ]; then
  if command -v go >/dev/null 2>&1; then
    echo "No precompiled binary asset found for ${OS}/${ARCH}. Building from source with Go..."
    GOBIN="${TMP_DIR}" go install "github.com/${REPO}/cmd/castor@latest"
    if [ -f "${TMP_DIR}/castor" ]; then
      DOWNLOADED=true
    fi
  else
    echo "Error: Precompiled release asset not found, and 'go' is not installed." >&2
    echo "Please install Go (https://go.dev) or build from repository: https://github.com/${REPO}" >&2
    exit 1
  fi
fi

# 5. Install binary
echo "Installing binary to ${INSTALL_DIR}/${BINARY_NAME}..."
if [ "$USE_SUDO" = true ]; then
  sudo install -m 755 "$TARGET_BIN" "${INSTALL_DIR}/${BINARY_NAME}"
else
  install -m 755 "$TARGET_BIN" "${INSTALL_DIR}/${BINARY_NAME}"
fi

# 6. Install LLM Agent Skills into ~/.gemini/config/skills/
SKILLS_DIR="${HOME}/.gemini/config/skills"
echo "Installing Castor LLM agent skills to ${SKILLS_DIR}..."
mkdir -p "${SKILLS_DIR}"

if [ -d "${SCRIPT_DIR}/skills/castor-cli" ]; then
  # Local install: symlink skills into agent directory
  ln -sfn "${SCRIPT_DIR}/skills/castor-cli" "${SKILLS_DIR}/castor-cli"
  ln -sfn "${SCRIPT_DIR}/skills/castor-customizer" "${SKILLS_DIR}/castor-customizer"
else
  # Remote install: download skill files
  mkdir -p "${SKILLS_DIR}/castor-cli" "${SKILLS_DIR}/castor-customizer"
  curl -fsSL "${RAW_URL}/skills/castor-cli/SKILL.md" -o "${SKILLS_DIR}/castor-cli/SKILL.md" 2>/dev/null || true
  curl -fsSL "${RAW_URL}/skills/castor-customizer/SKILL.md" -o "${SKILLS_DIR}/castor-customizer/SKILL.md" 2>/dev/null || true
fi

echo
echo "${GREEN}${BOLD}✔ Castor installed successfully!${RESET}"
echo
echo "Quickstart:"
echo "  1. Run the interactive onboarding wizard:"
echo "     ${BOLD}castor init${RESET}"
echo "  2. Add a folder to back up:"
echo "     ${BOLD}castor add ~/projects${RESET}"
echo "  3. Inspect drift and remote sync status:"
echo "     ${BOLD}castor status${RESET}"
echo "  4. Turn on automated scheduled backups:"
echo "     ${BOLD}castor schedule on${RESET}"
echo
