# Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
# SPDX-License-Identifier: MIT

Output "docs/assets/demo.gif"
Source scripts/demo/tapes/settings.tape

Hide
Type "source /private/tmp/swrm-demo/env.sh && clear && swrm"
Enter
Sleep 4s
Down
Sleep 800ms
Show

Sleep 2200ms
Down
Sleep 1500ms
Up
Sleep 700ms

Type "v"
Sleep 2200ms
Type "["
Sleep 1300ms
Type "["
Sleep 1300ms
Type "["
Sleep 1300ms
Escape
Sleep 700ms

Type "2"
Sleep 3s
Type "3"
Sleep 2800ms
Type "1"
Sleep 1200ms
