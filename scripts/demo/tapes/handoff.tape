# Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
# SPDX-License-Identifier: MIT

Output "docs/assets/handoff.gif"
Source scripts/demo/tapes/settings.tape
Set Height 660

Hide
Type "source /private/tmp/swrm-demo/env.sh && swrm"
Enter
Sleep 2s
Down
Sleep 700ms
Show

Sleep 1800ms
Type "c"
Sleep 3500ms
Type "p"
Sleep 2500ms
PageDown
Sleep 2500ms
PageDown
Sleep 2500ms
Escape
Sleep 1500ms
