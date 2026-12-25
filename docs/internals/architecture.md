<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Architecture

swrm is a Go launcher, browser and config layer over the vendor CLIs. It is one binary with no runtime dependencies. It has no chat mode of its own; the vendor CLIs do the model work.

Before a change is done, run `go test ./... && go vet ./...`. CI also runs golangci-lint v2.

## Dependencies

- Go 1.26 (`go.mod`).
- `modernc.org/sqlite` is the only heavy dependency. It is pure Go, so no cgo is needed.
- Keep `modernc.org/sqlite` for Antigravity. Antigravity keeps each conversation in its own SQLite file, and the JSON caches beside them go stale. Do not add it for other stores without a comparable reason.

## Packages

The table lists every package under `internal/`, plus `cmd/swrm/`.

```
cmd/swrm/          arg parsing and command entry points
internal/config/   paths, UI state, atomic writes, platform helpers
internal/filelock/ cross-process file locking
internal/process/  generic process spec + env overlay + exec (no adapter deps)
internal/terminaltab/  open a prepared CLI launch in a new Ghostty or Terminal.app tab (Supported checks OS/TERM_PROGRAM; otherwise exec in place)
internal/tablaunch/  guard check, then a launch in a new tab with only its env overlay (list forks, handoff, race)
internal/live/     which sessions run now and what they do; macOS notifications
internal/race/     one task for several agents, each in a git worktree; merge back and clean
internal/blame/    git blame lines matched to the edits recorded in transcripts
internal/git/      shells out to git (optional, like gh); `Snapshot` is the tree of a checkout with its uncommitted files
internal/adapter/  per-CLI integration (sessions, config targets, detection, fork); one subdirectory per CLI plus conformance/
internal/store/    canonical config (skills, commands, agents, models, MCP, rules, memory, hooks; Claude plugins as a source) + materialization into each CLI's native format; hooks/ holds the hook policy
internal/hookruntime/  swrm hook exec — the runtime behind every generated hook entry
internal/syncer/   the one entry to the sync engine: trigger, opt-in, deadline, the sync before a launch
internal/variant/  profiles: `variants.toml`, its operations, homes and tokens
internal/account/  what is known about a profile: who is signed in, plan usage, failover, its env
internal/launch/   application launch planning (target, env precedence)
internal/delegate/ one task run headless in another CLI: env, guards, depth, write lock, process group
internal/loop/     one prompt repeated in several agents, in a process of its own
internal/a2a/      A2A server and client over internal/delegate
internal/handoff/  cross-CLI handoff bundling, planning, verification and summarization
internal/session/  session cache + catalog + lifecycle operations
internal/guard/    pre-launch checks; subpackages usageguard and budgetguard
internal/tui/      the terminal UI behind a root model
internal/stats/    usage scanning
internal/pricing/  model price table and family fallback estimates
internal/search/   inverted index over transcript text
internal/trash/    recoverable session removal
internal/export/   markdown/text transcript export
internal/doctor/   diagnostic checks and `--fix`
internal/install/  CLI install/update recipes and self-update
internal/wizard/   first-run setup wizard
internal/configbundle/  the whole config in and out of one JSON file, with secret redaction
internal/chromalexers/  chroma's lexers, copied so they load on first use
internal/redact/   secrets held in MCP args, urls and headers; shared by bundles and the dry-run diff
internal/gh/       shells out to the GitHub CLI (optional external tool, never a dependency)
internal/testenv/  hermetic test HOME/SWRM_HOME/env isolation
internal/e2e/      end-to-end tests + a fake vendor CLI
```

The main dependencies. Helper, setup and check packages are left out.

```mermaid
flowchart TB
  cmd["cmd/swrm"]
  tui["tui"]
  data["session · search · stats<br/>live · trash · export"]
  handoff["handoff"]
  race["race · blame"]
  delegate["delegate"]
  loop["loop"]
  a2a["a2a"]
  syncer["syncer"]
  hook["hookruntime"]
  launch["launch"]
  account["account"]
  variant["variant"]
  store["store · store/hooks"]
  adapter["adapter, one per CLI"]
  files[("the CLIs' own files")]

  cmd --> tui & data & handoff & race & a2a & syncer & hook & launch
  tui --> data & handoff & syncer & launch & loop
  a2a & loop --> delegate
  loop --> race
  cmd --> delegate & loop
  delegate & handoff --> account
  account --> launch
  launch --> variant
  syncer --> variant
  syncer & variant & hook --> store
  data & race & store --> adapter
  adapter --> files
```

## Adding a CLI

- Write an `adapter.Adapter` for the CLI.
- Add it to the list passed to `adapter.MustNewRegistry(...)` in `cmd/swrm/main.go`. That call builds the package global `appRegistry`, which serves the CLI commands.
- `swrm hook` is dispatched before the registry is built. It constructs only its own CLI's adapter.
