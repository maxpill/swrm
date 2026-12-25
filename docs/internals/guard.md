<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Guard

The guard decides whether an agent's shell command runs. The rules live in a policy file, the matcher is in `internal/store/hooks`, and the hook entry point is in `internal/hookruntime`. Each CLI gets the policy in its own form: a hook, a permission map, or native permission rules.

What happens when a CLI with a hook wants to run a command:

```mermaid
flowchart TD
  cli["the CLI is about to run a tool"] -- "JSON on stdin" --> extract{"hooks.ExtractCommand:<br/>is it a shell command?"}
  extract -- "no" --> allow["allow"]
  extract -- "yes" --> policy["read policy.toml"]
  policy --> cands["split, unwrap and mask it<br/>into candidate strings"]
  cands --> deny{"does a deny rule match?"}
  deny -- "yes" --> denied["deny"]
  deny -- "no" --> ask{"does an ask rule match?"}
  ask -- "no" --> allow
  ask -- "yes" --> asked["ask: a question, or a warning<br/>in a CLI that cannot ask"]
  extract -. "unreadable" .-> denied
  policy -. "missing or broken" .-> denied
  asked -. "SWRM_HOOK_STRICT=1" .-> denied
```

A hook that takes longer than 10 s denies as well.

## Rules must be checkable before they are saved

- `Policy.Explain` records every rule considered and why one was skipped.
- `swrm policy test` exits 0, 1 or 2. Exit 2 covers every error, including an unknown `--cli`. Exit 1 means "ask", so a check that did not run must never exit 1.
- `swrm policy test` stops reading its own flags at `--`. It accepts `--cli=NAME` and rejects any other leading flag with exit 2.
- The Manage form runs the rule being written against a test command on every keystroke.

`ExplainFor` answers as the named CLI would act. A CLI with no hook contract runs everything, and the preview says "not enforced". A permission-map CLI (OpenCode) gets only the glob rules that `PermissionEntries` and `AllowEntries` write. A preview uses the rule's first target.

`Evaluate` is the hook hot path. `Explain` must give the same verdict. Both use the same candidate strings and the same matcher. `TestExplainAgreesWithEvaluate` checks this, and `FuzzCandidatesAgreeWithReference` checks the candidate matcher against `referenceEvaluate` in `reference_test.go`, which is the old per-pattern matcher kept as an oracle. A plain `go test` compares them on every command in the package's tests, and fuzzing adds random input.

Two evaluators that can drift let swrm promise one result and enforce another.

## Pattern syntax

- Patterns are globs over the whole string. They are compiled with `(?s)`, so `*` also matches newlines.
- A pattern contains spaces. `rm -rf *` is one glob. The form must not split the patterns field on whitespace, because that produced a bare `*`, which matches every command.
- A trailing ` *` also matches the bare command. `flutter *` matches `flutter`, as OpenCode reads it.
- A glob with no separator (`singleCommand`) is never matched against a whole list or its respellings. It is matched against the top-level pieces (`listPieces`) and against segments only.

## Candidate strings

`commandCandidates` builds the candidate strings for a command once per mode, and every compiled pattern runs over them.

- Deny and ask use the normalized form. Allow uses the raw form.
- The `deep` flag fails closed when nesting passes `maxMatchDepth` (16).
- Re-analysing the command for each pattern is too slow for large heredocs. A large heredoc can exceed the hook timeout, and a hook that times out lets the tool run.

Each rule is also matched against every segment of a compound command. Segments split on newlines, `;`, `&&`, `||` and `|`. Without this, `echo hi && rm -rf /` passes `rm -rf /*`.

A non-shell argv payload, such as `["git","commit","-m","a; b"]`, is joined into one command. Each unsafe element is single-quoted, so the joined text is not split where the program itself would not split it.

A piece the segment walk did not visit is walked as its own command. This covers pieces that hold `$(…)`, a backtick or a pipe. Regex rules and the unwrapping of `bash -c` and `ssh` then reach those pieces. For example, `cd repo && git push origin "$(git branch --show-current)" --force` must match the force-push rule.

- A list's scripts come from its pieces, never from the whole string. Unwrapping `ssh m1 '…' | grep 'shutdown|reboot'` as one string removes the quotes from everything after `ssh`.
- A regex still sees the whole list. It must exclude separators itself, for example with `[^;&|\n]`.
- Input that cannot be parsed counts as one command.

## Word splitting and normalization

`splitWords` ends a word at an unquoted newline. It keeps `$(…)` and backticks inside one word.

Segments also split on a lone `&`, on `$(…)`, on backticks and on parentheses. A `bash -c '…'` wrapper is unwrapped and matched again, recursively.

