<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Contributing

Bug reports, fixes and support for new CLI versions are welcome. For a new feature, please open an issue first, so we can agree on it before you write it.

## Setup

You need Go 1.26 and git. No vendor CLI is required: the tests use fake ones.

```sh
git clone https://github.com/maxpill/swrm && cd swrm
go build ./cmd/swrm
go test ./...
go vet ./...
golangci-lint run          # v2
```

The tests run offline and in temporary homes. They never touch your own CLI config.

**Do not try a build with `swrm sync` while only `SWRM_HOME` points to a temporary folder.** Vendor config paths come from `HOME`, so a sync would write the temporary store into your real CLIs. Set both, or use a container.

## Before you open a pull request

- `go test ./...`, `go vet ./...` and `golangci-lint run` pass. CI also runs `go test -race` on macOS and Linux.
- New files start with the same two header lines as the others. `golangci-lint run --fix` adds them to Go files.
- A bug fix comes with a test that fails without it.
- A change to a screen updates the golden files: `go test ./internal/tui -update`, then read the diff.
- Test data is made up. Never paste a real transcript, path, name or key.
- The user docs and `CHANGELOG.md` are updated if behaviour changed. The pictures are made by scripts: see [pictures](docs/internals/pictures.md).

## Where things are

[docs/internals/architecture.md](docs/internals/architecture.md) maps the packages. [AGENTS.md](AGENTS.md) lists the rules that matter most, for people and for coding agents. The other files in `docs/internals/` explain one subsystem each, with the reasons behind its rules.

A vendor's format changed and swrm shows wrong or missing data? A small, made-up sample of the new format in an issue is the most useful thing you can send.
