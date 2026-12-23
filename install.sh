#!/bin/sh
set -eu

REPO="nagayon-935/kuroko"
BIN="kuroko"
INSTALL_DIR="${INSTALL_DIR:-/usr/local/bin}"

# completion_hint SHELL REASON tells the user how to enable completion by hand.
completion_hint() {
  echo "Tab completion was not set up automatically: $2."
  case "$1" in
    bash|zsh)
      echo "To enable it, add this line to your $1 startup file:"
      echo "  eval \"\$(${BIN} completion $1)\""
      ;;
    *) echo "To enable it, see: ${BIN} help completion" ;;
  esac
}

# enable_completion adds the completion setup to the startup file of the
# user's login shell, once. It never makes the installation fail.
enable_completion() {
  [ -z "${KUROKO_NO_COMPLETION:-}" ] || return 0
  shell="${SHELL:-}"
  shell="${shell##*/}"
  if [ "$(id -u)" -eq 0 ]; then
    # Under sudo, HOME and SHELL may be root's or the user's.
    completion_hint "$shell" "running as root"
    return 0
  fi
  case "$shell" in
    zsh) rc="${ZDOTDIR:-$HOME}/.zshrc" ;;
    bash)
      if [ "$(uname -s)" = Darwin ]; then
        # Terminals start login shells here. Creating .bash_profile would
        # stop bash from reading an existing .profile, so only append.
        rc="$HOME/.bash_profile"
        if [ ! -e "$rc" ]; then
          completion_hint "$shell" "$rc does not exist"
          return 0
        fi
      else
        rc="$HOME/.bashrc"
      fi
      ;;
    *)
      completion_hint "$shell" "unsupported shell '${shell}'"
      return 0
      ;;
  esac
  if grep -q "^[^#]*${BIN} completion" "$rc" 2>/dev/null; then
    echo "Tab completion is already set up in $rc"
    return 0
  fi
  if [ -L "$rc" ]; then
    completion_hint "$shell" "$rc is a symbolic link"
    return 0
  fi
  init=""
  if [ "$shell" = zsh ]; then
    init='  (( $+functions[compdef] )) || { autoload -Uz compinit && compinit -i; }
'
  fi
  block="
# ${BIN} tab completion
if command -v ${BIN} >/dev/null 2>&1; then
${init}  eval \"\$(${BIN} completion ${shell})\"
fi"
  # A single printf, not a { ...; } group: bash 3.2 (sh on macOS) reports
  # success for a negated group whose redirection fails.
  if ! printf '%s\n' "$block" 2>/dev/null >>"$rc"; then
    completion_hint "$shell" "cannot write to $rc"
    return 0
  fi
  echo "Enabled tab completion for ${shell} in $rc (open a new terminal to use it)"
}

install_binary() {
  mkdir -p "$INSTALL_DIR"
  install -m 755 "$1" "${INSTALL_DIR}/${BIN}"
  echo "Installed ${BIN}${2:+ $2} to ${INSTALL_DIR}/${BIN}"
  case ":${PATH}:" in
    *":${INSTALL_DIR}:"*) ;;
    *)
      echo "Make sure ${INSTALL_DIR} is in your PATH"
      ;;
  esac
  enable_completion
}

if [ -n "${LOCAL_BIN:-}" ]; then
  if [ ! -f "$LOCAL_BIN" ]; then
    echo "Binary not found: $LOCAL_BIN" >&2
    exit 1
  fi
  install_binary "$LOCAL_BIN" ""
  exit 0
fi

OS=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$OS" in
  linux|darwin) ;;
  *)
    echo "Unsupported OS: $OS" >&2
    exit 1
    ;;
esac

ARCH=$(uname -m)
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *)
    echo "Unsupported architecture: $ARCH" >&2
    exit 1
    ;;
esac

if [ -n "${VERSION:-}" ]; then
  TAG="$VERSION"
else
  TAG=$(curl -fsSL -o /dev/null -w '%{url_effective}' "https://github.com/${REPO}/releases/latest" | sed 's#.*/##')
fi

if [ -z "$TAG" ] || [ "$TAG" = "releases" ] || [ "$TAG" = "latest" ]; then
  echo "Failed to resolve latest release tag." >&2
  exit 1
fi

VER="${TAG#v}"
FILE="${BIN}_${VER}_${OS}_${ARCH}.tar.gz"
BASE="https://github.com/${REPO}/releases/download/${TAG}"

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT INT TERM

echo "Downloading ${BIN} ${TAG} (${OS}/${ARCH})..."
curl -fsSL -o "${TMP}/${FILE}" "${BASE}/${FILE}"
curl -fsSL -o "${TMP}/checksums.txt" "${BASE}/checksums.txt"

(
  cd "$TMP"
  if command -v sha256sum >/dev/null 2>&1; then
    awk -v f="$FILE" '$2 == f' checksums.txt | sha256sum -c -
  elif command -v shasum >/dev/null 2>&1; then
    awk -v f="$FILE" '$2 == f' checksums.txt | shasum -a 256 -c -
  else
    echo "sha256sum or shasum is required to verify checksum." >&2
    exit 1
  fi
)

tar -xzf "${TMP}/${FILE}" -C "$TMP" "$BIN"
install_binary "${TMP}/${BIN}" "$TAG"
