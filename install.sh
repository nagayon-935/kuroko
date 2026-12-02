#!/bin/sh
set -eu

REPO="nagayon-935/kuroko"
BIN="kuroko"
INSTALL_DIR="${INSTALL_DIR:-/usr/local/bin}"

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
