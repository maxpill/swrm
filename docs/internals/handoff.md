<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Handoff

Handoff moves a session to another CLI or profile. The feature lives in `internal/handoff`. The TUI picker (`c` in the session list and in the reader, `internal/tui/sessions_handoff.go`) and the command `swrm handoff` (`cmd/swrm/handoff_cmd.go`) only call it.

`swrm handoff <cli>/<id> --to <cli>[@profile] [--note TEXT] [--summarize] [--mode auto|native|prompt] [--full] [--print] [--dry-run]`

## Why the target gets a real history

The target must receive the conversation as its own history. A pasted transcript makes the model review it, start over, or ask what to do. So swrm writes a session in the target CLI's own format when it can.

Every adapter's `Messages` is converted into one version-free type, `handoff.Bundle`. `handoff.Plan` is a pure function, covered by table tests. It picks one of three deliveries.

```mermaid
flowchart TD
  start["handoff.Run"] --> doc["bundle the conversation<br/>and write the transcript file"]
  doc --> same{"same CLI, its standard profile,<br/>same folder, and it can fork?"}
  same -- "yes" --> fork["fork: the CLI copies the session"]
  same -- "no" --> can{"can swrm write<br/>this CLI's sessions?"}
  can -- "yes" --> seed["native: write a new session"]
  seed --> check{"does it read back<br/>the same?"}
  check -- "yes" --> resume["resume it"]
  check -- "no" --> drop["remove it"]
  drop --> prompt["prompt: one message<br/>holds the conversation"]
  can -- "no" --> prompt
```

`--mode native` skips the fork and turns both ways to the prompt into an error. `--mode prompt` goes straight to it.

## Deliveries

