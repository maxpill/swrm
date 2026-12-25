<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Personal memory

Personal memory is the user's own notes, shared by every CLI through symlinks. It is opt-in and swrm never writes it unasked. The code lives in `internal/store` (`memory.go`, `memory_link.go`, `memory_index.go`, `memory_check.go`), the doctor checks in `internal/doctor/memory.go`, and the commands in `cmd/swrm/memory_cmds.go`.

## Opt-in

The canonical directory is `Layout.MemoryDir()`, which is `~/.config/swrm/store/memory`.

- Memory is active only when that path resolves to a directory that holds `MEMORY.md` (`Layout.MemoryActive`).
- `Layout.Init` creates the directory empty. An empty directory does not opt in.
- `swrm memory new` creates `MEMORY.md`, and that is what opts in.
- Without an active memory, `SyncMemory` links nothing and the doctor memory checks are skipped. Linking CLIs to a missing store leaves dangling links. If the store is itself a dangling link into a CLI memory directory, the links form a loop.

## CLI targets

Each CLI sets `adapter.ConfigTargets.MemoryDir`:

- Claude: `~/.claude/memory-global`
- Codex: `~/.codex/memory-global`
- OpenCode: `~/.config/opencode/memory-global`
- Antigravity: `~/.gemini/config/memory-global`

`LegacyMemoryDirs` lists extra paths that also get a link.

## Linking

`Layout.SyncMemory` links each target to the canonical directory. It runs from `swrm sync` and `swrm memory sync`. It never runs during a launch.

- A link that already points to the store is `kept`.
- A dangling link is relinked.
- A real directory, a real file, or a live symlink elsewhere belongs to the user. It is reported as `skipped-foreign` with a Note, not a Line.
- With `--reconcile`, the user's directory or file is replaced. A directory or file is backed up first.

## Size limits

`swrm memory check` and the doctor warn about size. Agents cut long files and long lines short when they read them, so the limits are:

- `MEMORY.md` over 8 KB,
- a hook line over 130 characters,
- a topic file over 16 KB,
- any line over 600 characters.

The check also warns about a relative link to a file that no longer exists.

## MEMORY.md index

The user writes `MEMORY.md` by hand. swrm only adds to it and removes from it in narrow cases.

- Sync adds topics that are not yet indexed. It adds only topics with a valid `metadata.type`. `insertIndexEntry` inserts the entry under the heading for that type.
- Sync reports dead links as a Note. It does not remove them.
- `swrm memory fix`, `swrm memory check --fix` and `swrm memory sync` remove dead links. They back up `MEMORY.md` first.
- A line is removed only when all of its links are dead. A line that has a live link next to a dead one is reported, not removed.
- Every write to the index runs under the sync lock, so two swrm runs cannot write at once.
- Section headings match a CRLF file, using the pattern `\r?$`. A new entry uses the file's own line ending.

## Other rules

- The Manage TUI tab `tabMemory` loads its preview in the loader command. It never reads files in `View`.
- `swrm config export` leaves memory out. A config bundle is meant to be shared, and memory is not. Use `--memory` to include it.
