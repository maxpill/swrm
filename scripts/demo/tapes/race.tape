# Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
# SPDX-License-Identifier: MIT

Output "docs/assets/race.gif"
Source scripts/demo/tapes/settings.tape
Set FontSize 17
Set Height 700

Hide
Type "source /private/tmp/swrm-demo/env.sh && cd /private/tmp/swrm-demo/code/slug && go test ./... >/dev/null; clear"
Enter
Sleep 8s
Show

Type `swrm race "make slugs work with accents" claude codex opencode --test "go test ./..."`
Sleep 400ms
Enter
Sleep 2500ms
Hide
Type "/private/tmp/swrm-demo/lib/seed settle /private/tmp/swrm-demo && swrm race show make-slugs-work --test >/dev/null; clear"
Enter
Sleep 5s
Show
Type "# nine minutes later"
Enter
Sleep 500ms
Type "swrm race show make-slugs-work --test"
Sleep 300ms
Enter
Sleep 5s
Type "swrm race pick make-slugs-work codex && git commit -qm 'Handle accents'"
Sleep 300ms
Enter
Sleep 2500ms
Type "swrm blame slug.go"
Sleep 300ms
Enter
Sleep 4s
