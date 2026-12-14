#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TMPDIR="$(mktemp -d)"
HTTP_PID=""

cleanup() {
  if [[ -n "$HTTP_PID" ]] && kill -0 "$HTTP_PID" 2>/dev/null; then
    kill "$HTTP_PID" || true
    wait "$HTTP_PID" 2>/dev/null || true
  fi
  rm -rf "$TMPDIR"
}
trap cleanup EXIT INT TERM

sh -n "$ROOT/install.sh"

case "$(uname -s)" in
  Linux) os="linux" ;;
  Darwin) os="darwin" ;;
  *) echo "unsupported test OS" >&2; exit 1 ;;
esac

case "$(uname -m)" in
  x86_64|amd64) arch="amd64" ;;
  aarch64|arm64) arch="arm64" ;;
  *) echo "unsupported test arch" >&2; exit 1 ;;
esac

dist_dir="$TMPDIR/dist"
pkg_dir="$TMPDIR/pkg"
mkdir -p "$dist_dir" "$pkg_dir"

CGO_ENABLED=0 go build -ldflags "-X main.version=9.9.9" -o "$pkg_dir/humangpt" "$ROOT/cmd/humangpt"
archive="humangpt_9.9.9_${os}_${arch}.tar.gz"
tar -czf "$dist_dir/$archive" -C "$pkg_dir" humangpt

if command -v sha256sum >/dev/null 2>&1; then
  (cd "$dist_dir" && sha256sum "$archive" > checksums.txt)
else
  (cd "$dist_dir" && shasum -a 256 "$archive" > checksums.txt)
fi

port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')"
python3 -m http.server "$port" --bind 127.0.0.1 --directory "$dist_dir" >"$TMPDIR/http.log" 2>&1 &
HTTP_PID=$!

for _ in $(seq 1 50); do
  if curl -fsS "http://127.0.0.1:${port}/checksums.txt" >/dev/null 2>&1; then
    break
  fi
  sleep 0.05
done

# 1. Valid checksum installs and runs cleanly.
install_ok="$TMPDIR/bin-ok"
HUMANGPT_VERSION="v9.9.9" \
  HUMANGPT_BASE_URL="http://127.0.0.1:${port}" \
  HUMANGPT_INSTALL_DIR="$install_ok" \
  sh "$ROOT/install.sh"

ver="$("$install_ok/humangpt" version)"
if [[ "$ver" != "humangpt 9.9.9" ]]; then
  echo "unexpected installed version: $ver" >&2
  exit 1
fi

# 2. Tampered checksum fails and leaves target dir untouched.
printf '0000000000000000000000000000000000000000000000000000000000000000  %s\n' "$archive" >"$dist_dir/checksums.txt"
install_bad="$TMPDIR/bin-bad"
if HUMANGPT_VERSION="v9.9.9" \
  HUMANGPT_BASE_URL="http://127.0.0.1:${port}" \
  HUMANGPT_INSTALL_DIR="$install_bad" \
  sh "$ROOT/install.sh" 2>"$TMPDIR/bad.err"; then
  echo "expected install.sh to reject tampered checksum" >&2
  exit 1
fi
if [[ -e "$install_bad/humangpt" ]]; then
  echo "tampered checksum should not install binary" >&2
  exit 1
fi

echo "install.sh tests passed"
