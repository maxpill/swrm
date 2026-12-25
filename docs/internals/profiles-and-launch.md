<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Profiles and launch

Profiles are stored and changed in `internal/variant`. `internal/launch` builds the environment of each launch. `internal/account` knows who is signed in and what plan is left, and `internal/guard` judges the launch before it runs.

A direct launch, step by step:

```mermaid
flowchart TD
  typed["swrm claude"] --> sync["syncer.BeforeLaunch:<br/>at most 3 s, never stops a launch"]
  sync --> resolve["variant.Resolve, first match wins:<br/>the named profile, the deepest bound folder,<br/>the default, the standard profile"]
  resolve --> failover["account.Failover,<br/>only with a failover list"]
  failover --> env["launch.Env: the shell's environment,<br/>then the profile's, then --env"]
  env --> guards{"guard.CheckAll"}
  guards -- "ok, or a warning" --> run["exec the CLI"]
  guards -- "block" --> stop["stop with an error"]
  resolve -. "no such profile" .-> stop
  env -. "unset $VAR or missing token" .-> stop
```

## Flag parsing

- Parsers with value flags pass their arguments through `splitFlags` first, so `--flag=value` works. It never changes a flag's own value or anything after `--`.
- `-h` after a positional argument is help (`asksHelp`). It is not help after a flag, and not in `policy test`. A flag's value can be `-h` (`--arg -h`).

## Direct launch and environment order

- A direct launch can take `--variant NAME` (`--preset` is an alias) and `--env NAME=VALUE` before the vendor argv. `swrm <cli>@<name>` also names the variant.
- Parse these out first. Then merge, last write wins, before `exec`:
  1. the inherited environment,
  2. the variant environment (home isolation, keychain token, `Env`),
  3. the `--env` overrides.
- A variant whose env cannot be resolved aborts the launch. This covers an unset `$VAR` and a missing keychain token. Launching anyway would silently run on the default provider or account.
- `launch.Prepare` runs resolve, then the failover hook, then env. `launch.Env` does the merge. It also sits behind `account.EnvErr`.
- Both are the only entry points for launch env. Handoff targets, including standard ones, go through `launch.Env`. A new tab unsets what `launch.Env` strips.
- A project binding to a deleted variant is an error. Removing a variant also removes the bindings and failover entries that name it.

## Names: profile and variant

- Users see profiles: `swrm profile`, and the clis tab in Manage.
- In code a profile is a variant (`internal/variant`, `variants.toml`). Nothing mirrors it.
- A provider preset is a variant with only `Env` (`IsPreset`).
- An account is a variant with a `Home` or a `TokenRef`.
- `swrm variant|account|preset` are removed, with no aliases.
- The launch flags `--variant` and `--preset` stay. `--profile` is Codex's own flag.

## Inherited markers

A token from `TokenRef` is exported with `SWRM_TOKEN_ENV` naming its variable. `launch.Env` drops that variable and the marker from an inherited env.

- Without the marker, `swrm claude` run inside a `claude@work` session launched as the work account.
- A token the user exported themselves has no marker, and it is kept.

A variant's `Env` works the same way. `ResolveEnv` exports `SWRM_VARIANT_ENV` naming its keys, and `launch.Env` drops those keys from an inherited env. It never drops `PATH` or `HOME`.

- Without it, every launch inside a `--preset` session ran on that preset's provider.

## Claude accounts and inherited login variables

A claude variant with a `Home` or a `TokenRef` drops `launch.AccountDropped` from the shell's env. The list has two parts:

- the three credentials Claude Code prefers over the account's own login,
- every variable that sends that login elsewhere: `ANTHROPIC_BASE_URL`, `CLAUDE_CODE_USE_BEDROCK|VERTEX|FOUNDRY`, `ANTHROPIC_PROFILE`, and the two federation names.

The variant's own `Env` and `--env` can still set these. The new-tab script unsets the same list.

## Failover

`account.Failover` is the failover hook. The CLI and the TUI's new chat both call it.

- It runs only when the launched account has a `failover` list.
- It asks `UsageFor` about the launched account and each candidate. Each probe is capped at 10 s (`failoverProbeLimit`).
- It returns a note, and the caller prints it.
- Accounts known to have plan left come before accounts whose usage could not be read.
- A probe cut short is never cached. A cached empty answer hid an exhausted account from failover.

## Variant env values

- A variant's `$VAR` references resolve against the launch env being built: `process.MergeEnv(base, overrides)`. They never use `os.Getenv`.
- Reason: a parent preset's value leaked into a child, and `--env` could not supply a referenced variable.
- Values may reference shell variables such as `$QWEN_API_KEY`, so secrets stay in the shell.
- A token is resolved only for a CLI that reads one (`variant.TokenEnv`). `swrm profile token` refuses the rest.
- Keychain `security` calls run with `HOME=config.UserHome()` (`variant.SecurityCommand`).
- Errors never quote an invalid env entry. A pasted key can be in it, and the part before its `=` padding is most of the key. One generic message says what a name may hold.
- Adding a provider never requires Go code.

## variants.toml: parsing and validation

