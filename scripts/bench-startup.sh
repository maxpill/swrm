#!/usr/bin/env bash
# Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
# SPDX-License-Identifier: MIT
#
# Startup benchmark: warm-cache paint must stay under 50ms.
set -euo pipefail
cd "$(dirname "$0")/.."
go build -o swrm ./cmd/swrm
if command -v hyperfine >/dev/null; then
  hyperfine --warmup 5 --min-runs 30 './swrm version' './swrm help'
else
  echo "hyperfine not installed; falling back to /usr/bin/time"
  /usr/bin/time -p ./swrm version
fi
