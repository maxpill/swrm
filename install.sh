#!/bin/sh
# Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
# SPDX-License-Identifier: MIT
#
# swrm installer — downloads the latest release, verifies its checksum, and
# installs to ~/.local/bin (override with SWRM_INSTALL_DIR).
#
#   curl -fsSL https://raw.githubusercontent.com/maxpill/swrm/main/install.sh | sh
set -eu

REPO="maxpill/swrm"
INSTALL_DIR="${SWRM_INSTALL_DIR:-$HOME/.local/bin}"

die() { printf 'swrm install: %s\n' "$1" >&2; exit 1; }

need() { command -v "$1" >/dev/null 2>&1 || die "$1 is required"; }
need curl
need tar

case "$(uname -s)" in
  Darwin) OS=darwin ;;
  Linux)  OS=linux ;;
  *) die "unsupported OS $(uname -s) — swrm supports macOS and Linux" ;;
esac
case "$(uname -m)" in
  arm64|aarch64) ARCH=arm64 ;;
  x86_64|amd64)  ARCH=amd64 ;;
  *) die "unsupported architecture $(uname -m)" ;;
esac

VERSION="${SWRM_VERSION:-}"
if [ -z "$VERSION" ]; then
  VERSION=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" \
    | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -1)
  [ -n "$VERSION" ] || die "could not determine the latest release — set SWRM_VERSION"
fi
NUM="${VERSION#v}"
VERSION="v$NUM" # release tags are v-prefixed; accept SWRM_VERSION=0.2.4 too

ASSET="swrm_${NUM}_${OS}_${ARCH}.tar.gz"
BASE="https://github.com/$REPO/releases/download/$VERSION"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

printf 'downloading %s %s…\n' "$ASSET" "$VERSION"
curl -fsSL "$BASE/$ASSET" -o "$TMP/$ASSET" || die "download failed: $BASE/$ASSET"
curl -fsSL "$BASE/SHA256SUMS" -o "$TMP/SHA256SUMS" || die "no SHA256SUMS in release $VERSION"

# Verify before unpacking — never execute an unverified binary.
if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL=$(sha256sum "$TMP/$ASSET" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
  ACTUAL=$(shasum -a 256 "$TMP/$ASSET" | awk '{print $1}')
else
  die "need sha256sum or shasum to verify the download"
fi
EXPECTED=$(awk -v f="$ASSET" '$2 == f || $2 == "*"f {print $1}' "$TMP/SHA256SUMS" | head -1)
[ -n "$EXPECTED" ] || die "$ASSET is not listed in SHA256SUMS"
[ "$ACTUAL" = "$EXPECTED" ] || die "checksum mismatch for $ASSET — refusing to install"

tar -xzf "$TMP/$ASSET" -C "$TMP" swrm || die "could not unpack $ASSET"
[ -f "$TMP/swrm" ] || die "archive did not contain the swrm binary"

mkdir -p "$INSTALL_DIR"
STAGED="$INSTALL_DIR/.swrm.$$"
trap 'rm -rf "$TMP" "$STAGED"' EXIT
cp "$TMP/swrm" "$STAGED" || die "could not write to $INSTALL_DIR"
chmod 755 "$STAGED"
mv -f "$STAGED" "$INSTALL_DIR/swrm"
printf 'installed %s to %s/swrm\n' "$VERSION" "$INSTALL_DIR"

case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *) printf '\n%s is not on your PATH. Add:\n  export PATH="%s:$PATH"\n' "$INSTALL_DIR" "$INSTALL_DIR" ;;
esac
printf '\nnext: swrm wizard\n'
