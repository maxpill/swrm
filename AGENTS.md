<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# swrm: notes for people and agents working on this repo

swrm is a Go launcher, browser and config layer over the vendor CLIs (Claude Code, Codex, OpenCode, Antigravity, Cursor). It is one static binary. It has no chat mode of its own, and that is on purpose.

This file holds the rules that cost the most when broken. Each links to the page that explains it. Read that page before you change the subsystem.

## Commands

```sh
go build ./cmd/swrm
go test ./... && go vet ./...
go test -race ./...                          # CI runs this on macOS and Linux
golangci-lint run                            # v2
go test ./internal/tui -update               # regenerate golden files, then read the diff
go test -count=1 ./internal/e2e              # builds the binary itself, so never trust its cache
```

A change is done when tests, vet and lint pass and you have seen the changed command or screen run.

## Map

| Page                                                                  | Packages                                                            |
| --------------------------------------------------------------------- | ------------------------------------------------------------------- |
| [architecture](docs/internals/architecture.md)                        | every package in one table; how to add a CLI                        |
| [profiles and launch](docs/internals/profiles-and-launch.md)          | `variant`, `account`, `launch`, `guard`                             |
| [sessions](docs/internals/sessions.md)                                | `adapter`, `session`, `stats`, `pricing`, `search`, `trash`, `live`, `race`, `blame` |
| [handoff](docs/internals/handoff.md)                                  | `handoff`, `terminaltab`, `tablaunch`                               |
| [sync](docs/internals/sync.md)                                        | `store`, `syncer`, `doctor`                                         |
| [commands, agents, plugins](docs/internals/sync-items.md)             | the item kinds in `store`                                           |
| [memory](docs/internals/memory.md)                                    | personal memory in `store`                                          |
| [guard](docs/internals/guard.md)                                      | `store/hooks`, `hookruntime`                                        |
| [tasks and A2A](docs/internals/tasks-a2a.md)                          | `delegate`, `a2a`                                                   |
| [loops](docs/internals/loop.md)                                       | `loop`                                                              |
| [config bundles](docs/internals/config-bundle.md)                     | `configbundle`, `redact`                                            |
| [terminal UI](docs/internals/tui.md)                                  | `tui`, `chromalexers`                                               |
| [testing](docs/internals/testing.md)                                  | `testenv`, `e2e`, `adapter/conformance`                             |
| [releasing](docs/internals/releasing.md)                              | `.goreleaser.yaml`, `install.sh`, `scripts/package`, `install`       |
| [pictures](docs/internals/pictures.md)                                | `scripts/art`, `scripts/demo`, `docs/assets`                        |

## Rules

### Do not damage the user's setup

- **Never sync from a temporary `SWRM_HOME` while `HOME` is real.** Vendor paths come from `HOME`, so the temporary store would replace the user's real config. ([testing](docs/internals/testing.md))
- **Unknown is not deleted.** A file that cannot be read, or a store source that is missing, stops work on that kind. It never counts as "the user has none". ([sync](docs/internals/sync.md))
- **A foreign entry wins.** swrm writes only inside its own markers, and an owned entry with settings swrm cannot model becomes the user's. ([sync](docs/internals/sync.md))
- **Never delete a vendor's file.** Trash moves it and writes a manifest first. ([sessions](docs/internals/sessions.md))
- **A race never touches the checkout,** except to stage a pick. swrm never commits for the user there. ([sessions](docs/internals/sessions.md))

### Secrets

- **Never write a secret swrm does not have.** The store keeps env variable names. If a variable is unset, leave the key out. ([sync](docs/internals/sync.md))
- **Backups, caches with conversation text and exports are 0600.** ([sync](docs/internals/sync.md))
- **Payloads go on stdin, never in argv.** Every process can read argv. ([testing](docs/internals/testing.md))
- **A config bundle is untrusted input,** and its redaction is one-way. ([config bundles](docs/internals/config-bundle.md))
- **Errors never quote an invalid env entry.** It can hold a pasted key. ([profiles](docs/internals/profiles-and-launch.md))

