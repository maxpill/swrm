<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Pictures and recordings

Everything in `docs/assets/` is made by a script. Never edit a file there by hand.

## Drawings

`go run ./scripts/art` writes every `*-dark.svg` and `*-light.svg`, and `social-preview.png`. The PNG needs `rsvg-convert`.

- One function draws both themes, so the two files cannot drift apart. The colours of the CLIs and the logo are those of `internal/tui`.
- GitHub shows an SVG as an image: no scripts, no external fonts, no links. Text uses the reader's monospace font. `write` stops the program when a text could leave the picture in the widest of those fonts.
- Movement is CSS on `stroke-dashoffset`. It stops under `prefers-reduced-motion`, and the still picture must be complete.
- A picture must not promise more than the table in the README. Cursor, for example, has no session list and shares only MCP servers.

Embed a pair with `<picture>`, a dark `<source>`, and an `alt` text that says what the picture shows.

## Recordings

`scripts/demo/record.sh` runs every tape in `scripts/demo/tapes`. `scripts/demo/record.sh race` runs one. It needs macOS, `vhs` and the JetBrains Mono font.

- `scripts/demo/seed` builds a home at `/private/tmp/swrm-demo` with made-up sessions, a git repository and stub CLIs.
- `HOME` and `SWRM_HOME` both point there. With `SWRM_HOME` alone, a sync would write to your real CLIs.
- The stubs answer with the versions the handoff was tested with. Raise them together with the versions in the adapters, or the picker shows a warning.
- The home uses the resolved path, because `blame` compares paths with those in the transcripts.

## The film in the README

GitHub plays a video in a README only from its own attachments, not from a file in the repository. So the film is not in `docs/assets/`: `gh pr comment <number> --attach <file>` uploads it and gives a `user-attachments` address, which stands alone on its line. A free account may upload 10 MB per video. An upload cannot be taken back.

## Size

Each file stays in every clone for good, so commit only a finished version. One GIF is at most 1 MB, the README loads at most 4 MB, and `docs/assets/` holds at most 8 MB.
