<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Sync and the store

The store (`internal/store`) holds the canonical config: MCP servers, skills, commands, agents, rules, models, hook policy and memory. Its one sync engine, `store.Layout.Sync`, writes that config into each CLI's vendor files. `internal/syncer` is the only entry point: `syncer.Run` for explicit and background passes, `syncer.BeforeLaunch` before a launch.

One pass of `store.Layout.Sync`:

```mermaid
flowchart TD
  detect["find the installed CLIs"] --> lock["take the sync lock"]
  lock --> discover["Discover: what a CLI has<br/>and the store does not"]
  discover --> way{"one_way?"}
  way -- "no" --> adopt["Adopt: copy it into the store"]
  adopt --> pull["pullBack: edits and deletions<br/>made since the baseline"]
  pull --> rules["take rules from the primary CLI<br/>and models from each CLI"]
  rules --> write["write the store into each CLI<br/>and profile home"]
  way -- "yes: only report it" --> write
  write --> base["save the new baselines<br/>in materialize.lock.json"]
```

`--adopt` runs the Adopt step under `one_way` too.

## Backups and file modes

Backups hold secrets, so they are private.

- `backup()` and `RemoveSkill` write into `state/backups`. The backups dir and each timestamp dir are 0700.
- Files copied into a backup keep at most 0600.
- `materialize.lock.json`, `search.gob` and `usage.gob` are 0600 too.
- Reason: `.claude.json` and the antigravity and cursor MCP files hold tokens. A 0644 copy of one is a leak.

## Session carry-over and accounts

