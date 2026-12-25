<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Sessions, history and search

This part reads each CLI's transcripts into sessions and turns, caches them, searches them, and tracks usage and cost. The code is in `internal/adapter` (one subpackage per CLI), `internal/session` (cache, scan, resume), `internal/stats` (usage and cost), `internal/pricing`, `internal/search`, `internal/trash`, `internal/live`, `internal/blame` and `internal/race`.

Where each screen gets its data:

```mermaid
flowchart LR
  files[("transcripts<br/>of each CLI")]
  state[("state files of Claude<br/>and Codex, and ps")]
  prices[("price table")]

  files --> scan["session.ScanAll"] --> cache[("session cache")]
  files --> usage["stats.ScanUsage"] --> gob[("usage.gob:<br/>tokens, no prices")]
  cache --> update["search.Update"] --> index[("search.gob")]
  files --> update
  state --> live["live.Read<br/>every 3 s"]

  cache & live --> list["session list"]
  files -- "on demand" --> reader["reader"]
  index --> search["search"]
  gob & prices --> stats["stats and cost"]
```

The files of the CLIs are the only source. Every cache can be rebuilt from them, except pins, tags, trash and the usage of deleted sessions.

## Tool calls

Tool calls ride on `Message.Tools`. They are never turns of their own. `adapter.ToolFolder` never puts them on a "You" turn.

`NewToolCall` (`internal/adapter/tools.go`) builds a `ToolCall` from the tool name and its JSON input. It reads Antigravity's capitalised argument names (`CommandLine`, `Path`, `AbsolutePath`, `TargetFile`) as well as the lowercase ones. `edit_file`, `write_file`, `replace_file_content` and `write_to_file` count as write tools.

- A call that no known key names shows `ServerName/ToolName`. Otherwise it shows its first three short arguments as `key=value` (`firstArgs`).
- Keys that look like secrets are left out (`secretArg`).
- `Failed` comes from what each CLI records: Claude `is_error`, Codex `exit_code` or status, OpenCode status or `metadata.exit`, and Antigravity field 31.
- A diff is the vendor's patch, or a go-udiff of the old and new strings (`tooldiff.go` in `internal/adapter`). It is cut after the `+/−` counts are taken.

Antigravity 1.6 runs a tool as step type 132. The call is at (5,4) as `{1: id, 2: name, 3: JSON args}`, and the output is at (140,2,1). Earlier builds used one step type per tool, with the call at the same (5,4). Those steps carry no output.

