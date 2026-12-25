<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Sync

swrm keeps one copy of your config in `~/.config/swrm/store/` and writes it into each CLI in that CLI's own format. A change made inside any CLI goes back to the store, and from there to the others.

```sh
swrm sync --dry-run     # what would change, in every file
swrm sync
```

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/sync-dark.svg">
  <img alt="An MCP server added in Codex goes into the store, and from there into Claude, OpenCode, Antigravity and Cursor." src="assets/sync-light.svg">
</picture>

The sync screen (`4`) shows the plan before anything is written:

![The sync screen lists what the store would take in and what each CLI would get](assets/sync.png)

## What is shared

| Item                  | In the store                | In the CLIs                                                                |
| --------------------- | --------------------------- | -------------------------------------------------------------------------- |
| Skills                | `skills/<name>/SKILL.md`    | symlinks                                                                   |
| Instructions          | `rules/global.md`           | a marked block in each `AGENTS.md`; Claude's `CLAUDE.md` is the source     |
| MCP servers           | `mcp/servers.toml`          | entries in each CLI's MCP config                                           |
| Slash commands        | `commands/<name>.md`        | commands; Codex and Antigravity get them as skills                         |
| Subagents             | `agents/<name>.md`          | each CLI's own agent format                                                |
| Guard rules           | `hooks/policy.toml`         | a hook, a permission map and native permission rules ([guard](guard.md))   |
| Default model, effort | `models.toml`               | one value per CLI and profile; never copied from one CLI to another        |
| Personal memory       | `memory/`, only if you opt in | a link named `memory-global`                                             |

Skills, commands, agents and MCP servers of your enabled Claude Code plugins reach the other CLIs too. Cursor gets MCP servers only.

## What swrm will not touch

- It writes only inside its own marked blocks and entries. Everything else in a file stays as you wrote it.
- An entry you wrote by hand wins over a store entry of the same name. The collision is reported.
- Before it replaces or removes something, it makes a backup in `~/.config/swrm/state/backups/`. Backups are private and are kept for 30 days.
- If the store and a CLI changed the same item in different ways, the store's version stays and you get a note.
- A file it cannot read counts as unknown, never as "everything was deleted".

## MCP servers and keys

```sh
swrm mcp add search --cmd npx --arg -y --arg example-mcp --env EXAMPLE_API_KEY
swrm mcp add docs --url https://mcp.example.com
```

The store holds the _names_ of environment variables. `NAME=value` is refused. Claude Code, Codex and OpenCode get a reference to the variable. Antigravity and Cursor cannot read one, so swrm writes the value from your shell into their config file, with mode 0600. For a remote server, the first name is its bearer token.

## When sync runs

After your first sync it runs by itself: after a command that changes the store, and before each CLI that swrm starts. A launch waits for at most three seconds and is never stopped by a failed sync.

| Command                     | Effect                                                         |
| --------------------------- | -------------------------------------------------------------- |
| `swrm sync --auto=off`      | sync only when you ask                                         |
| `swrm sync --adopt`         | take in what the CLIs have, even with one-way sync             |
| `swrm sync --reconcile`     | replace foreign entries with the store's version, after a backup |
| `--sync` / `--no-sync`      | on a command that changes the store: write it now, or do not   |

`one_way = true` under `[sync]` in `manifest.toml` turns off the way back from the CLIs to the store.

## Editing the store

```sh
swrm skill new review
swrm mcp edit search
swrm model set claude@work opus --effort high
swrm doctor                      # finds drift, collisions and missing pieces
swrm doctor --fix                # runs the sync that would repair them
```

The manage screen (`3`) lists every item. `space` turns one off, for all CLIs or for one. Your editor works as well: the store is plain text, and it goes well in a private git repository.

## Personal memory

If `~/.config/swrm/store/memory/MEMORY.md` exists, swrm links that folder into every CLI, so all agents read the same notes. `swrm memory new` starts one. `swrm memory check` finds dead links and files that are too long for an agent to read whole.
