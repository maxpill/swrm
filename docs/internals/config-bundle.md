<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Config bundles

A config bundle is `swrm config export` output: the store plus a reference-only snapshot of the vendor CLI configs. The code lives in `internal/configbundle` (`bundle.go`, `apply.go`, `collect.go`, `redact.go`, `redact_mcp.go`), with the shared secret patterns in `internal/redact`. A bundle is shared and downloaded, so the importer treats it as untrusted input.

## Reading a bundle

- `configbundle.Read` rejects absolute paths, unclean paths, paths with `..` segments and duplicate paths.
- It does this before `Apply` joins a path with a directory. Without this check, a bundle could write outside the store.
- `Bundle.Files` holds store content. `Bundle.Vendor` is a separate slice and is never written on import. Keeping it in a separate type makes this a fact of the type, so a refactor cannot drop it with a prefix check.

## Redaction

Redaction is on by default. It is one-way: the redacted value cannot be recovered from the bundle.

- The patterns stay conservative. Nothing is matched on entropy alone.
- A missed key is still caught by reading the file before sharing it. An over-eager match silently corrupts a skill, and the damage shows up much later. So a false match is the worse error.
- A secret-named key must end at a word boundary. `max_tokens` and `tokenizer:` are not secrets.
- A quoted value runs to its closing quote.
- Code-shaped values are left alone: `os.environ[…]`, `Optional[str]` and numbers.
- A quoted value that starts with `$(`, a backtick or `${{` is code. An unquoted value that holds `[`, `(` or `)` is also code.
- Only an exact `${VAR}`, `$VAR` or `{env:VAR}` counts as a placeholder.
- A URL's password in userinfo is redacted when it has 8 or more characters and is not `user:user`.

## Vendor MCP config

- A vendor MCP snapshot that parses as neither JSON nor TOML ships as a placeholder, never raw. An example is `opencode.json` with comments.
- `redact.WalkLiterals` redacts inline credentials in vendor snapshots and in the store's `servers.toml`.
  - In `args`, or in an OpenCode `command` array, the value of a secret-named flag is redacted. This covers `--api-key X` and `--api-key=X`.
  - In a `url`, the values of secret-named query keys are redacted, such as `?key=` and `?tavilyApiKey=`.
  - Env names and `$VAR` or `${VAR}` references are kept.
- Firecrawl's hosted URL puts its key in a path segment. So `fc-` followed by 32 hex digits is a pattern.

Other patterns in `internal/redact`:

- Slack: `xox[abepr]-`, `xapp-` and webhook URLs under `hooks.slack.com/services/`.
- Stripe `[rs]k_live_`, Sentry `sntry[su]_`, Tavily `tvly-`, Hugging Face `hf_` and AWS `AKIA` or `ASIA` keys.

## Refusing placeholders

`Apply` refuses to write any content that contains `REDACTED[`, even under `--force`.

- Forcing means trusting the bundle over what is on disk. It never replaces a working credential with the placeholder text.

## Import

Import is a merge.

- It skips any item that differs, unless `--force` is given.
- It backs up a file before every overwrite.
- It deletes a store skill only with `--prune-skills`.

## Variants and accounts

- A `variants.toml` that has `default = true` on a variant, or a home outside the importing user's, is `skipped-unsafe` unless `--force` is given. One such default would redirect every launch silently.
- The import plan lists each variant's default flag, home and env.
- A legacy `accounts.toml` gets the same review. `variant.ParseAccountsFile` reads it, because `variant.Load` folds it into every load.
- Any `[projects]` binding in either file is `skipped-unsafe` without `--force`. A binding at `[projects."/"]` would apply to every directory.

## Paths and files

- A target that is a symlink must resolve inside the store. `containedTarget` checks this.
- Memory paths are imported only with `config import --memory`. Export needs the same flag.
- `config export -o` and `swrm export` write the file with mode 0600.
- Both refuse to overwrite an existing file unless `-f` is given.