- `variants.toml` refuses unknown keys, as `manifest.toml` and `policy.toml` do. Reason: a misspelled `home` would launch the default login under the account's name.
- `Load` refuses a relative `home` and names the profile.
- Names, env and homes are checked in `Add` and `Edit` (`ValidateName`, `ParseEnvList`, `~` expansion).
- The CLI and the clis tab forms use the same validators.

## variants.toml: writes and locking

- Every mutation goes through `update` (`internal/variant/edit.go`). It loads the store fresh under a flock on `variants.toml.lock`, applies the change, and saves.
- An operation acts on the fresh store, never on the caller's copy. Concurrent swrm processes therefore cannot overwrite each other.
- `Locked` runs a function under the same lock, for writers that bypass `update`.
- `variant.Load` never writes. Doctor and other read paths call it without the lock.

## Legacy files

- A legacy `accounts.toml` and `presets.toml` are folded into memory by `variant.Load`.
- They are saved and renamed `*.migrated` only inside `update` (`internal/variant/edit.go`), under the lock.
- Once renamed, they are never read again. Re-reading them would bring deleted entries back.

## Homes

- Two profiles never share a `Home`, unless one of them has an `Env` of its own. That is how one account is launched in two ways on purpose.
- `Add` never changes the default.
- `Copy` gives the copy its own `Home`. It never shares the source directory.
- In the CLI and TUI, a variant created without `Env` or `Home` gets `DefaultHome` (`~/.config/swrm/accounts/<cli>/<name>`), for CLIs whose config is in a home directory.
- After a rename, the old name is free again. Its default home is not.

## Rename

- `Rename` keeps the home where it is. Claude keys its keychain login by the home path, so a moved home is signed out.
- A stored token is keyed by name. It is stored again under the new name.
- Bindings and failover lists follow the new name.

## Claude profile homes

- Modern Claude Code (2.1.x and later) scopes the macOS keychain login by `CLAUDE_CONFIG_DIR`.
- So a profile with a `Home` never shares a login with the default one. `LoginArgs` is `auth login`.
- `account.LoginCmd` refuses a variant without a home. Its login would replace the default account's.
- A new claude profile home gets each shareable top-level key it lacks from the primary `settings.json`. The primary is the non-profile `CLAUDE_CONFIG_DIR`, or else `~/.claude` (`adapter.EnvHome`, as sync uses it).
- This is `SeedClaudeProfileSettings` → `store.ClaudeSettingsParity`. Sync keeps the settings at parity; see `sync.md`.

## Rotate

- `Rotate` cycles through `standard` and the accounts, in round-robin order.
- It skips provider presets. A preset is another API, not another login.

## Folder bindings

- Bindings and `swrm -` compare folders by `config.RealPathKey`, which resolves symlinks.
- `RealPathKey` reads the disk. Never call it from `Update` or `View`.
- The deepest bound folder wins.

## Antigravity credentials

- `Switch` copies the profile's credentials over `~/.gemini`.
- The first switch backs up the global files under `state/backups/antigravity-gemini/`. Switching to `standard` restores them.
- The backup is built in `antigravity-gemini.partial`. It is renamed into place only after its manifest is written.
- Only a manifest that parses counts. A backup without one is never trusted and never deleted. It is moved to `antigravity-gemini.no-manifest-<ts>`, and a restore from it is an error that names it. swrm 0.2.0 wrote backups with no manifest.
- The credential copy in `Switch` runs inside `update` (`internal/variant/edit.go`), as `Remove` does.

## Antigravity keychain

- agy 1.5 and later keeps its login in the macOS default keychain. The item is `gemini`/`antigravity`.
- A profile `HOME` gets its own `Library/Keychains/swrm.keychain-db` (`ensureProfileKeychain`). Its password is empty, because securityd does not unlock a `login.keychain-db` that way.
- The user's login keychain joins the profile's search list only once the profile holds an agy login.
- Never symlink the real `Library/Keychains` into a profile. Every profile would then share one Google account.

## OpenCode state

- An OpenCode variant sets `XDG_STATE_HOME=<Home>/state` (`variant.OpenCodeStateHome`).
- OpenCode 2 finds its background service through `service.json` there.
- A shared state directory served every profile from one data home. An inherited `XDG_STATE_HOME` is stripped like the other homes.

## Who is signed in

- Sign-in is asked, never guessed. `adapter.AuthProber` runs the CLI's own status command in the launch env. Examples: `claude auth status --json`, `codex login status` (stderr, plus the ID token in `auth.json`), `agy login --status`, and OpenCode 2 `auth list --standalone --format json`.
- `adapter.StatusOutput` caps each run at 10 s.
- An error means nobody could tell. It does not mean signed out.
- `account.LoginFor` returns the error with the last known answer. It caches only real answers.
- Cache files are `cache/auth.json` and `account-usage.json`. They are mode 0600, one entry is written at a time under a lock, and they hold no tokens. Entries older than 30 days are dropped (`cacheKeep`).
- The cache key is the home, token and env, not the name. A rename keeps its readings. A changed home drops them.
- A profile without a home keys on the home its launch env holds. `launch.Env` drops an inherited profile home, so this is never the shell's home.
- A login and a new token both call `account.Forget`.
- Cursor and OpenCode 1.x report "unknown".

