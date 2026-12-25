# Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
# SPDX-License-Identifier: MIT

Output "docs/assets/search.gif"
Source scripts/demo/tapes/settings.tape
Set Height 620

Hide
Type "source /private/tmp/swrm-demo/env.sh && swrm search warm >/dev/null; clear; swrm"
Enter
Sleep 4s
Show

Sleep 1s
Type "/"
Sleep 500ms
Type "jitter"
Sleep 2500ms
Type " cli:codex"
Sleep 2500ms
Enter
Sleep 1500ms
Enter
Sleep 4s