- **fork**: the same CLI, the standard variant, the default account, and a session on the CLI's own provider. The CLI forks the session itself, with `adapter.Forker`:
  - Claude: `claude -r --fork-session`
  - Codex: `codex fork`
  - OpenCode: `opencode --fork` (OpenCode 1.x only, see below)
  - A preset or a profile never forks. Thinking signatures do not verify across providers or accounts (upstream issue claude-code#21726). Such a handoff gets a written copy instead.
- **native**: `adapter.Seeder` writes a new session of the target CLI from `Bundle.Turns()`. Then `ResumeCommand` resumes it.
  - Claude: writes a JSONL file. Each record has a `parentUuid` link to the one before. User and `<synthetic>` assistant records hold plain text. The file also has a `custom-title` record. It is written under the resolved working directory, because `claude -r` looks only there.
  - Codex: writes a rollout file shaped like Codex's own Claude importer. It does not write to the SQLite database. `codex resume <id>` finds the file by id and indexes it itself.
  - OpenCode: builds an export document with newly minted ids, then imports it in the target working directory.
- **prompt**: used for agy and cursor, whose storage swrm cannot write. It is also the fallback for every other mode. One message holds `SeedText`, followed by the tail as `<turn>` blocks.

### OpenCode 2.x

OpenCode 2 changed the verbs. Verified on 2.5.1.

- The major version picks the commands. It comes from the detected hint, or from `--version`, which is cached per binary build (`major`).
  - 1.x: `export` and `import`.
  - 2.x: `session export|import|delete --standalone`. `--standalone` means no shared background server. This keeps a profile's `XDG_DATA_HOME` intact.
- 2.x export finds only the sessions of the current working directory's project. So swrm runs export in the session's own directory.
- A 2.x import takes the flat 2.x document (`seedDocumentV2`). Its schema rejects a missing `info.projectID`, `cost` or `tokens`, and an assistant message without `agent` or `model`.
- On 2.x, `ForkCommand` is unsupported, because the root `--fork` flag is gone. Handoff seeds a session instead.

## Seed text

The first user turn of a written session is `SeedText`. It is framed like the CLIs' own compaction messages.

Its first line is `Handoff from <src>: <title>`. `adapter.PickTitle` reads the title back from that line.

## Turns

`Bundle.Turns()` guarantees the following. The writers depend on it.

- Turns alternate. The seed comes first. Runs of one speaker are joined. Noise prompts are dropped.
- An unanswered last prompt gets a reply that says so.
- Tool calls are sent as text. Only the newest 8 calls keep their `Output` (`outputCalls`). Each output is cut by `adapter.TruncateOutput` to 1,500 head and 500 tail runes.
- `NewBundle` cuts on a copy. `Messages` keeps up to 16,000 runes of each output (`adapter.ClipOutput`, 12,000 head and 4,000 tail), for the reader.
- A tool call that `ToolFolder` left on a prompt becomes the assistant turn after that prompt. This is work that no reply carried, usually a session cut off mid-run, which is the usual reason to hand off. `Turns()` and `PromptText` both do this.

## Drift check

Drift is checked on every launch. It is not assumed.

- `verifySeed` reads the written session back through the target's own reader, turn by turn.
- It compares the keys swrm wrote with the newest file the CLI wrote itself (`adapter.ShapeProber`, `adapter.ShapeDrift`).
- A new key added by the vendor is fine. A dropped or renamed key is drift.
- A failed check calls `Unseed`. `Unseed` removes only swrm's own file, or runs `opencode session delete`. It uses a context that outlives a cancelled handoff.
- OpenCode's `Seed` also removes the id it minted, if its import fails late.
- The handoff then falls back to the prompt delivery. The reason appears in the preview and in the status line.
- `--mode native` makes the fallback an error.

## Live probe and tested versions

`SeedVerifiedThrough` is the newest CLI version that passed the live probe.

- Run `SWRM_LIVE_HANDOFF=1 go test ./internal/handoff -run Live -v` to check a new vendor release.
- The probe writes with the real writers into the real homes. It resumes headless, checks that the model recalls the history and one tool output, and then deletes everything it wrote.
- The probe is never run in CI. It restores the real `HOME` for itself only. `TestMain` isolates all other tests.
- A probe that fails because of the provider (quota, a broken model config) verifies nothing, so the constant is not moved.
- The vendor-format fixtures (the Claude transcript and the Codex `rollout-2026-10-10…` file) are what the conformance `checkSeed` compares against.
- After a passing probe, move the constant to the new version.

## Summaries

`--summarize` (the `s` key in the picker) asks the target to summarize the omitted turns. This is for the case where the source is out of quota.

- The summary runs headless (`adapter.Headless`), with the prompt on stdin.
- Before the run, `guard.CheckAll` checks the target. A plan at 100% of its billed pay-as-you-go credit is blocked before the launch.
- The headless run leaves no session behind:
  - Claude: `--no-session-persistence`
  - Codex: `exec --ephemeral`
  - OpenCode 2.x: `run --standalone --archived`. OpenCode 1.x has no such flag.
- Anything that starts a vendor CLI with a target's environment checks the guards. Only a task started with `swrm ask` keeps its session.

## Selecting turns

`Select` keeps the first user message and a contiguous run of the newest turns after it.

- `Budget` is 60,000 bytes (`handoff.go`). The cost counts `PromptText` as it writes the turns, with only the newest 8 outputs, plus the task and the last request that the seed quotes.
- If the span from the last request alone is over `Budget`, `Select` keeps the newest turns that fit. The seed then quotes the last request instead. An unbounded tail can exceed the argument list limit in prompt mode, so this limit is required.
- A single message over `Budget`, and also the task, is cut to `lastRequestRunes` (8,000 runes) with `cutMiddle`. The cut keeps both ends and adds a line that says the middle was removed. The question usually follows a pasted log, so the end is kept.
- `Render` writes the uncut text at the kept positions. The transcript file holds the rest.
- `--summarize` always sends the task and at least the newest omitted message, cut to fit. Otherwise the summary of an empty document would replace the list of earlier requests.
- With no note, the resumed session waits for the user. `i` or `--note` sets its first message.

## Preflight checks

- `swrm handoff` checks that the target is installed before it writes a seed. It uses `DetectAll` with `detectTimeout` (10 seconds), as `doctor.Run` does.
- Every adapter's `--version` call goes through `adapter.VersionOutput`. It sets `WaitDelay`. Without it, a child process that holds stdout kept `Output` waiting forever.
- Every other vendor CLI call that swrm waits on runs through `adapter.Output` or `adapter.CombinedOutput` in `internal/adapter/run.go`. They also set `WaitDelay`. These calls are OpenCode export, import and delete, Codex delete, and the headless summary.

## Picker

- The picker groups targets by CLI.
- It preselects the last target (`UIState.LastHandoffTarget`). If there is none, it uses the first usable target in another CLI.
- It marks fork and prompt targets, and targets that are not installed.
- It previews through `handoff.PreviewOf`, run as a command. The preview is tagged with its target, summary and note. A result for an old target or note is dropped.
- `handoffLoadCmd` sets `canFork` once, by asking `handoff.Plan` whether the source can fork. The `mode` function does no I/O, so it only reads that flag.

## Transcript file

`Render` still writes a Markdown transcript. The seed points to it as a reference.

- Name: `<cli>-<shortid>-<timestamp>.md` in `<config>/handoff/`.
- Permissions: the directory is 0700 and the file is 0600.
- Old files are pruned after 30 days.
- The transcript directory is passed as an extra directory only where that does not change the workspace. For Claude this is `--add-dir=<dir>`, in the `=` form, before any prompt. `--add-dir` is variadic, so a separate value would swallow the prompt.
- Antigravity records `--add-dir` as its workspace, so it gets no extra directory.
- Codex gets none either. From 0.178 it refuses to resume or fork with `--add-dir`, and the flag only adds write access: Codex reads the file without it.

## Missing session folder

If the folder recorded for the session is gone, the handoff continues in `Request.Dir`. That is the folder where swrm was started. The CLI and the picker set it. The handoff never forks in this case. The preview names the folder.

Without a `Request.Dir`, the handoff fails before anything is written.

A resume that fails for this reason wraps `session.ErrDirGone`. The note then offers the `c` key.

## Terminal tabs

The session list's `f` and the picker's `c` open the session in a new terminal tab. The swrm tab stays open. Code: `internal/terminaltab`, with the environment logic in `internal/tablaunch`.

- Ghostty uses its AppleScript API. Terminal.app uses AppleScript too. For any other terminal, or when automation is denied, swrm shows the command to run by hand. That command has argv only, never env values.
- Only ` exec /bin/sh '<launcher>'` is typed into the tab. Typed text lands in the scrollback and the shell history. A prompt's control characters also reach the line editor.
- The `cd`, exports and argv go into a 0600 temporary script. The script deletes itself first.
- The exports are only the launch's overlay on `os.Environ()` (`envOverlay`). The new shell starts from the user's own environment. Copying all of swrm's environment would carry every shell secret, and stale `TERM_SESSION_ID` and `GHOSTTY_*` values.
- The variables the launch drops are listed as bare names. `buildCommand` turns them into `unset`.
- The home variables (`homeVars`) are always exported. This is needed when swrm runs inside a profile session and holds a home that the terminal's shell does not.
- The tab script runs `unset` on every launch-scoped name that the final environment lacks (`launchScoped`). The names are tokens, markers and CLI homes. The tab's shell might export one of them from an rc file that swrm never read.
- An account launch also unsets `ANTHROPIC_API_KEY` and `ANTHROPIC_AUTH_TOKEN`.
- When a tab cannot be opened, the error shows a short manual command (`manualCommand`). It uses the profile that `account.SessionProfile` names, and strips the preset. Long arguments are cut by `process.ShortArg`. The full argv is never shown, because in prompt mode it holds the whole conversation.
- A guard that blocks the launch returns `tablaunch.BlockedError`. The handoff then calls `Unseed` on the session it wrote. The CLI does the same before it exits.
- Any other tab failure keeps the session, because the manual command can resume it.
- Terminal.app can open a new window instead of a tab. swrm polls the tab count for up to 2 seconds after ⌘T (40 polls, 0.05 s apart). Only then does it run `do script … in last tab`. This keeps the launcher from being typed into swrm's own tab.

## Antigravity list forks

For an Antigravity session, a list fork reuses the handoff budget as a text seed. It never writes Antigravity's SQLite database.

Fork confirmations say that the new conversation shares the project files, while its history is separate.
