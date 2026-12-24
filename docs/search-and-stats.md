# Search and stats

## Search

Press `/` in the session list, or use the shell:

```sh
swrm search "rate limiter cli:codex after:7d"
```

Free text looks at titles, projects, tags and everything that was said. Accents do not matter: `usun` finds `usuń`.

| Filter                   | Example                                                |
| ------------------------ | ------------------------------------------------------ |
| `cli:`                   | `cli:claude`                                           |
| `project:`               | `project:api`, the name of the folder                  |
| `path:`                  | `path:work/clients`, any part of the path              |
| `branch:`                | `branch:main`                                          |
| `model:`                 | `model:opus`                                           |
| `after:` and `before:`   | `after:7d`, `before:2026-08-01`, `after:yesterday`     |

Different filters must all match. The same filter given twice means either one. An unknown prefix is plain text, so you can search for a URL.

`enter` on a result opens the conversation at the match. `--limit N`, `--json` and `--reindex` work in the shell. The index is in `~/.config/swrm/cache` and only reads what changed.

## Stats

`swrm stats` adds up tokens and cost from the files each CLI keeps on your machine. It needs no API key.

```sh
swrm stats --week
swrm stats --month --json
```

Prices come from the public [LiteLLM](https://github.com/BerriAI/litellm) table. swrm downloads it at most once a day, and `--refresh-prices` does it now. With `SWRM_OFFLINE=1` it uses built-in prices. A `~` marks an estimate for a model that the table does not know.

The numbers are what the usage would cost at API prices. On a subscription you do not pay them.

## A monthly budget

Set an amount in dollars in `~/.config/swrm/ui.json`:

```json
{ "monthlyBudgetUsd": 200 }
```

From 80% on, swrm warns you at each launch. Above the budget it stops the launch. `SWRM_NO_BUDGET=1` lets one through.