## Usage probes

- A usage probe finds binaries with `adapter.FindBinary`: PATH first, then `~/.local/bin`.
- It reads `CODEX_HOME` and `XDG_DATA_HOME` from the launch env.
- A probe that could not ask (`Usage.failed`) returns the last reading. Examples: an env that will not resolve, or `claude -p /usage` that fails or times out. It is never cached.
- Parsers match the exact words the installed CLI prints. Do not guess a status line. The agy signed-out text is the one `agy login --status` prints in agy 1.6 (`internal/adapter/antigravity/auth.go`).

## Twins and warnings

- `account.Twins` finds two profiles on one account and one organization. They share one limit.
- `Status.Warnings` is the one list of problems with a profile. The screen, `profile show` and doctor all read it.

## Codex plan limits

- Codex prints no plan limits. Each `token_count` event carries `rate_limits`, so swrm reads those.
- `account.codexLimits` reads the tail (256 KB) of the newest rollouts of that home. Each reading has its time (`Usage.AsOf`). The UI says how old a reading is when it is over an hour.
- It stops at the first rollout older than 7 days (`longestWindow`), the longest window. It reads that rollout only while no reading is known.
- An idle account reads 0 %, not unknown. This holds even when a session opened since has no `token_count` yet.
- A window past its `resets_at` counts as 0 %.

## Usage shape

- `Usage.Windows` has one shape for Claude and Codex. Failover, the usage guard, Stats and the clis tab all read it.
- `SetFailover` in the CLI and in the screen refuses a CLI that `account.ReportsPlan` does not name.

## TUI target lists

- The New Chat picker and the Handoff picker (`c` key) share one target list. It holds every registered CLI, with its account profiles (for example `antigravity (@work)`). It also holds every resolved preset, as a Claude launch target.
- Preset entries persist as `preset:<name>` and show the plain preset name.
- A keychain token lookup can take 10 s. So presets are resolved in a command fired from `Init` (`newChatTargetsCmd` → `newChatTargetsMsg`). Until that message lands, the picker holds plain per-CLI entries and no presets.
- A target's env is what `launch.Env` adds or changes (`variantEnv`). It is never `variant.ResolveEnv(…, os.Getenv)`.
- `Update` and `View` never read `variants.toml`, the keychain or the shell.
- The `@` key opens the profile picker. Its rows come from the clis tab (`profileList`). Its `3` key opens Manage on that tab (`gotoScreenMsg` plus `manageTabMsg`).
- Loading, switching and rotating run in commands (`variantPickerLoadedMsg`, `variantSwitchedMsg`).
- A new chat preselects the account the startup folder is bound to (`Store.Bound`). That comes before the saved choice.
- A default or bound target that the user did not pick goes through `launch.Prepare` with no name. So it fails over like `swrm claude`. A target the user picked launches exactly that variant.
- A change on the clis tab (`cliChangedMsg`) reloads the targets through `newChatTargetsCmd`. It repoints the new-chat backend only when the switched CLI is the backend's CLI.
- Async results carry a request generation: `costsMsg`, `statsMsg`, `newChatTargetsMsg`, and `manageLoadedMsg` through `manageScreen.load`. A stale result is dropped. Reason: a reload from a mutation could land before an older sync's reload and show the list from before the mutation.
- Handoff falls through to preset targets. A Claude session can continue in a preset that also launches `claude` with the provider's env set. See `handoff.md`.

## Export destination picker

- The `e` key opens a destination picker. It walks a tree that starts in the startup working directory. That directory is captured once in `newSessionsScreenWith`, never `os.Getwd()` in `Update`.
- Shortcuts: `1` `~/Desktop`, `2` `~/Downloads`, `3` `~`, `4` the startup directory.
- `/` types a path, with `~` expansion. `f` edits the filename. `enter` writes the file, and creates a missing destination directory.
- `Update` does no disk I/O. Directory reads run in `pickerLoadCmd` and arrive as `exportPickerDirMsg`.

## Guards

- `Guard.Check(ctx, env)` receives the merged launch env: the output of `launch.Prepare`, or the resume env, or else `os.Environ()`.
- `runGuards` runs after that env is built. So usageguard reads the `CLAUDE_CONFIG_DIR` cache of the account being launched, not the shell's.
- If a usage reading is still stale after the refresh attempt, the guard allows the launch. It does not block on an old 100 %.
- A threshold env the guard cannot use is a Warn in its result. It is never written to stderr, because `Check` also runs inside the TUI's tab launch.
- A launch whose `ANTHROPIC_BASE_URL` points off `anthropic.com` (a provider preset) is not judged by the Claude plan. budgetguard reads its override from the launch env.

## ui.json

- `ui.json` holds the budget.
- A file that does not parse is reported at every launch and at TUI start (`config.ReadUIState`). It is never moved, and never saved over.
- `config.UpdateUIState` is the one locked writer.