Deny and ask rules also match a normalized form of every candidate, built by `normalizeCommand`:

- Line continuations are joined and blanks are collapsed.
- Words are split quote-aware. `X="a b" rm` is an assignment followed by a command.
- Leading `VAR=val` assignments are removed.
- Redirections are removed: `>/dev/null`, `2>&1` and `> f`.
- Prefix words are removed (see below).
- Words end at an unquoted `<` or `>`. So `reboot>/dev/null` is the command `reboot`. The fd in `2>&1` is kept.
- A brace expansion in the command word is expanded, so `{reboot,}` matches `reboot`.
- The command word is reduced to the name the shell looks up (`commandName`). Quotes, a leading `\` and the path are dropped. An all-caps word is lowercased, because APFS is case-insensitive: `RM` becomes `rm`. Prose such as `Flutter` stays as it is.

Allow rules match raw forms only. Normalizing them would let `git status*` allow `sudo git status`.

## Prefix words and wrappers

`prefixWords` lists commands that only run another command. They are stripped with their flags, in getopt style.

- Examples: `sudo`, `env`, `command`, `time`, `nohup`, `exec`, `xargs`, `timeout`, `gtimeout`, `setsid`, `stdbuf`, `ionice`, `chrt`, `flock`, `caffeinate`, `busybox`, `unbuffer`, `fakeroot`, `taskset`.
- More: `chroot`, `nsenter`, `unshare`, `runuser`, `systemd-run`, `run0`, `pkexec`, `setpriv`, `sandbox-exec`, `strace`, `parallel`, `proxychains`, `torsocks`, `eatmydata`, `xvfb-run`.
- `ssh HOST '…'` is also a prefix. The remote script is matched.
- Flags are removed whether bundled (`-Eu root`), attached (`-uroot`), long (`--user root`, `--user=root`) or ended by `--`.
- Positional arguments are removed too, for example `timeout 5`.
- An optional-argument option never takes the next word. `xargs` `-i` and `--replace` are the examples. `xargs` accepts both GNU and BSD flags.
- `arch` takes whole-word options `-arch NAME`, `-d` and `-e`.
- A quoted `"A=1"` after a prefix word is an assignment, because `env` and `sudo` see it unquoted.

Runners run a tool only after a subcommand. They are described by `prefixWord.sub`:

- `uv run` and `uv tool run`, `poetry|pdm|hatch|pipx run`, `npm exec`, `pnpm|yarn dlx|exec`, `op run`, `dotenvx run`, `direnv exec DIR`.
- `mise exec|x [tools] -- CMD` is described by `prefixWord.dashed`.
- `uvx`, `npx`, `bunx` and `dotenv` are runners on their own.
- `uv pip install` is not a runner.
- `fvm exec` is not a prefix. `fvm exec flutter` is the compliant form, so the matcher does not strip it.

Other prefixes: `noglob`, `nocorrect`, `-`, `repeat N`, `coproc`, `function NAME {`, `then`, `do`, `if`, `{` and `!`.

Git global options before the subcommand are dropped. `git -C dir push -f` is read as `git push -f`. The walk stops at `-c`, because a `-c` config can change what runs. Deny and ask also get a form without the `-c K=V` pairs (`gitWithoutConfig`).

Wrapper unwrapping covers:

- `eval …`, `bash <<< '…'`, `bash -c '…' arg…`, `bash -c -- '…'` and `$'…'` scripts.
- `trap '…'`, and `source` or `.` with `<<<`.
- `arch`, `watch`, `script`, `su -c`, `env -S`, `flock … -c`, `find -exec/-execdir/-ok`, and `fd -x/-X`.
- The shell names are listed once in `shellNames`.
- What `echo` or `printf` print into `| sh`, or into `| xargs sh -c`, is treated as a script.

`command -v` and `command -V` only look a name up. They stop the unwrapping, so `command -v flutter` is not a flutter run.

## Recursion limit

Nested wrappers can nest without limit, for example `eval eval … rm`. Past `maxMatchDepth`, the walk stops. For deny and ask rules this is a match, so the guard fails closed. The walk handles each string once per depth. Without that bound, chained launchers cost 2^n work.

## Masking and split points

`maskLiterals(cmd)` returns a copy of the command with the same length. The copy blanks these spans:

- Single-quoted spans.
- The plain text of double-quoted spans. Their `$(…)`, backticks and `${…}` stay.
- Heredoc bodies. A quoted delimiter always blanks the body. An unquoted delimiter blanks it only when the body has no `$` and no backtick.

Blanking only happens under an inert owner. An inert owner is one of these commands:

- `cat`, `tee`, `echo`, `printf`, `grep`, `rg` (without `--pre`), `pgrep`, `pkill`, `sed` (GNU `e` is an interpreter, so it is not inert) and `jq`.
- `git commit|commit-tree|tag|stash|merge|notes`, but not `git -c …`.
- `gh` and `glab pr|issue|release|discussion|gist`, but not `gh api` or `alias`.
- Quoted literals of `git log` and `git grep`, but not with `-O` or `--open-files-in-pager`.
- Heredocs of `python`, `node`, `ruby` and `perl`.

Shell comments are blanked too, except where zsh could read `#` as a glob.

Matching always runs on the original text. An unterminated quote or heredoc masks nothing.

`${…}` is skipped with its nesting (`skipBraces`). `$((…))` is skipped within 512 bytes. A `${X:-$(cmd)}` therefore does not make the rest of the command unreadable.

A quoted command word that holds a separator owns no heredoc. In `ssh host 'cat > x && bash x'`, the `>` and `&&` are inside the quoted word.

The owner is a command's name and first argument. It is cached per simple command once both words are complete. At most `maxOwnerTries` prefixes are normalized per command. Recomputing the owner at every quote is quadratic, and a long run of quoted paths then times out the hook.

Deny and ask also match a fully unquoted form. This catches `gh repo "delete"`, `$IFS`, and `$'\x..'`.

## Hook runtime fails closed

Only exit code 2 blocks a tool in the CLIs that use exit codes. Claude Code hides the stderr of an exit-0 hook and runs the tool on any other non-zero exit. So the runtime denies with exit 2 on every failure:

- A policy file that will not load. This includes an unknown key. `[[rules]]` instead of `[[rule]]` loaded as an empty policy, and `match_typ` turned a deny regex into a glob. Both silently allowed everything. `hooks.Parse` is the only reader, and `Load` and bundle import both use it.
- A payload that will not parse.
- An unknown CLI, bad usage, or a missing policy file.

A hook that is still running after about 10 seconds is a failure deny. `hookDeadline` sets this limit. The vendor kills a hook at 15 seconds, the wrapper included, and then runs the tool.

The rendering is in `hookruntime.Render`. It is pure and table-tested. Keep it pure.

- `Render` denies with a `decision: deny` JSON on stdout for Antigravity. Its contract is `HooksJSON`.
- `ask` is native only where the CLI honours `hookSpecificOutput.permissionDecision`. This is `HooksSpec.AskJSON`. Claude sets it. Codex 0.159 rejects it.
- Where `AskJSON` is not set, `ask` is a warning. With `SWRM_HOOK_STRICT=1`, `ask` is a deny instead.

## The generated hook command

The hook command is:

```
[ -x BIN ] || exit 2; BIN hook exec … || exit 2
```

- The `[ -x BIN ]` check is needed because only exit 2 blocks. A missing binary (127), one that will not start (126) or a killed one (137) would let the tool run.
- `doctor` warns when the pinned binary is missing or not executable. It reads the path from `store.PinnedHookBinary`.
- The command pins `--policy <abs path>`. The hook runs inside the vendor's environment, where a profile's `$HOME` resolves to a different store.
- The hook exists only while rules exist. So a missing policy file at that path is a misresolution. It is never the same as "no policy".

Claude's PreToolUse matcher is `Bash|Monitor`. The `Monitor` tool also runs `tool_input.command`. An entry that matches `Bash` alone is regenerated.

`entryMatches` accepts only what swrm writes. Any other key, `async` set to true, `if`, another `type`, or a `timeout` under 15 makes the entry get regenerated. A raised `timeout`, `statusMessage` and `additionalContextLimit` are kept.

`SyncHooks` writes these entries. `doctor` warns in these cases:

- The `SyncHooks` dry run reports a change. For example, a matcher left at `Bash` let Monitor run unguarded.
- `disableAllHooks` is set in any Claude home.
- `disableAllHooks` or `allowManagedHooksOnly` is set in managed settings.

In each case the guard silently does not run.

Codex's `apply_patch` sends the patch text as `tool_input.command`. `ExtractCommand` skips that tool name, so the patch is not parsed as a shell command. A renamed shell tool is still judged. Codex's code-mode `exec` tool also reaches the hook; this was checked on Codex 0.179.0.

## Known gaps

The guard catches accidents, not deliberate obfuscation. These are not covered:

- `eval "$(…)"`.
- Process substitution.
- Multi-stage pipes into a shell.
- Variable and alias indirection.
- Interpreters, such as `python -c`.
- Task runners, such as `make` and `npm run`.
- `git -c alias.x='!cmd'`.

## OpenCode uses its permission map

OpenCode has no hook. Its guard is the `permission` map in `opencode.json`. `HooksPermissionMap` makes sync write the policy's glob deny and ask rules into `permission.bash`. Sync writes them in one run at the end.

- `Policy.PermissionEntries` lists the rules. Asks come before denies. A regex is reported as a Note, because the map cannot carry it.
- The map is last-match-wins, so order matters.
- Allow globs (`AllowEntries`) go right after a leading `*`, before every user entry. This way they lift nothing else.
- An allow the user already has stays the user's.
- Nothing is written when a deny or ask regex applies to OpenCode. The map would not enforce it, and an allow could cover it. Nothing is written either when the user's default for the shell is `deny`.

Ownership is decided by the lock baseline (kind `hooks`, pattern to action in `Fingerprint`):

- An entry that still holds what swrm wrote is swrm's.
- An entry that exactly matches what swrm would write is taken over, even if it was copied by hand.
- Anything else is the user's. It wins a conflict and gets a Note, and swrm never touches it.

A string `bash` value becomes `{"*": value, …}`. A run the user appended after is moved back to the end.

`doctor` runs the same function as a dry run.

Not modelled:

- Per-agent `agent.<x>.permission`.

OpenCode 2 may read a top-level `permissions` list before `permission.bash`. When it does, the guard can be lifted. Sync writes a Note and `doctor` warns (`PermissionMapResult.Shadowed`). swrm does not write the 2.x format.

OpenCode flattens `permission` in document order. This was checked on 2.5.1 with `debug config --standalone`, where `bash` becomes `shell`. A later sibling key that matches the shell tool (`*`, `shell` or `sh*`) beats the run. So does any such key in `opencode.jsonc`, which is read after `opencode.json`. Both cases are reported as `Shadowed`. swrm never reorders the user's keys. A later key that is stricter does not shadow the run.

## Native permission rules per CLI

The policy is also written as each CLI's own permission rules. These rules are a second layer, for when the hook does not run.

- `ConfigTargets.Permissions` names the file and format for each CLI.
- `hooks.NativePattern` translates one pattern, or says why only the hook can carry it. It is pure and table-tested.
- `Layout.SyncPermissions` writes the rules. It lives in `internal/store/permissions.go`.

Claude, and Claude profiles:

- Rules go under `permissions.deny|ask|allow` as `Bash(<glob>)`.
- A glob that Claude reads differently is refused. Claude reads `:*`, `name:`, `?`, parentheses, shell operators, and a wrapper or an assignment at the start.
- `git push * -f *` also gets its bare form. Claude's trailing ` *` covers the bare command only when it is the only wildcard.

Codex, and Codex profiles:

- Rules go in `rules/swrm.rules`. This file is swrm's own, identified by its marker. swrm never writes `default.rules`.
- Only plain words with an optional ` *` are allowed.
- No allow rules. Codex runs an allowed command outside its sandbox.
- No rule may name a shell. That would match every script Codex cannot split.

agy:

- Rules are `command(<words>)` in `antigravity-cli/settings.json`.
- agy matches by word prefix, so an exact allow is refused.
- An exact deny or ask covers longer commands too. A Note says so.

A pattern that matches every command is never written. As a deny it would take the shell away.

Ownership comes only from the lock baseline (kind `permissions`, entry to decision):

- An entry the user already had is neither duplicated nor owned.
- An entry swrm wrote and the user later deleted comes back, with a Note.
- Nothing is ever pulled from the CLI into the store.

The baseline is saved before the write. A killed sync then never leaves swrm's rules looking like the user's.

`ForgetBaselines` keeps the `permissions` and `hooks` baselines while a CLI or profile is away. Without this, a withdrawn allow would stay for good.

An empty `permissions` object counts as absent.

The step runs after profile settings parity. Parity neither copies swrm's own rules into a profile nor counts them as the profile's permissions.

A missing `policy.toml` holds the `permissions` kind together with `hooks`.

`policy test` and the `permissions` row of `doctor` say which layer carries a rule.

The formats come from the vendors' docs. `codex execpolicy check` accepts the file.

## Codex runs only trusted hooks

Codex skips a hook unless its `config.toml` has `[hooks.state."<hooks.json>:<event>:<group>:<handler>"]` with the hash of that handler. The key is set through `HooksSpec.TrustConfig`. The trust code is in `internal/store/hooks_trust.go`.

- The hash is sha256 over key-sorted compact JSON of `{event_name, matcher?, hooks: [handler]}`. The handler is normalized with its effective timeout, which defaults to 600 seconds.
- The recipe matches the records that Codex 0.174 wrote.

swrm never writes trust. Writing it would bypass a vendor security control.

`doctor` and sync report an owned hook that is not trusted. That is a guard that silently does not run.
