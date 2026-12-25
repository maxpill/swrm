<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Configuration

## Files

Everything swrm owns is in one folder: `~/.config/swrm`, or `$SWRM_HOME`, or `$XDG_CONFIG_HOME/swrm`.

| Path                     | What it holds                                                             |
| ------------------------ | ------------------------------------------------------------------------- |
| `store/`                 | your shared config ([sync](sync.md))                                      |
| `store/manifest.toml`    | what is switched off, and how sync behaves                                |
| `variants.toml`          | [profiles](profiles.md), their defaults and folder bindings               |
| `accounts/`              | the config folders of account profiles, with their logins                 |
| `ui.json`                | small preferences and the [monthly budget](search-and-stats.md)           |
| `state/`                 | what the last sync wrote, backups, race and loop records, the A2A token   |
| `cache/`                 | session list, search index, usage and prices; safe to delete, except `usage.gob` |
| `trash/`                 | sessions you trashed                                                      |
| `handoff/`               | transcripts written for a [handoff](handoff.md), kept for 30 days         |
| `race/`                  | the worktrees of [races](race-and-blame.md) and [loops](loop.md)          |

`cache/usage.gob` keeps the cost of conversations that a CLI has deleted since. That history cannot be rebuilt.

### manifest.toml

```toml
[skills]
disabled = ["draft-notes", "codex:review"]   # everywhere, or in one CLI
# the same key works under [mcp], [commands], [agents] and [plugins]

[sync]
auto = true        # sync before launches and after changes
one_way = false    # true: never take changes from the CLIs

[rules]
primary = "claude" # whose instructions file is the source for the others
```

A key that swrm does not know is an error, so a typo cannot pass unnoticed.

## Environment variables

| Variable                    | Effect                                                              |
| --------------------------- | ------------------------------------------------------------------- |
| `SWRM_HOME`                 | another folder instead of `~/.config/swrm`                          |
| `SWRM_OFFLINE=1`            | no network requests by swrm itself; prices come from a built-in table |
| `SWRM_NO_BUDGET=1`          | launch even though the monthly budget is spent                      |
| `SWRM_HOOK_STRICT=1`        | an `ask` rule denies in a CLI that cannot ask                       |
| `SWRM_NO_DETECT_CACHE=1`    | check the version of every CLI again                                |
| `SWRM_A2A_TOKEN`            | the token for `swrm a2a serve` and for asking a remote agent        |
| `SWRM_INSTALL_DIR`, `SWRM_VERSION` | read by `install.sh`: where to install, and which release    |

`SWRM_HOME` moves only swrm's own files. A sync still writes to the CLIs in your real home folder.

## A shell alias and completion

```sh
swrm alias                 # adds `s`; swrm alias <name> picks another
swrm completion zsh        # also bash and fish
```

## Moving to another machine

```sh
swrm config export -o swrm.json
swrm config import swrm.json --dry-run
swrm config import swrm.json
```

The bundle holds the store and your profiles, without logins. Values that look like secrets are replaced, but read the file before you share it. An import merges: it leaves your own version of an item alone unless you add `--force`. Personal memory is included only with `--memory`.

`--gist`, or `--repo owner/name --path file`, uploads the bundle with the GitHub CLI.

## Updating and removing

`swrm self-update` installs the latest release after checking its checksum. An swrm from uv, pipx or Homebrew is updated by that manager instead, and `self-update` prints the command. `swrm update --all` updates the vendor CLIs.

To remove swrm, first take its guard hook out of the CLIs, because the hook denies every command once the binary is gone:

```sh
swrm policy list                    # then `swrm policy remove <id>` for each rule
swrm sync
swrm alias --remove
rm "$(command -v swrm)"             # or uninstall it with the package manager you used
```

Skills and commands that swrm shared are links or copies from `~/.config/swrm`. Keep that folder, or copy what you need out of it, before you delete it.
