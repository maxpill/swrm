#!/bin/sh
# Records docs/demo.gif with vhs, on made-up sessions in a temporary home.
set -eu
cd "$(dirname "$0")/../.."
demo=/tmp/swrm-demo
[ ! -e "$demo" ] || { echo "$demo exists: remove it first" >&2; exit 1; }
go run scripts/demo/seed.go "$demo"
go build -o "$demo/bin/swrm" ./cmd/swrm
cat >"$demo/env.sh" <<ENV
unset CLAUDE_CONFIG_DIR CODEX_HOME XDG_DATA_HOME XDG_CONFIG_HOME
export HOME=$demo SWRM_HOME=$demo/.config/swrm SWRM_OFFLINE=1 PATH=$demo/bin:/usr/bin:/bin PS1='\$ '
cd $demo/code/importer
ENV
vhs scripts/demo/demo.tape
rm -rf "$demo"
