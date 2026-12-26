#!/usr/bin/env bash
# Gets the cactus command line, which lives in github.com/cactus-platform/saguaro, as
# bin/cactus and prints its path. CACTUS_CLI=<path> uses another build instead.
set -euo pipefail

VERSION=1.0.0
if [ -n "${CACTUS_CLI:-}" ]; then
  [ -x "$CACTUS_CLI" ] || { echo "CACTUS_CLI: $CACTUS_CLI is not a program" >&2; exit 1; }
  echo "$(cd "$(dirname "$CACTUS_CLI")" && pwd)/$(basename "$CACTUS_CLI")"
  exit
fi

BIN="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/bin"
case "$("$BIN/cactus" version 2>/dev/null || true)" in "cactus $VERSION "*) echo "$BIN/cactus"; exit ;; esac

OS="$(uname -s | tr '[:upper:]' '[:lower:]')" ARCH="$(uname -m)"
case "$ARCH" in x86_64) ARCH=amd64 ;; aarch64) ARCH=arm64 ;; esac
FILE="cactus_${VERSION}_${OS}_${ARCH}.tar.gz"
URL="https://github.com/cactus-platform/saguaro/releases/download/cli/v$VERSION"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
curl -fsSL -o "$TMP/$FILE" "$URL/$FILE" && curl -fsSL -o "$TMP/checksums.txt" "$URL/checksums.txt" ||
  { echo "could not download $URL/$FILE" >&2; exit 1; }
SUM="$( (sha256sum "$TMP/$FILE" 2>/dev/null || shasum -a 256 "$TMP/$FILE") | awk '{print $1}')"
grep -qx "$SUM  $FILE" "$TMP/checksums.txt" || { echo "$FILE does not match its checksum" >&2; exit 1; }
mkdir -p "$BIN"
tar -xzf "$TMP/$FILE" -C "$TMP" cactus
mv -f "$TMP/cactus" "$BIN/cactus"
echo "$BIN/cactus"
