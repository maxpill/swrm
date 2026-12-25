# Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
# SPDX-License-Identifier: MIT

Output "docs/assets/guard.gif"
Source scripts/demo/tapes/settings.tape
Set Height 560

Hide
Type "source /private/tmp/swrm-demo/env.sh && clear && swrm"
Enter
Sleep 2s
Type "3"
Sleep 600ms
Right@150ms 3
Sleep 600ms
Show

Sleep 1500ms
Down
Sleep 900ms
Type "n"
Sleep 700ms
Type "no-prod"
Down
Sleep 300ms
Right
Sleep 400ms
Down
Type "kubectl * --context prod*"
Sleep 300ms
Down
Down
Type "this is production"
Sleep 300ms
Down
Down
Type "kubectl get pods --context staging"
Sleep 1500ms
Ctrl+U
Sleep 300ms
Type "ssh ops 'cd /srv && kubectl delete pod web --context prod-eu'"
Sleep 2500ms
Ctrl+S
Sleep 3s
