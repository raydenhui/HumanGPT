#!/bin/sh
set -eu

REPO="${HUMANGPT_REPO:-raydenhui/HumanGPT}"
VERSION="${HUMANGPT_VERSION:-latest}"
BASE_URL="${HUMANGPT_BASE_URL:-}"

if [ -n "${HUMANGPT_INSTALL_DIR:-}" ]; then
  INSTALL_DIR="$HUMANGPT_INSTALL_DIR"
elif [ "$(id -u)" -eq 0 ]; then
  INSTALL_DIR="/usr/local/bin"
else
  INSTALL_DIR="${HOME}/.local/bin"
fi

fail() {
  echo "install.sh: $*" >&2
  exit 1
}

need_cmd() {
  command -v "$1" >/dev/null 2>&1
}

fetch() {
  url="$1"
  out="$2"
  if need_cmd curl; then
    curl -fsSL "$url" -o "$out"
  elif need_cmd wget; then
    wget -qO "$out" "$url"
  else
    fail "curl or wget is required"
  fi
}

fetch_stdout() {
  url="$1"
  if need_cmd curl; then
    curl -fsSL "$url"
  elif need_cmd wget; then
    wget -qO- "$url"
  else
    fail "curl or wget is required"
  fi
}

sha256_file() {
  file="$1"
  if need_cmd sha256sum; then
    sha256sum "$file" | awk '{print $1}'
  elif need_cmd shasum; then
    shasum -a 256 "$file" | awk '{print $1}'
  else
    fail "sha256sum or shasum is required to verify the download"
  fi
}

OS_RAW="$(uname -s)"
case "$OS_RAW" in
  Linux) OS="linux" ;;
  Darwin) OS="darwin" ;;
  *)
    fail "unsupported OS '$OS_RAW'; download the Windows zip or archive from https://github.com/${REPO}/releases"
    ;;
esac

ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) fail "unsupported architecture '$ARCH_RAW' (expected amd64 or arm64)" ;;
esac

if [ "$VERSION" = "latest" ]; then
  if [ -n "$BASE_URL" ]; then
    fail "HUMANGPT_VERSION must be set when HUMANGPT_BASE_URL is used"
  fi
  VERSION="$(fetch_stdout "https://api.github.com/repos/${REPO}/releases/latest" |
    sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
  [ -n "$VERSION" ] || fail "could not determine latest release tag from GitHub"
fi

VER_NUM="${VERSION#v}"
TAG="v${VER_NUM}"
ARCHIVE="humangpt_${VER_NUM}_${OS}_${ARCH}.tar.gz"

if [ -n "$BASE_URL" ]; then
  BASE_TRIM="${BASE_URL%/}"
  ARCHIVE_URL="${BASE_TRIM}/${ARCHIVE}"
  CHECKSUM_URL="${BASE_TRIM}/checksums.txt"
else
  RELEASE_URL="https://github.com/${REPO}/releases/download/${TAG}"
  ARCHIVE_URL="${RELEASE_URL}/${ARCHIVE}"
  CHECKSUM_URL="${RELEASE_URL}/checksums.txt"
fi

TMPDIR="$(mktemp -d)"
trap 'rm -rf "$TMPDIR"' EXIT INT TERM

echo "Downloading ${ARCHIVE} (${TAG})..."
fetch "$ARCHIVE_URL" "$TMPDIR/$ARCHIVE" || fail "failed to download $ARCHIVE_URL"
fetch "$CHECKSUM_URL" "$TMPDIR/checksums.txt" || fail "failed to download $CHECKSUM_URL"

EXPECTED="$(awk -v name="$ARCHIVE" '$2 == name || $2 == ("*" name) { print $1; exit }' "$TMPDIR/checksums.txt")"
[ -n "$EXPECTED" ] || fail "checksum entry for $ARCHIVE not found in checksums.txt"
ACTUAL="$(sha256_file "$TMPDIR/$ARCHIVE")"
[ "$EXPECTED" = "$ACTUAL" ] || fail "checksum mismatch for $ARCHIVE (expected $EXPECTED, got $ACTUAL)"

mkdir -p "$TMPDIR/extract"
tar -xzf "$TMPDIR/$ARCHIVE" -C "$TMPDIR/extract"
[ -f "$TMPDIR/extract/humangpt" ] || fail "archive did not contain humangpt binary"

mkdir -p "$INSTALL_DIR"
cp "$TMPDIR/extract/humangpt" "$INSTALL_DIR/humangpt.tmp"
chmod 755 "$INSTALL_DIR/humangpt.tmp"
mv "$INSTALL_DIR/humangpt.tmp" "$INSTALL_DIR/humangpt"

echo "Installed humangpt ${TAG} to ${INSTALL_DIR}/humangpt"
case ":${PATH}:" in
  *":${INSTALL_DIR}:"*) ;;
  *) echo "Add ${INSTALL_DIR} to your PATH to run 'humangpt' directly." ;;
esac