- `KnownUnder` and `KnownOutside` take the CLI id. `opts.Known` is the whole cache. An unfiltered carry-over merges other CLIs' sessions into this one.
- Claude's `SessionFiles` includes the `<id>/` directory (`subagents/`, `tool-results/`).
- `account.EnvErr` carries the variant's `Env`. A resume then runs on the same provider as a direct launch.
- A session with no account resumes and forks through `account.SessionEnv`. List, reader and handoff fork all use it.
- If exactly one home-less variant of the session's CLI names the session's model in `Env`, the session runs on that variant.
- A `claude-*` model always stays on the default login.
- Globs over a user-supplied home go through `adapter.GlobIn`. `[` or `\` in a path is a pattern character.

## One sync engine

`store.Layout.Sync` is the only sync loop. The CLI, the TUI and every launch call `syncer.Run`. Keeping one loop stops the three callers from reporting different results.

Background sync runs at startup only when the user has opted in (`Layout.AutoSync`):

- An explicit `auto = true` or `auto = false` in `[sync]` of `manifest.toml` decides.
- Without it, auto-sync runs once a real sync has written the materialize lock (`Layout.Synced`).
- Saving a manifest alone does not opt in. A fresh install never writes vendor configs unasked.

Because the background pass runs on every launch:

- Keep anything added to `Sync` idempotent.
- Keep steady-state conditions out of `Lines`. Use `Notes` for them. Otherwise an unchanged sync reads as a changed one.

Every file the sync changes gets a line, even when the payload is empty. An emptied managed block is still a write.

## Locking and vendor files

- The sync holds a flock on `store/.sync.lock`. Two TUIs launched together would each read-modify-write the same vendor files.
- Before taking the lock, `Sync` asks each CLI for its version under a 10 s deadline (`detectTimeout`). A hanging `--version` would otherwise hold every store edit up.
- Vendors write these files too. Every vendor file goes through `writeVendorFile`.
- `writeVendorFile` refuses to replace a file that changed since it was read. It compares right before the rename (`config.WriteFileAtomicIf`), after the slow fsync.
- `MEMORY.md` goes through the same path.
- On a conflict the pass starts over once. If it conflicts again, it leaves the file to the next sync and adds a Note (`ErrFileChanged`).

## Dry runs

A dry run must report exactly what the real run would write. `TestSyncDryRunReportsRulesTheRealRunWouldPush` checks this for rules.

- A dry run writes nothing.
- A dry run prints `${VAR}` in place of any secret it would inline.
- `mcpDiff` hides secrets in dry-run diffs (see the MCP section).
- A dry run applies the two-way pull to in-memory defs and skills (`syncMCP` and `syncSkillsShared` take them as arguments), so its lines match the real run.

## JSON and TOML writers

- Vendor JSON is read with `decodeJSON` and written with `encodeJSONLike(original, doc)`.
- `encodeJSONLike` keeps the file's own key order and appends new keys sorted.
- Numbers stay `json.Number`, and there is no HTML escaping.
- Reason: OpenCode `permission` maps are last-match-wins. A sorted re-encode could turn a deny into an allow.
- A writer whose entry position carries meaning uses `orderedObject`.
- A hook group that holds the user's own command keeps it. Only swrm's command is moved out.
- Codex TOML strings go through `tomlString`, never `%q`. `\x`, `\a` and `\v` are not TOML escapes.
- A Codex TOML rewrite that would not parse is refused, not written.

An empty vendor file counts as an empty document:

- `decodeJSON` treats a 0-byte or whitespace-only file as `{}`. A CLI that touched its config and left it empty is not a permanent sync error.
- Text after the first JSON value is an error. It is never dropped.
- An OpenCode `opencode.json` with comments or trailing commas fails with one message. swrm will not rewrite it.

## Profile homes as sync targets

A `claude` or `codex` variant with a `Home` launches with `CLAUDE_CONFIG_DIR` or `CODEX_HOME` set. It has its own rules, MCP, skills and hooks, so each home is a sync target.

- `SyncOptions.Homes` (from `variant.SyncHomes`) lists the homes.
- `withProfileHomes` adds one target per home.
- The target is built by the adapter's own `adapter.HomeScoped.ForHome`. Do not copy the path logic.
- A target keeps the CLI's id: manifest entries, `--cli` in hook commands and lock keys all use it.
- A target carries a `claude@work` label for reports.
- A profile of the primary CLI still gets a managed block. Only `SameFile` skips it.
- Antigravity profiles (credentials swapped into `~/.gemini`) and OpenCode profiles (data only) are not targets.

Antigravity profile homes need the shared files:

- An agy profile is a fake `HOME`. On every launch `variant.ensureProfileDotfiles` links the shared `.gemini` config into it.
- Shared config is `variant.AgyShared`: rules, skills, agents, `hooks.json`, `mcp_config.json` and memory.
- It also links `.gitconfig`, `.ssh`, `.zshrc`, `.bashrc`, `.claude`, `.config/gh` and `.config/git`.
- It never replaces a file the profile has of its own.
- The launch sets `SWRM_HOME` to the real store. Without it, `swrm` run inside the session sees an empty store.
- The launch sets `SWRM_USER_HOME` to the real home.

Home resolution:

- Everything swrm resolves under the user's home goes through `config.UserHome()`, never `os.UserHomeDir()`.
- `launch.Env` gives every launch from such a session the real `HOME` back.
- Both rules are needed. Without them, `swrm sync` or a launch in a profile session wrote the real CLIs' config (`.codex/config.toml`, `.claude.json`, OpenCode data) into the profile.
- A session launched before `SWRM_USER_HOME` existed falls back to the OS account's home. It does this only when `HOME` is under the store's `accounts/` and the store lives in that home.
- A test's temp store therefore never resolves to the real one.

Env homes are profiles, not the primary:

- swrm is often run from inside a profile session. That session inherits `CLAUDE_CONFIG_DIR`, `CODEX_HOME` and `XDG_DATA_HOME`.
- An env home under `config.Home()/accounts/`, or listed as a `Home` in `variants.toml` for that CLI (`variant.ProfileHomes`), is a profile.
- `adapter.EnvHome` decides this. It compares cleaned paths. A trailing slash would list every session twice.
- `launch.Env` strips an inherited home unconditionally. A variant with a home sets its own after that.
- An env home never becomes the adapter's primary home. Reason: from such a shell, `swrm sync` would unlink every plugin and rewrite `~/.codex/AGENTS.md`.
- Sessions are always scanned from both the default home and the env home.

Baselines per home:

- The lock is keyed by cli, kind and path. Each home keeps its own baseline, so two-way sync works per home.
- A baseline whose path is no longer a target is dropped.
- Exception: if the variant list cannot be read (`withProfileHomes` reports it), every baseline is kept.
- A `variants.toml` that cannot be read is a Note. The default homes still sync.
- `swrm profile add|copy|edit` with a home syncs when `AutoSync` is on. Guards then exist before the first launch.
- A dangling link where a store skill belongs is replaced. It is not reported as foreign.

Claude profile settings:

- `syncClaudeProfileSettings` (`store/claude_settings.go`) keeps a profile's `settings.json` at parity with the default home.
- Each sync fills in top-level keys the profile lacks. The profile's own values always win.
- Keys in `claudeSettingsLocal` never travel:
  - `env`: a provider preset's base URL.
  - `hooks` and `enabledPlugins`: swrm carries those per target.
  - `disableAllHooks`: it would switch the guard off in every profile.
  - `autoMode`: per-profile trust.
  - Credentials and provider config: `providers`, `advisorModel`, `apiKeyHelper`, `proxyAuthHelper`, `forceLogin*`, `gatewayInternalNetworks`, `inferenceIdpOidc`, `allowNestedModelAccessUnderForceLogin`, and similar.
- Reason for parity: a profile that only got a fixed key list at creation silently lost the statusline, permissions and skill overrides set later.

`swrm profile` launches are covered by the launch rules below.

## Requests and triggers

Every sync is a `syncer.Request`. `one_way` and `adopt` come from the manifest read under the lock.

- `Layout.Sync` adds the caller's `Adopt` on top of the manifest value.
- Options built from an earlier read would miss a setting the user had just changed.
- `Explicit` always runs. It covers `swrm sync`, `--sync`, `doctor --fix`, Manage's `s` and the Sync screen.
- `Auto` runs only with the opt-in (`Layout.AutoSync`).
- Without the opt-in, `Result.Ran` is false. The caller then says the change has not reached the CLIs.
- Every store change ends in an `Auto` sync: mcp, skill, command, agent, policy, `config import`, `install`, a profile home, and Manage's forms, toggles and editor.
- `--no-sync` skips that sync.
- An editor that fails syncs nothing.
- `cmd/swrm` prints every report through `reportSync`, including the lines of a failed pass.

## Launch sync

`syncer.BeforeLaunch` runs before every launch: direct, resume, handoff, `ask` and race. It also runs once when `a2a serve` starts.

- It runs one real pass, never a dry run first. A pass with no output can still move a baseline. Examples: a store skill edited, or a model changed on both sides. A stale baseline reads the next CLI edit as a conflict.
- It is `Auto`, and it ends after 3 s (`launchLimit`), version checks included.
- It prints one line on stderr when something changed or failed. It never stops the launch. Ctrl-C does.
- It runs before `launch.Prepare`, `session.Resume` and `handoff.Run`. An agy profile links only the shared files that exist at that point.
- The TUI runs the same pass in the background. Its pass may have been open for hours, so it is also synced before a tab launch, after the writes in flight (`bgSync.settled`, 3 s), and before an exec after the program exits.
- `swrm hook` never syncs.

Hook command path:

- An `Auto` sync pins the guard hook to the swrm on PATH (`config.InstalledSwrm`).
- An explicit sync pins it to the running binary (`config.SwrmBinary`).
- Reason: a launch from a worktree build would move every CLI's hook to that binary. That would also void Codex's hook trust.

Lock saving: `Lock.Save` writes nothing when nothing changed. Otherwise every launch would rewrite the lock file.

## Manifest and standing notes

- `ParseManifest` refuses an unknown key, and bundle import uses it too. A misspelled `one_way` would otherwise mean two-way sync.
- A manifest that will not load shows as "● sync off: manifest: <err>" in the header.
- `autosync`'s `Errs` and `Notes` reach the Manage screen, the same way a manual sync's do.
- Standing conditions are `Notes`, never `Lines`:
  - Claude project-scope servers (`~/.claude.json` `projects[*].mcpServers`). They are report-only. `doctor` lists them as information, not a warning, because a per-project server is usually deliberate. They are never adopted, because sharing one globally changes where it applies.
  - A missing or empty rules primary.
  - "guard policy not enforced in <clis> (no pre-command hook)".
  - A CLI that will skip swrm's hooks until they are trusted.
- Backup pruning: `pruneBackups` runs at the start of each real pass, before any write. It removes timestamped dirs older than 30 days and always keeps the newest 10. The non-timestamped `antigravity-gemini` backup is never touched.
- `RemoveSkill` and `removeItem` share `backup()`. A unique suffix keeps both backups when two removals happen in one second.

## Models

Models are one value per target. Models are never shared between CLIs.

- `store/models.toml` (kind `models`, files `models*.go`) holds `model` and `effort` for `[claude]`, `["claude@work"]` and so on.
- `ConfigTargets.Models` names each vendor's file and keys. The engine therefore has no per-CLI switch.

Rules for changing model sync:

- `mergeField` settles each field alone, from the CLI, the store and the baseline (the lock's `Items`, with `Source` set to the target's label).
- No baseline and no store value: nothing is recorded.
- No baseline and a store value: the store value is written.
- Both changed: the store's value is kept, with a Note.
- A missing or blank file is a reset. The value is written back.
- A key gone from a file that holds other content is a removal.
- Order per target: `push`, then `syncClaudeProfileSettings`, then `inherited`.
- Reason for the order: an unset profile is filled from the default home in the same pass. Otherwise the next sync reads that fill as an edit.
- A dry run hands the parity step what `push` would have written (`planned`).
- A renamed profile keeps its home. Its baseline stays under the old label, so the store entry moves with it. Without that, the new name reads as a deletion and the CLI loses its model.
- `config.toml` is edited in place by `setTopLevelTOML`. It edits the top level only, before the first table. It refuses the edit unless the parsed result differs in that key alone.
- A `models.toml` that does not parse stops only the models kind. The guard still reaches every CLI.

## Missing store sources

A missing source is unknown, not empty.

- `SourceProblems` reports a source that is missing or a dangling link while the lock holds entries of its kind. The sources are `policy.toml`, `servers.toml`, `models.toml` and the `skills`, `commands` and `agents` dirs.
- Sync errors and leaves that kind alone in every CLI. Doctor fails.
- Reason: a missing file read as "the user has none", which would remove the guard from every CLI.
- `Init` runs before every sync, so it must not recreate such a source.
- Authoring refuses to write one item into such a source (`sourceGone`). The next sync would read all the others as deleted.
- A fresh install has no lock entries, so it has no problems. An existing empty file still means "none".
- `store/plugins` is derived. It is rebuilt each time.

## Store authoring

These commands write through the store types and then the one sync engine:

- `swrm mcp add|edit|remove`
- `swrm skill new|edit|remove`
- `swrm policy add|remove|test`
- The Manage screen's `n`, `e` and `d` keys.

Validation and removal:

- `store.ParseEnvNames` refuses `NAME=value` at parse time. The error says where the value belongs.
- One validator serves both the CLI parser and the TUI form, so they cannot disagree.
- `RemoveSkill` moves the skill into `state/backups/` rather than deleting it. A skill is hand-written work.

Locking: every store mutation runs under the sync lock (`Layout.Locked`, `Layout.EditMCPDefs`).

- A background sync loads the store before its pull and saves after it.
- An unlocked edit in between would be overwritten.
- Load, change and save inside the lock.
- Prompt the user before taking the lock. Never prompt while holding it.

## Two-way sync

Adds, edits and deletions made inside any CLI reach the store. Then every other CLI gets them.

- `Discover` finds what a CLI has and the store does not.
- `Adopt` copies found items into the store on every sync.
- `[sync] one_way = true` turns pulling off. Nothing is pulled, and found items are only reported. Use `--adopt` or Manage's `a` to adopt them.
- Discovery itself is read-only.

`pullBack` (`store/twoway.go`) handles edits and deletions.

- It compares each CLI against a per-item baseline in `materialize.lock.json` (`LockEntry.Items`).
- For MCP, `Seen` is the server as parsed back from the CLI's file after the write. `Def` is the store def it came from.
- For skills, the baseline is the set of owned links.
- The baseline is recorded by reading the written file back with the same reader (`managedMCP` and `ownedSkills`). The write and the read cannot disagree about formats.
- A lock with no `Items` (first run, or an older swrm) detects nothing and only records.

Edits and merges:

- Edits merge field by field (`mergeDef`). Only what changed between `Seen` and now moves.
- Reason: a literal-value target (antigravity, cursor) cannot show env names the shell lacks. A whole-def copy would erase them.
- When the store and a CLI, or two CLIs, change the same server differently, the store wins and a Note says so.
- An edit beats a deletion.
- A pulled edit that leaves no command and no URL is refused. This is the same guard `Discover` applies.

Deletions:

- A deletion in one CLI is held, with a Note, while another CLI still has its own copy. The next sync would adopt that copy again.
- `Holders` does this check. It is `discover` with that one item taken as absent.
- `swrm … remove` names the holders too.
- Removals back up first: `servers.toml`, or `RemoveSkill` into `state/backups/`.

Unknown is not deleted:

- A file or dir that cannot be read is "unknown", never "everything deleted".
- This includes sources. An unreadable `variants.toml` keeps every profile baseline.
- An unreadable plugin list keeps the links the last sync made. `pluginSources` reports it as `unread`.
- In a profile, an unreadable plugin list also keeps the plugin items already there (`heldPlugin`).
- A hand-edited rules block that cannot be backed up is left as it is.
- A pull that cannot be saved skips the MCP and skills forward pass, and their baselines, for that run.
  - Reason: pushing unsaved defs, or baselining them, makes the next sync revert the edit.
  - A skill just deleted would be linked again.
- A missing source (`held`) holds only its own kind.

Renames and copies:

- An owned MCP entry that is in neither the CLI's baseline nor the store is the user's rename or copy.
- A renamed JSON key keeps `_swrm_managed`.
- Such an entry is adopted as an add. Removing it as a store deletion lost the server everywhere.
- If the new name fails `ValidateMCPDef`, the entry stays in its CLI (`holdMCP`) and the old name is kept.

Resets:

- A reset is restored, not propagated.
- `isReset` needs nothing with swrm's mark left in the file. Hand-edited entries count as left.
- It also needs no entry new since the baseline, and no renamed entry.
- A reset is either:
  - nothing swrm-owned left in the file at all, even one item. A reinstalled CLI with one server would otherwise delete it everywhere; or
  - every baselined item still in the store gone at once, with at least two of them.
- A foreign entry that is in the store but not in the baseline means the file was edited. The old name is then a deletion and the new one is adopted.

Baselines:

- A baseline belongs to the file it was read from (`Lock.Baseline(cli, kind, path)`).
- The same CLI under a profile `CLAUDE_CONFIG_DIR` or `CODEX_HOME` holds different items. Those items are not deleted ones.
- Doctor's drift checks look entries up the same way (`Lock.Find(cli, kind, path)`).
- An uninstalled CLI's baseline is dropped, so a reinstall starts by recording.
- The lock is saved after each CLI's write. `ctx` is checked between CLIs. An interrupted sync therefore keeps the baselines already earned.
- A CLI whose MCP write failed keeps its `Seen`. Its baseline `Def` moves to the store value. Otherwise its stale `Def` reads as a store edit, and the store wins everywhere.
- Once `pullBack` saves, every target's MCP baseline `Def` moves to the saved store (`settleDefs`, keeping `Seen`). This happens before any CLI is written.
  - Reason: a sync killed between CLIs would leave later targets with old defs. That reads as a store edit and reverts the next CLI edit.
- The baseline records every entry swrm wrote, plugin servers included (they have no `Def`).
  - Reason: an entry left out of the baseline looks like the user's copy and gets adopted into the store.

Adoption and the store:

- `Adopt` saves servers even if a skill copy fails. It reports only what reached the store.
- `Adopt` copies skills into a temp dir inside the store root, then renames them into place.
- A skill removal that fails in `pullBack` is a Note. It never aborts the pass.

Skill fingerprints:

- The baseline records a fingerprint of the store skill: newest mtime plus total size, without `junkFile`s. A baseline from before that filter still matches.
- A baseline without a fingerprint is presence-only.
- A CLI deleting its link loses to a store edit made since the last sync. The skill is relinked and a Note is added.
- `skillFingerprint` walks through a symlinked store skill to its target.

Discovery skips some entries. These come back as `Adoptable.Skip`, and sync reports them as Notes:

- A disabled entry (`disabled: true` or `enabled: false`).
- An entry holding anything the store cannot reproduce. This is the same test as the take-over rule.
- A skill whose name fails `ValidSkillName`.
- A real skill directory that differs from the store's copy. This is a local edit that is not shared.
- Only a real directory (`Lstat`) identical to the store's copy is converted without asking. A symlinked skill entry is the user's copy elsewhere, so it stays foreign. The dry run judges against what adoption would copy (`extras.adoptedSkills`).

## Foreign entries and collisions

- A foreign entry always beats a swrm-owned one of the same name. Materializing must not overwrite a working config.
- The check includes a name that differs only in case. On APFS, `Deploy.md` is `deploy.md`, so every write checks with `Lstat` first.
- An adopted file keeps its mode.
- A foreign MCP entry is taken over without `--reconcile` only if it holds nothing the store cannot reproduce. Examples are `headers`, `cwd`, or a literal env value. Any of these keeps the entry foreign.
- `--reconcile` is opt-in only: `swrm sync --reconcile`. `--dry-run` previews it.
- The TUI's Sync screen and `doctor --fix` never reconcile.

## Owned entries with unmodelled settings

An owned entry holding a setting swrm cannot model becomes the user's entry.

- Examples: `timeout`, `cwd`, `disabled`, `enabled:false`, a changed `type`, an extra header, or (for reference-style targets) a literal env value or token.
- Such an entry (or a Codex managed-block table) is left byte for byte as it is. This holds even when the store drops that server, in JSON and Codex TOML alike.
- It is kept out of `managedMCP`'s owned set. It is not pulled back while it holds that key.
- Its baseline item stays, `Def` included, so a later edit or deletion is still seen.
- It is reported as a Note on every sync (`jsonHandEdited`, `tomlHandEditedBlocks`).
- Reason: regenerating it wholesale would silently revert the edit.

Codex TOML details:

- Codex (toml_edit) appends a new table after the last one. If the managed block ends `config.toml`, that table lands inside swrm's block.
- Every table in the block outside `mcp_servers.*` is moved verbatim after the end marker, with a Note (`tomlStrayTables`).
- Reason: dropping such a table would lose Codex's hook trust, and the guard would stop running.
- A server table in the block that neither the store nor the baseline knows is moved out the same way (`tomlUnknownTables`). Examples: `codex mcp add` under `one_way`, or a block with no baseline. Two-way sync adopts it first.
- A table outside the block is foreign only when it belongs to the server (`foreignTOMLNames`).
  - The user's `[mcp_servers.x.env]` or `.tools.*` stays where it is.
  - swrm's block keeps `x`.
- When `x` leaves the block, its sub-tables go with it, with a Note.
  - Reason: Codex refuses to start on a sub-table alone (`invalid transport`).

Markers and repairs:

- `codex mcp add|remove` deletes the marker next to the table it edits.
- With exactly one marker left, `repairTOMLBlock` rebuilds the block from that path's baseline. It adds a Note, and doctor offers a sync.
- Without a baseline, the tables are the user's.
- Two markers of one kind, or reversed ones, stay corrupt.
- Every reader of that file goes through `codexConfig`, which repairs first.
- A marker counts only on a line of its own (`findMarker`). Trailing blanks are fine. Text glued to a markdown marker is fine too, because that marker closes itself.
- A managed marker that appears twice is corrupt (`BrokenBlock`, `UpsertBlock`).
  - Reason: a second block in the primary `CLAUDE.md` puts its markers into the canonical rules. Each sync would then grow every other CLI's file by one end marker.
- A rules block that no longer hashes to what swrm last wrote is backed up, with a Note, before it is overwritten.

## Skills keyed by directory

Skills are keyed by physical directory, not by CLI.

- `physicalDir` resolves the deepest existing ancestor, so the key is the same before the directory exists.
- Two CLIs whose skills dirs resolve to one directory are synced once. They get the union of what either enables, and are judged once in `pullBack`.
- swrm's own removal is never a user deletion.
- A `LegacySkillsDirs` entry is unlinked only when no installed CLI materializes into that dir.
- A skill link renamed inside a dir is "unknown". It gets a Note, never a store deletion.
- A store skill may be a symlink to a directory elsewhere. `Skills` stats through it.

## Rules

Rules travel from one primary file outward. They are never merged.

- `[rules] primary` (default `claude`) names the CLI whose instructions file is the canonical rules.
- `PullRules` copies that file into the store. Every other CLI gets a managed block.
- An explicit `primary` that no registered CLI has is a sync error (`RulesSettings.Validate`). No rules are pushed.
  - Reason: with nothing matching, the real primary would get a managed copy of itself.
  - Doctor fails it and skips the per-CLI rules checks.
- A managed block left in the primary's own file is a Note.
- A missing or empty primary is a doctor warning.

Two things make the pull fragile. Both have tests.

- The pull must strip the managed block. Otherwise each sync nests the rules inside themselves.
- Any target that `store.SameFile` says is the primary must be skipped. Reason: `~/.codex/AGENTS.md` and `~/.gemini/AGENTS.md` are often symlinks to `~/.claude/CLAUDE.md`. Writing "to codex" then writes to the primary.

OpenCode's rules target is its native `AGENTS.md`, a managed block. It is skipped when it symlinks to the primary. Pointing `instructions[]` at the store's copy loaded the rules twice.

## Secrets

Never write a secret swrm does not have.

- The store keeps env variable names. Values are read from the shell at sync time.
- If a variable is unset, omit the key. Writing `""` overrides what the CLI would otherwise inherit.
- `keepUnsetEnv` keeps a literal key when the shell lacks its variable. It keeps it only with the same url and the same variable name.
- A remote (url) server's first env name is its bearer token:
  - Claude: `headers.Authorization: "Bearer ${VAR}"`.
  - OpenCode: `"Bearer {env:VAR}"`.
  - Codex: `bearer_token_env_var`.
  - Antigravity and Cursor: the literal value.
- A hand-written entry with any other header stays foreign.
- `mcpDiff` (`diff_redact.go`) hides secrets in every config diff of a dry run. It works by position in the parsed JSON or TOML, before the comparison:
  - env and header literals;
  - secret-named keys, `providers`, secret flags, and url credentials.
  - Reason: a short value or a word like `production` must not be blanked elsewhere. Two different secrets still show as a change.
- `servers.toml` refuses an unknown key. A save would drop it. `ParseMCPDefs` is the one reader, used by sync and bundle import.
- `servers.toml` is backed up before every change.
- Known limit: an SSE transport field is not modelled. Servers are stdio or streamable-http only.

## Vendor target paths

Vendor paths move. Keep the old path in `LegacySkillsDirs`.

- Codex reads user skills from `$HOME/.agents/skills`.
- `$CODEX_HOME/skills` is deprecated, but Codex still loads it. Leaving swrm's links there shows every skill twice.
- Sync removes only swrm-owned links from a legacy dir.

Other target paths:

- Claude's MCP lives in `.claude.json` beside a default `~/.claude`. Inside a `CLAUDE_CONFIG_DIR`, it lives there instead.
- It is derived from `Home` alone. Tests and profiles therefore never reach the real file.

File writes:

- `writeFileAtomic` writes through a symlinked target. It never loosens an existing file's mode.

## Doctor

`doctor` warns about these:

- "not shared" for every skill or MCP server that `Discover` finds.
- A CLI whose `--version` fails. Such a detection is never cached.
- An OpenCode `permission` map that cannot hold the guard.
- Stale command and agent files.
- Unreadable Codex trust.

The summary line is printed by the doctor command in `cmd/swrm/install_cmds.go`. It prints "N warning(s)" instead of "all good" while any warning stands.

## Authored store and rename tests

- `TestSyncDryRunReportsRulesTheRealRunWouldPush` checks that dry runs match real runs for rules.
- A test keeps `AgyShared` equal to `antigravity.ConfigTargets()`.
