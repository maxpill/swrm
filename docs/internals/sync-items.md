<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Commands, agents and plugins

Slash commands, subagents and Claude plugins are synced kinds. The code lives in `internal/store` (`sync_items.go`, `items.go`, `items_edit.go`, `render.go`, `plugins.go`) and the per-CLI formats in `internal/adapter`.

## Store form and CLI targets

Commands are stored as `store/commands/<name>.md` and agents as `store/agents/<name>.md`. Both use Claude Code's markdown format.

Each CLI names its formats in `ConfigTargets.Commands` and `ConfigTargets.Agents`:

| CLI | commands | agents |
|---|---|---|
| claude | `<Home>/commands/*.md` | `<Home>/agents/*.md` |
| opencode | `<cfg>/commands/*.md` | `<cfg>/agents/*.md` (`mode: subagent`) |
| codex | none, rendered as a skill (`CommandsAsSkills`) | `<Home>/agents/<n>.toml` (`name`, `description`, `developer_instructions`) |
| agy | none, rendered as a skill (`CommandsAsSkills`) | `<cfg>/agents/<n>/agent.md` (`subagent: true`) |

## Rendering

Renders are pure functions in `store/render.go`, and they are covered by table tests.

- Each render keeps only the frontmatter its CLI reads.
- Claude's `tools` and `model` never leave Claude. Another vendor's tool names would leave the agent with no tools, because an unknown list is empty. An absent list inherits the session's tools.
- A command rendered as a skill gets `disable-model-invocation: true`, so the model cannot run it on its own.
- `yamlString` quotes any `name` or `description` that YAML would read as a bool, null or number.

## Files on disk

Command and agent files are real files, not symlinks. It is not established that every CLI follows a symlinked command or agent file.

- A symlink where a managed file belongs is foreign. It is checked with `Lstat`, never written through. `--reconcile` backs it up and replaces it.
- Only `os.IsNotExist` means a file is absent. Any other stat error is unknown, and swrm never deletes on an unknown error.
- Each file carries a `swrm-managed:` marker. In Markdown it is an HTML comment. In TOML it is a comment on the first line.
- One item that fails to write keeps its old baseline. The other items are still written and recorded.
- `settlePending` reads the `<kind>-pending` lock entry, which is saved before the first write. A file written by a sync that was killed is therefore not treated as a hand edit.
- A store command or agent that cannot be read gives a Note. The CLI copies and their baselines are left unchanged.
- Commands and agents are synced once per physical directory, with the union of the targets that share it.
- A CLI skills, commands or agents directory that is the store's own directory is skipped with a Note. Otherwise every sync would wipe or re-mark the store.

## Hand edits

A managed file whose hash no longer matches its baseline is an edit. It is treated as an edit, not as swrm's output.

- A hand edit that cannot be taken into the store is left alone, with a Note. Its old baseline is kept. Otherwise the next sync would take the edit for swrm's own output.
- `--reconcile` backs up a hand-edited managed file before it overwrites it.

## Editing a managed file

An edit to a managed command or agent goes back to the store in `store/items_edit.go`. The rules match the ones MCP servers follow.

- Only a file whose hash differs from its baseline `Fingerprint` is checked.
- The file is compared with a render that reproduces that fingerprint. A changed render format therefore never looks like an edit.
- `mergeEdit` moves the fields that differ onto the store file. These are the description, the body, and the keys that the render carries. It touches only their lines.
- When the render is the store file itself (Claude), the whole file moves.
- The result must render back to the edited file. If it does not, nothing is taken. This keeps another vendor's `permission` or `model`, a renamed `name`, and any value the CLI never shows as a hand edit.
- If the store also changed (`Source` differs), or two CLIs edited the item differently, the store wins. One Note is written and the edited files stay byte for byte until `--reconcile`.
- An edit beats a deletion, including an edit that could not be taken.
- A file that already says what the store says is not a conflict. This happens when a sync was killed between the store write and the lock save. The baseline moves to the edited file and is saved before any CLI is written. The file is backed up first if its comments or layout would not survive the rewrite.
- A command rendered as a skill is edited in `state/render/skills` itself, through the link. Its baseline is the lock entry `store`/`renders`. An edit there is pulled like any other. An edit that is not pulled stays while the render has nothing new to write. It is backed up before it is rewritten (`syncCommandSkills`).

