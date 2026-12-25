# Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
# SPDX-License-Identifier: MIT

# Single frames for the guides; the recording itself is thrown away.
Output "/private/tmp/swrm-demo/stills.gif"
Source scripts/demo/tapes/settings.tape
Set Framerate 5

Hide
Type "source /private/tmp/swrm-demo/env.sh && clear && swrm"
Enter
Sleep 3s
Show
Down
Sleep 1s
Screenshot "docs/assets/sessions.png"
Type "2"
Sleep 2500ms
Screenshot "docs/assets/stats.png"
Type "3"
Sleep 2500ms
Down
Down
Sleep 1s
Screenshot "docs/assets/profiles.png"
Type "4"
Sleep 3500ms
Screenshot "docs/assets/sync.png"
Type "5"
Sleep 1500ms
Screenshot "docs/assets/loop.png"