### One way to do each thing

- **One sync engine:** `store.Layout.Sync`, reached only through `syncer.Run` and `syncer.BeforeLaunch`. A dry run reports exactly what a real run writes. ([sync](docs/internals/sync.md))
- **One launch path:** `launch.Prepare` and `launch.Env` build the environment, and the guards judge that environment. ([profiles](docs/internals/profiles-and-launch.md))
- **One query grammar:** `search.Query`, for the TUI and the shell. ([terminal UI](docs/internals/tui.md))
- **One scan path:** `Cache.Scan`, then `MergeResult`. A partial scan never replaces a CLI's sessions. ([sessions](docs/internals/sessions.md))
- **The user's home is `config.UserHome()`,** never `os.UserHomeDir()`: a profile session can have a `HOME` of its own. ([sync](docs/internals/sync.md))

### The guard

- **It fails closed.** Only exit code 2 blocks a tool, so every failure of the hook exits 2. ([guard](docs/internals/guard.md))
- **It must be fast.** A hook that outlives the vendor's timeout lets the command run. Keep the matcher linear in the length of the command. ([guard](docs/internals/guard.md))
- **`Explain` and `Evaluate` agree.** A rule can be checked before it is saved. ([guard](docs/internals/guard.md))
- **swrm never writes Codex's hook trust.** That would bypass a vendor's security control. ([guard](docs/internals/guard.md))

### The terminal UI

- **No synchronous I/O in `Update` or `View`.** Terminal queries count. Refreshes are a `tea.Cmd` with a typed message. ([terminal UI](docs/internals/tui.md))
- **`Capturing()` must be honest,** or `q` quits while the user types. ([terminal UI](docs/internals/tui.md))
- **One key means one thing on every screen.** ([terminal UI](docs/internals/tui.md))
- **Never close a channel from the consumer side.** ([terminal UI](docs/internals/tui.md))
- **Strip control characters** from everything that came out of a transcript. ([terminal UI](docs/internals/tui.md))

### Adapters and vendors

- **A capability flag must match a method that works.** If it cannot be verified, it is false, and the code says why. The conformance suite checks both. ([sessions](docs/internals/sessions.md))
- **Never guess a vendor's format or flag.** Check `--help` on the installed build and real output first. ([testing](docs/internals/testing.md))
- **Address a turn by `Message.Anchor`,** never by its index. ([sessions](docs/internals/sessions.md))
- **Bump the cache version** when a field changes shape or starts to be filled. `Cache.Meta` (pins, tags, trash) is user data and is migrated, never dropped. ([sessions](docs/internals/sessions.md))
- **A read-only task is held by the CLI's own flags,** not by asking the model. ([tasks and A2A](docs/internals/tasks-a2a.md))
- **Only `swrm loop` skips permission prompts,** and the guard's hooks still run there. `ask` and A2A never get a bypass flag. ([tasks and A2A](docs/internals/tasks-a2a.md))

### Dependencies

- `modernc.org/sqlite` is the only heavy one. `git` and `gh` are optional programs that swrm runs, never modules. ([architecture](docs/internals/architecture.md))
- Nothing heavy may load at startup. `swrm hook exec` runs before every agent command, and `scripts/bench-startup.sh` measures it.

## Style

- Comments state the rule that holds now, in a line or two. History belongs in the commit message.
- Every file starts with the author header, as in `cmd/swrm/main.go`; `golangci-lint run --fix` adds it to Go files. Never put it on `internal/chromalexers`, which is Chroma's code, or on `testdata`. The pictures get it from `scripts/art`.
- Test files are named after what they test. Test data is made up: no real paths, names, transcripts or keys.
- When behaviour changes, update the page in `docs/` for users, the page in `docs/internals/`, and `CHANGELOG.md`.
