#!/bin/sh
# Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
# SPDX-License-Identifier: MIT
#
# Records docs/assets with vhs, on made-up sessions in a temporary home.
# Usage: scripts/demo/record.sh [tape...], by default every tape in scripts/demo/tapes
set -eu
cd "$(dirname "$0")/../.."
demo=$(cd /tmp && pwd -P)/swrm-demo
[ ! -e "$demo" ] || { echo "$demo exists: remove it first" >&2; exit 1; }
[ $# -gt 0 ] || set -- $(cd scripts/demo/tapes && ls ./*.tape | sed 's|./\(.*\)\.tape|\1|' | grep -v '^settings$')

held=
finish() { [ -z "$held" ] || kill $held 2>/dev/null || true; rm -rf "$demo"; }
trap finish EXIT

for tape; do
  mkdir -p "$demo/bin" "$demo/lib" "$demo/tmp"
  go build -o "$demo/bin/swrm" ./cmd/swrm
  go build -o "$demo/lib/seed" ./scripts/demo/seed
  ln -s "$(command -v go)" "$demo/bin/go"
  "$demo/lib/seed" "$demo"
  # Both HOME and SWRM_HOME must move: a sync writes to the CLIs' configs under HOME.
  cat >"$demo/env.sh" <<ENV
unset CLAUDE_CONFIG_DIR CODEX_HOME XDG_DATA_HOME XDG_STATE_HOME XDG_CONFIG_HOME
export HOME=$demo SWRM_HOME=$demo/.config/swrm SWRM_OFFLINE=1 PATH=$demo/bin:/usr/bin:/bin PS1='\$ ' TERM_PROGRAM=ghostty
export DEMO_API_KEY=demo GIT_CONFIG_GLOBAL=/dev/null GIT_AUTHOR_NAME=Sam GIT_AUTHOR_EMAIL=sam@example.com GIT_COMMITTER_NAME=Sam GIT_COMMITTER_EMAIL=sam@example.com
export GOCACHE=$demo/lib/gocache GOTOOLCHAIN=local GOTELEMETRY=off TMPDIR=$demo/tmp
cd $demo/code/importer
ENV
  # The starter guard policy and three profiles, made the way a user makes them.
  (
    . "$demo/env.sh"
    printf 'n\nn\ny\nn\nn\n' | swrm wizard
    test -f "$SWRM_HOME/store/hooks/policy.toml"
    swrm profile add claude@work --desc "team plan"
    swrm profile add claude@glm --desc "GLM through its own API" --env 'ANTHROPIC_BASE_URL=https://api.example.com/anthropic,ANTHROPIC_AUTH_TOKEN=$DEMO_API_KEY'
    swrm profile bind claude@work "$demo/code/api"
  ) >/dev/null
  held=
  for _ in 1 2 3; do sleep 900 & held="$held $!"; done
  "$demo/lib/seed" live "$demo" $held
  "$demo/lib/seed" loop "$demo" & held="$held $!"
  vhs "scripts/demo/tapes/$tape.tape"
  kill $held && held=
  chmod -R u+w "$demo" && rm -rf "$demo"
done
