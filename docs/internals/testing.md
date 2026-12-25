<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Testing and CI

Tests run offline, away from the developer's CLI homes, and under the race detector. `internal/testenv` isolates the environment, `internal/e2e` builds and drives the real binary with fake vendor CLIs, and `internal/adapter/conformance` checks every adapter.

## Verification patterns that catch real bugs

- The conformance suite (`internal/adapter/conformance`) runs against every adapter. Add new checks there, not in individual adapters.
- The incremental-scan check stores a cached entry with a sentinel title. If the real title comes back, the adapter ignored `ListOpts.Known`, so the cache does nothing.
- Drive the binary under a pty when a change touches startup or rendering. Golden tests call `View()` directly, so they cannot catch a deadlock in the event loop. A pty run diffed against the previous build shows a program that paints nothing.
- The pty harness must answer the terminal's capability queries (`OSC 11` and `ESC[6n`). Otherwise the program blocks waiting for a reply.
- pty tests need a VT emulator, not escape-stripping. bubbletea repaints differentially, so stripped output is a set of frame fragments. A visible line may never appear whole in it.
- Compare against the previous binary for anything about performance. Build the old commit, run both, and diff the output. Identical output with a better number is the claim to make.

## Golden files

- `internal/tui/testdata` holds the golden files. `golden_test.go` pins screens at `narrowWidth` (80), `wideWidth` (120) and `ultraWidth` (200). Other tests also use 178, a full-screen terminal with the preview and the reader's rail.
- Regenerate with `go test ./internal/tui -update`. Then read the diff. That review is the point of the golden tests.

## Fake CLIs

- `internal/e2e/fakecli` stands in for every vendor CLI. It is symlinked under each vendor name and also as `gh`.
- It logs its argv and stdin. The e2e tests use this log to check that payloads go on stdin and never in argv.
- Use one fake-binary seam, not a `SWRM_*_BIN` override for each feature.
- The e2e fixture builds the fake CLI once per run and points PATH at the fake bin dir plus system dirs only.
- `TestMain` in `internal/e2e` removes the binaries it builds, so a run leaves nothing in `$TMPDIR`.

## Isolating tests from real CLIs

Every package whose tests reach a CLI home calls `internal/testenv` from `TestMain`. `testenv.Run` and `testenv.Isolate` do the following:

- Set a temp `HOME` and `SWRM_HOME`.
- Clear `CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `SWRM_USER_HOME` and the `XDG_*` variables (`XDG_DATA_HOME`, `XDG_CONFIG_HOME`).
- Set `SWRM_OFFLINE` to `1`.
- Pin `GOPATH`, `GOCACHE` and `GOENV` to the real values first.

Why `GOPATH`, `GOCACHE` and `GOENV` stay real: `go build` under the temp `HOME` downloads modules into read-only files. `RemoveAll` cannot delete those, so temp homes pile up in `$TMPDIR`.

Why credentials are filtered: a failing test prints its environment. `testenv.Filtered` removes any variable whose name holds a credential. Names containing `*API_KEY*`, `*APIKEY*`, `*TOKEN*`, `*SECRET*`, `*PASSWORD*`, `*PASSWD*` or `*CREDENTIAL*` are removed, and so is any name ending in `*_KEY`. The e2e fixture builds its child environment with `testenv.Filtered`.

Why `CLAUDE_CONFIG_DIR` must be cleared: a session launched by swrm exports it. Without clearing it, `go test` run from that session ran `swrm sync` against the real profile and called `claude -p /usage`.

Why `SWRM_HOME` must be a temp dir: listing also scans account-profile homes from `variants.toml`. Without a temp `SWRM_HOME`, the antigravity suite listed the developer's real conversations.

A temp `SWRM_HOME` isolates only swrm's own store and state. Vendor config paths still come from the real `HOME`. A sync from a temp home therefore writes the developer's real configs from the temp store. This includes the TUI autosync that runs after `A` (sync on launch) if it is enabled there. Try builds in a temp home with no manifest, and never sync from it.

## The e2e suite

- `internal/e2e` finds portability and integration bugs. It builds the binary itself.
- Run it with `-count=1`. Go's test cache otherwise reports an old pass after a source change, because the cache does not see the binary build.
- Tests must not depend on the developer's installed CLIs. The fixture supplies its own.
- OpenCode's fork shells out. Its fixture sets `Adapter.Bin` to a stand-in under `testdata/`. The stand-in implements `export`, `import` and `session delete` over the fixture's own storage. Asking the real installation about a fixture session is the same mistake.

## Vendor flags

- Check flags against `--help` on the installed build before wiring a flag into an adapter. Documentation can be wrong for the installed version.
- `--trust` was passed to `cursor-agent`, which has no such flag.
- Some Claude builds accept `--permission-prompt-tool` and silently ignore it.

## gh

`gh` is treated like `git`. It is an optional external tool that swrm shells out to. swrm never installs it, and it is never a module dependency.

- Payloads go on stdin, never in argv. A config bundle can be large and can hold credentials. Every process on the machine can read argv.
- `gh gist view <id> --raw` prepends the gist description (gh 2.96.0). A bundle fetched that way does not parse.
- `gh gist view --filename <name> --raw` returns the file byte-exact.
- Only a live run shows this. Unit tests with fake output do not.

## Race detector and network

- `go test -race` is mandatory. CI runs it. A send-on-closed-channel panic once passed several releases because of its absence.
- Tests must not touch the network. `SWRM_OFFLINE=1` is set in `TestMain`. Without it, pricing fetches on a cold cache, results depend on whether the cache is warm, and goleak reports http2's pool goroutine as a leak.
- `lipgloss.HasDarkBackground` is queried only by `NewTheme`. An AST-walking test bans it elsewhere. It queries over stdin, so it deadlocks against bubbletea's input reader.

## CI

- `golangci-lint-action` must be v8 or later, because `.golangci.yml` needs golangci-lint v2.
- `@v6` pins golangci-lint v1.64.8, which is built with Go 1.24 and refuses a module that targets Go 1.26.
- CI uses Go `1.26.x`, the newest patch. Actions are pinned to a commit; Dependabot moves them.
- `setup-go` keeps one cache per OS and `go.sum`, and the first job that ends fills it for good. Only the `test` job uses it, because it compiles the most. Every other Go job sets `cache: false`.
- The fuzz targets run in one job per package. A target added to a package in the matrix is found by its name, but a package that gets its first one has to be added there. Give a job three targets at most, or it becomes the slowest. `fuzz` only sums them up, because `main` requires a check of that name.
- When fixing lint findings locally, expect several passes. Inserting `_ =` shifts every line number below it.
