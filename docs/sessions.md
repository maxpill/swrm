<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Sessions

`swrm` opens one list of the conversations from every installed CLI. swrm reads them from the files each CLI keeps, so there is nothing to import.

`swrm sessions` prints the same list, and `--json` makes it machine-readable. `swrm -` resumes the most recent session of the current folder, and `swrm - --any` the most recent one anywhere.

![The session list: three sessions open now, then the rest by day, with the selected conversation on the right](assets/sessions.png)

## The screens

| Key | Screen   | What it is for                                                                |
| --- | -------- | ----------------------------------------------------------------------------- |
| `1` | sessions | browse, search, read and resume                                               |
| `2` | stats    | cost and tokens                                                               |
| `3` | manage   | CLIs and profiles, skills, MCP servers, guard rules, memory, commands, agents |
| `4` | sync     | review what each CLI has that the store lacks, then sync                      |
| `5` | loop     | repeat a prompt in several agents, unattended ([loop](loop.md))               |

`tab` and `shift+tab` move between screens, `←/→` between the tabs inside one, and `↑/↓` in a list. `enter` acts, `esc` goes back, and `?` shows every key.

## The list

Sessions that are open right now come first, and those waiting for you are on top. The rest is grouped by day. A blank cell means the CLI did not record that value.

| Key       | Action                                                              |
| --------- | ------------------------------------------------------------------- |
| `enter`   | resume; for a session that is already open, go to its tab           |
| `v`       | read the whole conversation                                         |
| `/`       | search names and everything that was said                           |
| `.`       | show only the selected session's project                            |
| `f`       | fork in a new tab                                                   |
| `p` / `t` | pin / tag                                                           |
| `o`       | order by time or by cost                                            |
| `@`       | choose the profile for a new chat                                   |
| `c`       | continue in another CLI or profile ([handoff](handoff.md))          |
| `e`       | export to markdown                                                  |
| `x` / `u` | move to swrm's trash / undo                                         |

`enter` replaces swrm with the real CLI. No wrapper process stays behind.

The pane on the right shows the end of the selected conversation. Scroll it with the wheel or `shift+↑/↓`.

## The reader

`v` opens the whole conversation: every message, tool call, diff, failure and question. Only long output is folded.

```
❯ fix the parser, it drops unicode                        14:02 · 7m · +7 −2

● Reading the lexer first.

  run     Show the lexer
  read    internal/parser/parser.go

● It walks bytes. Switching it to runes.

  edit    lexer.go                                                     +7 −2
          - for i := 0; i < len(s); i++ {
          + for i, r := range s {
          … 7 more lines · space
  run     Run the parser tests                                             ✗
          $ go test ./internal/parser
          --- FAIL: TestLex
```

| Key               | Action                                                           |
| ----------------- | ---------------------------------------------------------------- |
| `{` / `}`         | previous / next prompt of yours                                  |
| `[` / `]`         | previous / next message                                          |
| `/`, then `n`/`N` | find in the conversation, folded text included                   |
| `space`           | show more of what the cursor is on                               |
| `t`               | detail: normal, full, or brief (your prompts and final answers)  |
| `J` / `K`         | next / previous session                                          |
| `f`               | fork at the message under the cursor                             |
| `y`               | copy the message                                                 |
| `enter`           | resume                                                           |

A session that is still being written updates by itself while you are at its end.

## Forking

A fork is a new session that holds everything up to one turn. The original does not change.

```sh
swrm fork codex/<id> --list          # the turns you can fork at
swrm fork codex/<id> --at <anchor>
```

This works for Codex and OpenCode. In the list, `f` forks the whole conversation instead, and it works for Claude Code too, through Claude's own `--fork-session`. An Antigravity fork starts a new conversation that gets the old one as its first prompt.

## Live sessions

`swrm live` prints the sessions that are open now and what each one does: working, needs you, or done. Claude Code and Codex report this. Codex does not record that it waits for an approval, so that shows as working.

On macOS an open swrm, or `swrm watch`, posts a notification when a session needs you or is done. `swrm live --notify=off` stops that. Going to a session's tab works in Ghostty and Terminal.app.

## Export and trash

```sh
swrm export claude/<id> -o chat.md   # -o - prints it, -f overwrites
swrm trash list
swrm trash restore claude/<id>
swrm trash purge                     # entries older than 30 days; purge 0 empties it
```

An export is written with mode 0600, because a conversation can hold secrets. The trash keeps every file the session had until you purge it.

## Cursor

Cursor keeps its chats on its server, and its `ls` command is an interactive picker. swrm can launch it, resume it, and sync its MCP servers, but it cannot list, read or search its chats.
