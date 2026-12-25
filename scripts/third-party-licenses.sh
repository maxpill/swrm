#!/bin/sh
# Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
# SPDX-License-Identifier: MIT
#
# Writes the licences of everything linked into the release binaries to licenses/THIRD_PARTY_LICENSES.txt.
set -eu
cd "$(dirname "$0")/.."
mkdir -p licenses
out=licenses/THIRD_PARTY_LICENSES.txt
go_licence="$(go env GOROOT)/LICENSE"
[ -f "$go_licence" ] || go_licence="$(go env GOROOT)/../LICENSE" # Homebrew's layout
section() {
  printf '\n%s\n%s\n\n' "$1" "--------------------------------------------------------------------------------"
  cat "$2"
}
{
  echo "swrm includes the following third-party software."
  section "Go standard library and runtime" "$go_licence"
  section "internal/chromalexers, from github.com/alecthomas/chroma/v2" internal/chromalexers/COPYING
  for os in darwin linux; do
    GOOS=$os go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/swrm
  done | sort -u | while read -r path version dir; do
    found=
    for file in "$dir"/LICENSE* "$dir"/COPYING* "$dir"/NOTICE*; do
      [ -f "$file" ] || continue
      found=1
      section "$path $version ($(basename "$file"))" "$file"
    done
    [ -n "$found" ] || { echo "no licence file in $path" >&2; exit 1; }
  done
} >"$out"
echo "wrote $out"
