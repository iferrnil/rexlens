#!/bin/sh
set -eu

REXLENS_REPO="${REXLENS_REPO:-iferrnil/rexlens}"
REXLENS_VERSION="${REXLENS_VERSION:-latest}"
REXLENS_INSTALL_DIR="${REXLENS_INSTALL_DIR:-$HOME/.local/bin}"
REXLENS_REX_PLUGIN_DIR="${REXLENS_REX_PLUGIN_DIR:-${XDG_CONFIG_HOME:-$HOME/.config}/rex/plugins}"
REXLENS_NO_REX_PLUGIN="${REXLENS_NO_REX_PLUGIN:-0}"

say() {
  printf '%s\n' "$*"
}

err() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}

need_cmd() {
  command -v "$1" >/dev/null 2>&1 || err "required command not found: $1"
}

detect_os() {
  case "$(uname -s)" in
    Darwin) printf 'darwin' ;;
    Linux) printf 'linux' ;;
    *) err "unsupported OS: $(uname -s) (supported: macOS, Linux)" ;;
  esac
}

detect_arch() {
  case "$(uname -m)" in
    x86_64|amd64) printf 'amd64' ;;
    arm64|aarch64) printf 'arm64' ;;
    *) err "unsupported architecture: $(uname -m) (supported: amd64, arm64)" ;;
  esac
}

download_file() {
  url="$1"
  dest="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" -o "$dest"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$dest" "$url"
  else
    err "curl or wget is required to download release assets"
  fi
}

compute_sha256() {
  file="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file" | awk '{print $1}'
  else
    err "sha256sum or shasum is required to verify checksums"
  fi
}

need_cmd tar
need_cmd uname

OS="$(detect_os)"
ARCH="$(detect_arch)"
ARCHIVE="rexlens_${OS}_${ARCH}.tar.gz"

if [ "$REXLENS_VERSION" = "latest" ]; then
  BASE_URL="https://github.com/${REXLENS_REPO}/releases/latest/download"
else
  case "$REXLENS_VERSION" in
    v*) TAG="$REXLENS_VERSION" ;;
    *) TAG="v${REXLENS_VERSION}" ;;
  esac
  BASE_URL="https://github.com/${REXLENS_REPO}/releases/download/${TAG}"
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/rexlens-install.XXXXXX")"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT INT TERM

say "Downloading ${ARCHIVE} (${REXLENS_VERSION})..."
download_file "${BASE_URL}/${ARCHIVE}" "${TMP_DIR}/${ARCHIVE}"
download_file "${BASE_URL}/checksums.txt" "${TMP_DIR}/checksums.txt"

EXPECTED_HASH="$(awk -v name="$ARCHIVE" '$2 == name || $2 == ("./" name) {print $1; exit}' "${TMP_DIR}/checksums.txt")"
[ -n "$EXPECTED_HASH" ] || err "checksum entry for ${ARCHIVE} not found in checksums.txt"

ACTUAL_HASH="$(compute_sha256 "${TMP_DIR}/${ARCHIVE}")"
if [ "$ACTUAL_HASH" != "$EXPECTED_HASH" ]; then
  err "checksum mismatch for ${ARCHIVE}: expected ${EXPECTED_HASH}, got ${ACTUAL_HASH}"
fi

tar -xzf "${TMP_DIR}/${ARCHIVE}" -C "$TMP_DIR"

BIN_SRC="${TMP_DIR}/rexlens"
[ -f "$BIN_SRC" ] || err "extracted archive does not contain rexlens binary"

mkdir -p "$REXLENS_INSTALL_DIR"
BIN_STAGE="${REXLENS_INSTALL_DIR}/.rexlens.tmp.$$"
if command -v install >/dev/null 2>&1; then
  install -m 755 "$BIN_SRC" "$BIN_STAGE"
else
  cp "$BIN_SRC" "$BIN_STAGE"
  chmod 755 "$BIN_STAGE"
fi
mv -f "$BIN_STAGE" "${REXLENS_INSTALL_DIR}/rexlens"

say "Installed binary: ${REXLENS_INSTALL_DIR}/rexlens"
if version_out="$("${REXLENS_INSTALL_DIR}/rexlens" version 2>/dev/null || true)"; then
  [ -n "$version_out" ] && say "Version: ${version_out}"
fi

PLUGIN_INSTALLED=0
if [ "$REXLENS_NO_REX_PLUGIN" != "1" ]; then
  LUA_SRC=""
  if [ -f "${TMP_DIR}/rex/rexlens.lua" ]; then
    LUA_SRC="${TMP_DIR}/rex/rexlens.lua"
  elif [ -f "${TMP_DIR}/rexlens.lua" ]; then
    LUA_SRC="${TMP_DIR}/rexlens.lua"
  fi
  if [ -n "$LUA_SRC" ]; then
    mkdir -p "$REXLENS_REX_PLUGIN_DIR"
    LUA_STAGE="${REXLENS_REX_PLUGIN_DIR}/.rexlens.lua.tmp.$$"
    cp "$LUA_SRC" "$LUA_STAGE"
    mv -f "$LUA_STAGE" "${REXLENS_REX_PLUGIN_DIR}/rexlens.lua"
    PLUGIN_INSTALLED=1
    say "Installed Rex plugin: ${REXLENS_REX_PLUGIN_DIR}/rexlens.lua"
  fi
fi

case ":${PATH:-}:" in
  *":${REXLENS_INSTALL_DIR}:"*) ;;
  *)
    say ""
    say "Note: ${REXLENS_INSTALL_DIR} is not in your PATH. Add it to your shell profile:"
    say "  export PATH=\"${REXLENS_INSTALL_DIR}:\$PATH\""
    ;;
esac

if [ "$PLUGIN_INSTALLED" -eq 1 ]; then
  say ""
  say "Enable in ~/.config/rex/init.lua:"
  say "  require(\"plugins.rexlens\").setup({"
  say "    default_mode = \"float\","
  say "    keymap = \"cmd+shift+f\","
  say "  })"
  say "Then run: rex api call server.config_reload \"{}\""
fi
