#!/bin/sh
# Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
# SPDX-License-Identifier: MIT
#
# Installs a published version from every channel and checks that each one starts.
# It replaces an installed swrm, so run it on a CI machine or in a container only.
# Usage: scripts/try-release.sh <version>
set -u
version=$1
python_version=$(echo "$version" | sed 's/-rc\.*/rc/')
failed=0
mkdir -p "$HOME/.local/bin"
PATH=$HOME/.local/bin:$PATH

# A registry can take a few minutes to offer a new version everywhere.
check() {
  name=$1
  shift
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    if out=$("$@" 2>&1) && echo "$out" | grep -qF "swrm $version"; then
      echo "ok    $name"
      return
    fi
    sleep 30
  done
  echo "FAIL  $name: $out"
  failed=1
}

pipx_install() { pipx install --force "swrm-cli==$python_version" && "$(pipx environment --value PIPX_BIN_DIR)/swrm" --version && pipx uninstall swrm-cli; }
brew_cask() { "$brew" install --cask maxpill/tap/swrm && "$("$brew" --prefix)/bin/swrm" --version && "$brew" uninstall --cask swrm; }
script() { SWRM_VERSION=v$version SWRM_INSTALL_DIR=$HOME/try-swrm sh install.sh && "$HOME/try-swrm/swrm" --version; }

check "uvx" uvx --refresh "swrm-cli@$python_version" --version
check "pipx install" pipx_install
check "install.sh" script
case $version in
  *-*) echo "skip  brew: a prerelease has no cask" ;;
  *)
    brew=$(command -v brew || echo /home/linuxbrew/.linuxbrew/bin/brew)
    check "brew" brew_cask
    ;;
esac
exit $failed