Reader-only fields never reach handoff text. `Label` (the model's own words: Claude's `description`, Antigravity's `toolSummary`, or a `title` argument), `Diff`, `Added`, `Removed`, `Failed` and `Error` are for the TUI reader only. Handoff and export text leave them out, and `TestReaderOnlyToolFieldsStayOutOfTheHandoff` (`internal/handoff/bundle_test.go`) checks this.

`Message.Note` gives the reason a prompt got no reply. Antigravity step 17 and failed or interrupted Codex turns set it. `ToolFolder.Note` (`internal/adapter/tools.go`) only sets it on a trailing prompt. A later reply clears it.

`Note` never reaches a handoff, an export, the search index or the turn count. The same holds for the reader-only tool fields.

## Caches are derived and versioned

Session and usage caches are derived data. When a field's shape changes, bump its version: `session.CacheVersion` (the `CacheVersion` constant in `internal/session/cache.go`), `usageCacheVersion` or `detectCacheVersion`. A version mismatch discards the cache and rebuilds it.

The exception is `Cache.Meta` (pins, tags and trash). It is user data. It is migrated across versions and never dropped.

Bump the version when a field starts being filled, not only when the shape changes. A scan that fills a new field leaves old entries under the same fingerprint, so the field stays empty until the file changes. `Session.Branch` and `Session.Account` are examples of fields that need this.

## Usage cache

The usage cache is `usage.gob` in the cache directory. It is gob because JSON is much slower to decode, and the file is read on every TUI start and guarded launch. A legacy `usage.json` is read only when no gob exists. After the first save it is renamed `*.migrated` and never read again.

An entry whose file is gone is kept with `Gone` set. Claude Code deletes transcripts after `cleanupPeriodDays`, so these entries are the only record of that spend. They survive version bumps and rescans.

- `withDeleted` keeps the message ids of an OpenCode database that a rescan no longer finds. `opencode.db` outlives its sessions, so a record whose message id is gone from a successful read is carried over.
- `originalsFirst` bills a response held by several files to the original file, not a fork. Sub-agent files and legacy OpenCode message files come last.

A `usage.gob` that will not decode is renamed `.corrupt-<ts>`. A file written by a newer build, or one that cannot be read, is never saved over. In both cases the `Gone` entries stay on disk.

Usage records store tokens, not prices. `ScanUsage` prices each record at read time with `stats.pricer`. A refreshed price table therefore reaches cached files. Only a CLI-reported cost is stored, as `VendorCost` (OpenCode).

`pricing.Rates.ForPrompt` applies the `_above_Nk_tokens` rates to the whole response once input, cache read and cache write together pass the threshold.

## Sub-agent spend

Sub-agent spend is keyed to its parent session.

- Claude: any file under `<session>/subagents/` counts, including `subagents/workflows/<wf>/`.
- Claude Code 2.1.347 and later write compaction calls to `<session>/subagents/model-calls/*.jsonl.record`. A `sent` line names the model. The next `came` line holds the usage and `requestId`, linked through `parentUuid`.
- Codex: a rollout is keyed by `thread_spawn.parent_thread_id`, or by the top-level `parent_thread_id` (guardian reviews).
- A guardian's first `token_count` total includes the parent's inherited usage. Its baseline is `total − last_token_usage`.
- OpenCode: `parent_id` is followed to the root session, however deep the chain is.
- Antigravity: `parent_conversation_id` keys a sub-agent to its root. See the Antigravity section below.

## Codex usage

A Codex rollout with `token_usage_record` lines is billed from those lines, one record per `response_id`. These lines include compaction calls, which never reach `token_count`. Older rollouts keep the `token_count` path.

`parseCodexUsage` decides from the line head alone (`codexHead`). It skips compactions, response items other than assistant messages, and events other than `token_count`. Any other shape takes the full decode.

## Antigravity usage

Antigravity usage is one record per `gen_metadata` row, read by `antigravity.ReadResponseUsage`.

- Tokens come from field 1.4. The response id at 1.4.7 is the dedupe key.
- A database without `gen_metadata` has no usage. It is cached that way.
- Only the steps that responses ended on are read, unless a response has no time.
- A response's time comes from its step, else the newest earlier step, else the earliest later step, else the conversation's creation time from its summary, else the file mtime. The mtime comes last because every checkpoint moves it.
- Records are read from every `conversations/*.db` of the default and profile agy homes.

Each record keys to its own conversation. `parent_conversation_id` keys a sub-agent to its root. The parent index is read from each home's summaries and cached in `usage.gob` under that database's `DBFingerprint` (`agyIndex`). Parents are only ever added. A warm scan therefore opens no database. A parse that cannot read this index is reported and not cached.

## Prices

A failed price download keeps the cached table. `RefreshNow` reloads it.

The failed download still touches the cache mtime. An offline machine then retries once a day, not on every launch.

Unknown `codex*` models get the `gpt-5` fallback rates, not Claude's.

A price from a family fallback is an estimate. `pricing.ForEstimate` returns it with `Entry.Estimated` set. Stats mark estimates with `~`, and `--json` sets `estimated`.

The embedded Claude family fallbacks follow the current table's rates. A stale Opus fallback over-reports cost wherever the table lacks the model.

## Shared cache files

`Cache.Save` (`internal/session/cache.go`) writes a session cache safely across processes.

- It takes `<path>.lock` with `internal/filelock`.
- It re-reads the file and applies only this `Cache`'s own `Meta` edits. The edits are diffed against what was loaded, field by field and tag by tag. Pins, tags and trash set by another process survive.
- Bytes equal to the file's are not written.
- A file that cannot be read is never saved over. A corrupt one is renamed `.corrupt-<timestamp>`.

A `Cache` that is changed while a goroutine saves it must go through `Detach`. `Detach` returns a snapshot and rebases the cache.

The usage cache is saved by `mergeSaveUsageCache` (`internal/stats/cache.go`). It takes the same kind of lock and carries `Gone` entries from disk. A partial re-parse keeps the previous cached entry.

`adapter.SaneTime` zeroes timestamps outside 1970 to 9999 at parse time. `Cache.Save` zeroes any invalid time instead of failing the whole file.

The account caches (`account/cache.go`, plan usage and logins) use `cacheFile.edit`. It saves one entry at a time over a fresh read under `<path>.lock`. A probe can take up to 45 s. Saving the map read before the probe would erase what other processes probed meanwhile.

## Scanning

Every scan goes through `Cache.Scan` and then `MergeResult`. `Cache.Scan` (`internal/session/scan.go`) passes the cache's `KnownByPath` and `Sources` to the adapters.

`ScanAll` with a nil `known` forces a full rescan. It also drops the source states, so the `--reindex` flag of `swrm search` uses it only when everything must be read again.

- `Cache.Sources` (`adapter.SourceState`, `omitempty`) is kept for files of 1 MB or more (`ResumeMin`). It lets Codex resume a grown rollout from its last complete line. Resume is validated by `dev`/`ino` and by a head and tail `CRC64`.
- OpenCode databases with an unchanged fingerprint are not opened.
- `Cache.Save` and `DetectAll` skip rewriting when nothing changed.
- The scan skips re-reading under the lock when the file stat matches what was loaded.
- Under the lock, `usageCache.loaded` decides whether the file is decoded again. It is decoded only when its fingerprint moved since this process loaded it.

A panic in a scan, detect, index or snippet worker is recovered into that file's or adapter's error. A parser panic is the file's error (`parseSafely`) and is never cached.

`ScanUsage` always includes the default homes. It adds `CLAUDE_CONFIG_DIR`, `CODEX_HOME` and `XDG_DATA_HOME` as extra homes. An OpenCode profile's data directory is `<Home>/opencode`, because its variant sets `XDG_DATA_HOME=<Home>`.

A usage file that fails to parse (an oversized line or a bad row) is reported for that run. It is never written to the cache. A cached partial result would be trusted until the file changes.

## Partial scans

A partial scan never replaces a CLI's sessions. `Cache.Merge` replaces a CLI's whole set. So `ScanFiles` (`internal/adapter/scanpool.go`) returns `ctx.Err()` on cancellation, not a short list.

- A home that cannot be read contributes its known entries and an `adapter.PartialError`. The same applies to one directory inside a home, such as one Claude project directory.
- `ScanResult.Mergeable` (`internal/session/scan.go`) is true only for a whole picture: no error, or a `PartialError`.
- `session.MergeScan` is the one drain loop. It returns every adapter error prefixed with its CLI.
- A per-file read failure caches the entry with an empty fingerprint. The next scan retries it. An entry cached under its real fingerprint is never re-read.

Transcripts are read with `adapter.EachLine`. Never use a bounded `bufio.Scanner`: one pasted image can be a line over 8 MB.

`Session.Account` is stamped after every scan by `adapter.StampAccounts`, including cached entries. Resume uses it to pick the profile's home. An unset value would launch the vendor CLI where the conversation does not exist.

## Fingerprints

`adapter.FileFingerprint` is mtime plus size. Both halves matter: a file rewritten with different content in the same second must invalidate the cache, and so must a file whose size changed with its mtime kept. A test checks a size change with the mtime kept the same (`internal/adapter/scanpool_test.go`).

A SQLite database commits into its `-wal` file without touching the main file. Anything that fingerprints a database uses `adapter.DBFingerprint`, which folds in the `-wal` stat.

A transcript that fails to open keeps its known entry with an empty fingerprint. An empty fingerprint never matches, so the file is re-read. The entry stays listed (`KnownByPath`). `search.Update` keeps a document whose transcript read failed, under its old fingerprint.

## What counts as a session

A sub-agent is never listed as a session. It shares its parent's context and cannot be resumed on its own. The rules are:

- Claude: `subagents/agent-*.jsonl`.
- Codex: a `session_meta.source` with a `subagent` key.
- OpenCode: a `parent_id`.
- Antigravity: a `parent_conversation_id`.

A dropped file is never cached, so it is read again on every scan. `resumeRollout` therefore stops at a sub-agent's `session_meta`. Without this stop, every scan parses whole rollouts that are then dropped.

`MessageCount` is the number of turns that `Messages` renders, so `MessageCount == len(Messages)` must hold.

- Antigravity counts the texts of step types 14 and 15 during the scan. Raw steps are far too many.
- OpenCode counts user and assistant messages that have a non-blank text part. Its fingerprint also holds the raw row count and the newest message or part time, because a reply's text can land after the session row's last update.

A session with no explicit title and no real typed prompt is dropped. Examples are slash-command-only sessions, imported stubs and aborted empty sessions.

`LastActiveAt` is the timestamp of the last record, not the file mtime.

Claude's `Cwd` is the cwd whose encoding matches the project directory, because `claude -r` only looks there. `ResumeCommand` (`internal/adapter/claude/claude.go`) sets `Dir` to that `Cwd`.

## Claude transcripts

A prompt sent while Claude is working is an `attachment` record. Its `queued_command` has `commandMode: prompt` and `origin.kind: human`. It is never a `user` record, and it is a turn. Notes from other agents (`peer`) and `task-notification` records arrive the same way and are not turns.

- Claude's own `No response requested.` is not a reply. It counts only when the text and the `<synthetic>` model both match. swrm's own seeds carry the `<synthetic>` model too.
- A `<synthetic>` record with `isApiErrorMessage` is not a reply. Without this, a quota notice makes a prompt look answered.
- `promptSource` does not mark system-sent prompts reliably. They appear as `isMeta`, as `<task-notification>`, or as `typed` on Claude Code 2.1.29x.

Claude drops an abandoned prompt. That is a prompt no record names as `parentUuid` or `logicalParentUuid`, and that was sent again or replaced before any reply. It is kept if it is the last prompt or the file has no parent links at all. `scanLight` subtracts the same prompts (`branches`), so `MessageCount` equals `len(Messages)`. `Transcript` follows the same rule.

A queued prompt delivered again before any reply or tool call counts once, as its last delivery.

Claude Code deletes transcripts older than `cleanupPeriodDays`. The default is 30 days. No value turns this off. `0` is rejected, and a rejected value stops the whole settings file from loading, hooks included. `doctor` warns for each Claude home that is left at the default or set below 1 (`internal/doctor/environment.go`).

## Codex transcripts

Codex 0.16x and later write each message as an `item_completed` record with a `UserMessage` or `AgentMessage` item, plus a `response_item`. Only one of the two streams is read.

- A `Plan` item is the agent's turn. Its `response_item` twin wraps the text in `<proposed_plan>`.
- A `<send_user_message_question_reply>` block is shown as the answers.
- Codex Desktop import markers, `[external_agent_tool_call: …]` and `[external_agent_tool_result…]`, are tool calls. `<EXTERNAL SESSION IMPORTED>` is not a turn.
- A code-mode `exec` wrapper is hidden only when a tool item landed between its call and its output, or when its output starts with `Script running`. Any other wrapper is a call with its output. It is failed when the output starts with `Script failed`.
- A web search carries one `title — url` line per result.

`Transcript` decodes message records only, never tool output. Tool output in a large rollout would make every read slow.

`session_meta.git` is optional in the shape check. Codex writes it only inside a git repository.

A Codex Desktop import (`turn_id` `external-import-turn*`) stamps every record with the import time. Created and last-active times therefore come from the minimum and maximum `task_started.started_at` (epoch seconds).

## Codex threads

Codex keeps every thread in `thread_history_1.sqlite`. It keeps that record after removing a rollout or compressing it to `.jsonl.zst`.

A thread in `state_5.sqlite` is listed from the database when all of these hold: it is not archived, it is not a sub-agent, and it has no readable `.jsonl`.

- Its `SourcePath` is `<db>#<id>`. Its fingerprint is `th-<items_revision>-<next_ordinal>-<updated_ms>`. Its anchors are `ordinal:N`.
- The thread is read-only. Resume and fork return `ErrNotSupported`, because Codex needs the rollout. `SessionFiles` is nil. Handoff writes a new session.
- `threads.name` in `state_5` is a stored title. It beats `session_index.jsonl`. The title "Imported session" is a placeholder.

Codex databases open read-only. An `&immutable=1` connection ignores the WAL, so it is used only while the `-wal` file is empty (`openDB` in `internal/adapter/codex/state.go`).

`codex delete` needs `--force` when there is no terminal. Without a terminal, codex refuses to confirm and deletes nothing.

## OpenCode

OpenCode sessions use `SourcePath = <db>#<id>` with a fingerprint per session. That makes `Known` and the search index per session.

OpenCode 2 migrates each 1.x session once. The migration state is in `kv` under `migration.v1-v2`: phase `sessions` with a cursor, then `completed`.

- After the migration completes, only `session_v2` is listed. A 2.x delete removes only the 2.x row, so the 1.x row would otherwise come back.
- During the migration, a copied id's 2.x row replaces the 1.x row. A session archived in 2.x stays hidden.
- Usage also reads 2.x assistant rows.

An assistant row's items come from its `session_part` rows, ordered by ordinal, and then from its inline `content`. OpenCode 2.5.1 leaves `content: []` empty. Text items form the turn. Tool items become `ToolCall`s. The output is the state's text content, or `error.message`. `patchText` names the files. Reasoning is skipped. A row with only tool items adds no turn of its own. The turn count uses the same rule.

Legacy OpenCode sessions spread one session across `session/`, `message/` and `part/`. `part/` is keyed by message id alone.

## Titles

Titles come from the vendor first, then from the prompt.

- A stored title wins over a prompt. For Claude, that is `custom-title`, then the latest `ai-title`. For Codex, `session_index.jsonl`. For OpenCode, the title unless it is `New session - <date>`. For Antigravity, `conversation_summaries.db`.
- Stored titles go through `adapter.ExplicitTitle`. Never send them through `PickTitle`, whose prompt filters reject `[TAG] …`.
- Claude titles pick from the first six non-noise prompts, the same way as Codex.
- Claude Code rewrites `ai-title` to the agent name on every turn once a session is named. So slug-like ai-titles and ai-titles equal to an agent name never replace an earlier real title.

Every title goes through `cleanTitle` (`internal/adapter/textutil.go`), behind `ExplicitTitle` and `PickTitle`.

- `[Image #n]` and `[Pasted text #n]` placeholders are removed. Leading markdown and backticks are removed.
- A leading path becomes its base name. A lone slug or `name.md` becomes words.
- A fork's trailing ` ⑂` on `agent-name` or `ai-title` is stripped before the slug check.
- Secret-shaped tokens and emails become `…`. An email needs an alphabetic top-level domain, so `react@18.2.0` stays. `git@host:path` is kept.
- A long prompt keeps its first sentence. The title is cut at a word boundary at 60 runes.
- Input is stripped of control sequences first, then capped at 4 KB.

`HandoffTitle` also reads titles from older swrm seeds. These take the form `Continue a <src> conversation … Original task: "…"` or `Read <config>/handoff/<src>-…`.

Titles that live outside the transcript are applied after `ScanFiles`. A rename then refreshes cached entries without a fingerprint change. `search.Update` refreshes carried-over document metadata for the same reason.

## Antigravity

Antigravity has its own storage layout.

- An agy user step's prompt is protobuf field (19,2). It is the only text of that step. The prose heuristic is only a fallback for when the field is absent. The heuristic dropped short prompts such as "proceed" and "hi", and it turned the injected `<PLAN>…` block into a turn.
- An assistant step (type 15) is a turn only for its reply at (20,1). Reasoning at (20,3) and announced calls at (20,7) are not turns. `allText` applies only when field 20 is absent.
- A run cut off before any reply is the prompt plus its tool calls.
- Step 17 is an error step. Its message is at (24,3,1), or the raw error at (24,3,2).
- The model is in `gen_metadata` (3,28). The branch is in `trajectory_metadata_blob` (1,4). A step's time is in seconds at (5,1,1). An older file leaves these blank.
- Records of a conversation are keyed to that conversation. A `parent_conversation_id` keys a sub-agent to its root.

Antigravity keeps `brain/<id>/` and `annotations/<id>.pbtxt` beside each database. Its conversation databases have SQLite sidecars that can hold committed data. A conversation is opened `immutable=1` only when its `-wal` is absent or empty. Otherwise the immutable view misses steps that agy has not checkpointed yet.

## Search

`search.Fold` (`internal/search/fold.go`) folds diacritics one rune at a time: `ł` becomes `l`, and other letters become their NFD base letter. It is applied in `Tokenize`, to the title check and to snippets. So `usun` finds `usuń`, and snippet rune offsets stay valid.

- Runs of letters and digits joined by a single `_`, `-` or `.` are indexed as a whole token, and also as fragments. Text after each dot is indexed too. So `process.env.SWRM_HOME` gives `swrm_home`, and `TOOL_M4_OK` matches precisely. The fragments `m4` and `ok` are shorter than `minTokenLen`.
- Every query term stays a prefix. Exact matches on non-last terms cut recall for Polish text, for example `napraw błąd`.
- Equal scores rank the newest first. `SearchQueryTotal` reports the match count before the limit is applied.
- Text printed to a terminal (`export`, `sessions`, `handoff --print`) goes through `adapter.StripControls`.
- On darwin, `swrm -` compares directories case-insensitively, because `Projects` and `projects` are the same directory there (`config.CaseInsensitiveFS`).
- `Doc` carries `Branch`, `Model` and `LastActiveAt`, so filters need no join with the session cache.

`search.Update` copies the old `Doc` of an unchanged transcript verbatim, and refreshes only its metadata. So a change to what `Doc` stores needs a bump of `indexVersion` (`internal/search/index.go`). Without the bump the old documents would never be rebuilt.

## Adapter capabilities

Each capability must have a matching interface method, and the conformance suite checks both. A capability that claims more than the code does makes a feature silently cover less than it says.

- `IndexableTranscript` and `Transcript` go together.
- `StructuredTranscript` and `Messages` go together.
- `IncrementalScan` and `ListOpts.Known` go together.
- `Fork` and `Delete` go together.

A capability that cannot be verified is set to false, with the reason written in the code. For example, Claude's `Fork` is false. Truncating a real transcript has not been verified against `claude -r`. Only swrm-written seeds have been resumed. A fork that Claude rejects costs a conversation, not a keystroke.

A capability flag must describe a feature that exists. Each one needs an interface method and a caller.

## Anchors

A turn is addressed by its anchor, never by its index. `Message.Anchor` is the source record that a turn came from, in the form the adapter's storage uses.

The position of a turn in the slice that `Messages` returns is not its position in the file. Each adapter drops records it cannot render as a turn. Claude skips empty messages. Codex skips injected `<environment_context>` blocks. One Antigravity `steps` row can expand into several turns. Any code that turns an index into a source position would depend on replaying that filter exactly.

The conformance suite checks that anchors are present and unique.

## Fork and seed

A fork is prefix truncation. It is never re-parenting. Keeping a prefix leaves every surviving record with its neighbours. Only the header's identity needs to change.

- Trailing tool calls whose output was cut must be dropped. An unmatched call is rejected by the API on resume.
- The cut is reported. It is not moved silently.
- The conformance suite hashes the original's files before and after the fork. An implementation that truncated in place would pass every other check while destroying the session it was meant to branch from.

`opencode import` keeps the ids in the file. It also updates an existing session's directory from its own cwd. So the OpenCode fork and seed re-mint every session, message and part id, in the vendor's time-hex plus base62 format (`ids.go` in `internal/adapter/opencode`), and import into the session's cwd.

The fake binary in the OpenCode adapter's `testdata/` directory mirrors this. If it minted ids itself, a fork that created nothing would look like a success.

## Files a session owns

`SessionFiles` lists everything a session owns. `internal/trash` moves all of them together.

- Legacy OpenCode sessions have files in `session/`, `message/` and `part/`. Current OpenCode sessions live in one SQLite database that all sessions share, so they have no file that can be moved alone.
- Antigravity keeps `brain/<id>/` and `annotations/<id>.pbtxt` beside the database.

Trashing only the transcript orphans the other files and under-reports the space freed. A shared database must never be moved, because that would destroy unrelated conversations. Such a move is refused.

## Trash

Trashed sessions are moved, never deleted. `internal/trash` moves transcripts into swrm's own directory, with a `manifest.json`. `Purge` is the only destructive call. The `trash purge` command asks for confirmation first.

- The manifest is written before the file is moved. A file without a manifest cannot be recovered, while a manifest without a file is only noise.
- `Move` copies only on `EXDEV`, across devices. It removes its copy if the source cannot be removed. A copy left after any other rename error would list a live session as trashed.
- `Restore` never replaces a file that has reappeared (`moveNoReplace`). It makes a hard link and then unlinks the source. Across devices it copies with `O_EXCL`. A directory is renamed, which never replaces a non-empty one.

Config sync follows the same rule. It writes only inside its managed markers, and it backs up the file before the first touch (`internal/store/managedblock.go`).

## Live state

`adapter.LiveProber` is implemented by Claude and Codex. Both read the state that the CLI records itself. A hook would need Codex's manual trust again.

- Claude keeps `<home>/sessions/<pid>.json`. Its `status` is `busy`, `idle`, `waiting` or `shell`, and `waitingFor` names what it waits for. A record counts only when its pid is alive and its process started at `procStart` (UTC). Otherwise a reused pid would revive an old session. A status that swrm does not know is `unknown`, and the TUI shows it as "open".
- The `*.key` files beside those records are Claude's secrets. Never open them.
- Codex keeps `thread_turns` in `thread_history_1.sqlite`. A killed run stays `inProgress` for good. So a thread counts as running only when a terminal process claims it (`resume <id>` in argv, or its cwd), or when it was written in the last 10 minutes (`unclaimedFresh`). Codex records no approval wait, so a thread waiting for approval shows as working.
- OpenCode, Antigravity and Cursor have no prober. Their columns and lock files were empty in the real data. Do not add one without checking the data first.

A headless run is a task, not a session to watch. `claude -p` records `entrypoint: sdk-cli`. `codex exec` records a thread with `source` `exec`. `swrm ask` uses both. Such runs are left out.

`live.Read` runs one `ps` through `adapter.Processes` (`ps -axwwo pid=,tty=,lstart=,command=`, with `TZ=UTC`). The TUI reads every 3 seconds (`live.Every`). It reads for the first time only after the first frame, and it rebuilds the list only on a change.

Pressing `enter` on a running session focuses its tab (`terminaltab.Focus`, by tty). A second `enter` resumes it. Only one process notifies at a time (`ClaimNotifier`).

## Race worktrees

A race never touches the user's checkout except to stage a pick. A [loop](loop.md) with worktrees is a race too, under the same id.

- Worktrees are in `<config>/race/<id>/<agent>`, on branch `race/<id>/<agent>`. Records are in `state/race/<id>.json`.
- A cleaned race keeps its record. The record ties its sessions to the repository. `race.Worktrees` reads these records, and blame uses them.
- `Changes`, test results and `Unmerged` compare `git.Snapshot` trees. New files count. Ignored files do not.

`Merge` (`internal/race/result.go`) runs `git merge-tree` with `--write-tree` first. A conflict then changes nothing. A clean merge runs `merge --ff --squash`. `--ff` is passed explicitly, because a `merge.ff=false` config refuses a bare `--squash`. `Merge` never commits.

What the agent left uncommitted is committed on its side branch, without hooks or signing. The user's hooks and signing key apply only to the commit the user makes.

`clean` refuses while an agent's session is open, or while an agent holds work that was not merged (`Unmerged`). Tests run only through `show --test`, which stores the test command for the race (`race.SetTest`).

## Blame

Blame never guesses. Each line gets one of three matches.

- `exact`: the session's recorded edit holds the line.
- `likely`: the line matches only through a shell command that names the file, or it matches only once blanks are ignored. Agents write many files through heredocs. Without this, whole files would have no match.
- `near`: the line is too common to trace on its own (fewer than three letters or digits). It takes the origin of the nearest settled line in the same commit, within 12 lines (`nearReach`).

Any other line gets "no session found" and its commit. An edit made after the commit is never the origin.

The blame cache is `cache/blame.gob` in the cache directory. Entries are keyed by transcript fingerprint. A command's lines are stored once, with all its paths. Storing them once per path makes the cache far larger.