## Adopting CLI files

Adoption turns a CLI's own file into a store item. It replaces the CLI copy only when that copy is exactly what swrm would write back (`lossless`).

- An agy agent with a tool list, a model or permissions stays as the user wrote it. The other CLIs get the render.
- A managed file under another name than its marker (`markedOrigin`), that is not in the directory's baseline, is the user's rename or copy. `discoverItems` adopts it with the marker removed.
  - Keys that the CLI never showed (`tools`) are taken from the original when the file was not edited. Otherwise they are named in a Note.
  - A rename removes the old name like any deletion. If the new name cannot be shared, the old name is kept, with a Note.
- A managed file under its own name that is not in the baseline is swrm's leftover. The item was removed while the CLI was away. It is never adopted and never deleted.
- Adopting an agent whose restrictions the store form cannot carry names the dropped keys in a Note. These keys are Claude `tools`, OpenCode `permission` and Codex `sandbox_mode`.
- An item adopted from a CLI where it is disabled is shared, but it stays off in that CLI (`respectToggle`).
- Removing an item from the store drops its toggles (`forgetToggles`). The exception is a name that a plugin still ships.
- Pull-back never reads a name the manifest disables as a user deletion.

## Reserved agent names

A CLI's built-in agents are listed in `AgentsSpec.Reserved`.

- OpenCode reserves `build`, `plan`, `compaction`, `title` and `summary`. A `mode: subagent` file with one of these names would replace the built-in agent, for example OpenCode's Plan mode.
- Codex reserves `default`.
- A reserved name is never written to that CLI. A standing Note says so. It is never pulled back as a deletion and never adopted. swrm's old file under that name is removed as its own file.

## Built-in skills

`ConfigTargets.BuiltinSkillsDir` covers the same case for skills. Codex uses `<CODEX_HOME>/skills/.system`.

- A store skill that every CLI on a skills directory already bundles is not linked there.
- swrm's old link to such a skill is removed.
- Pull-back never reads the skill's absence as a deletion.

## Plugins

Claude plugins are a source only. They are never a target.

- `adapter.PluginSource` lists them. The Claude adapter's `Plugins()` returns the user-scope entries of `installed_plugins.json` that are enabled in `settings.json`.
- Each plugin gets one stable link, `store/plugins/<name>`, that points to its current install directory. Everything taken from a plugin points through this link. A plugin update therefore moves one link per sync.
- `${CLAUDE_PLUGIN_ROOT}` is resolved to the link in MCP and hook commands.
- Plugin skills are symlinks, so `${CLAUDE_PLUGIN_ROOT}` inside a skill's own text is left for the CLI to resolve. This is a known limit.
- The same plugin name enabled from two marketplaces shares one root and gives a Note.
- A collision between two plugins, or between a plugin and the store, gives a Note.
- `swrm doctor` warns when a `store/plugins/<name>` link is missing, dangling or behind the installed version.

### Where plugin items go

- A plugin's skills, commands, agents and MCP servers go to every target. The exception is a Claude home that loads the plugin itself.
- Plugin items are never put into the store.
- A baseline item without `Source` is never read as a deletion.
- Precedence: a store item beats a plugin item, and a skill beats a command rendered as a skill. Collisions give a Note.
- A store skill that shadows a plugin skill is a stale copy. It gives a Note and a doctor warning. `--reconcile` removes it, with a backup.

### Plugin hooks

- Plugin hooks go only to CLIs whose `HooksSpec.PluginEvents` lists the event.
  - Claude accepts the events listed in `internal/adapter/claude/claude.go`. Its replies use `hookSpecificOutput`.
  - Codex accepts only `SessionStart`, the one event that was verified.
- The command is prefixed with `CLAUDE_PLUGIN_ROOT=<link>`. swrm uses this prefix to recognise hooks it owns.
- For every other CLI, the hook is reported as not carried, with a Note.

## Toggles

The manifest has three disable lists: `[commands]`, `[agents]` and `[plugins]`.

## Skills pass

The skills pass takes one desired map from `name → link target`. The map holds three kinds of entry:

- store skills,
- plugin skills,
- command renders in `state/render/skills/<n>`.

`ownsLink` accepts a link into any of these three roots.
