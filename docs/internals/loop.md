<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Loops

`internal/loop` repeats one prompt in several agents. `cmd/swrm/loop_cmd.go` and `internal/tui/loop*.go` are its two front ends. A round is one `delegate.Run` with `adapter.Full` ([tasks](tasks-a2a.md)).

## The process

- `loop.Start` writes the loop down and starts `swrm loop run <id>` in a session of its own (`Setsid`). It returns once that process has written its pid. Nothing restarts it after a reboot; `resume` does.
- `Start` and `Resume` refuse to run inside a task (`delegate.Depth`), so an agent cannot start agents that nobody watches.
- macOS keeps the folder access of a loop whose terminal was closed. This was checked with Terminal.app and a folder on the Desktop.
- One goroutine per agent runs its rounds. A panic in one round fails that round only.
- `loop.json` is what the user wants and `status.json` what is. The process reads `loop.json` again every `changeEvery` (1 s) and acts on the difference: a new prompt or end, agents that were added (`race.Add` makes their worktrees from the same commit), stopped or started again. Nobody else writes `status.json` while the lock is held.
- An agent's `Stop` is a wish that stays until it is taken back. `Starts` is a counter, so a start is acted on once.
- Every change of `loop.json` and the end of the loop take `edit.lock`. A change that comes in the last second is then either acted on or refused, never lost.
- SIGTERM ends the running rounds and is not a failure (`StoppedRound`). SIGUSR1 lets them finish. `Stop` returns when the lock is free.
- `caffeinate -i -s -w <pid>` watches the loop's process, so it ends with it, also after a crash.

## State

Everything is in `state/loop/<id>/`, private to the user, because it holds the prompt and the answers.

| File           | What it holds                                                                     |
| -------------- | --------------------------------------------------------------------------------- |
| `loop.json`    | what was asked for                                                                |
| `status.json`  | what each agent does now, written atomically, at most once a second for tool calls |
| `rounds.jsonl` | every finished round                                                              |
| `live-N.jsonl` | what agent N says and does in its running round, begun anew with each one         |
| `log`          | warnings and errors of the process                                                |
| `lock`         | held while the loop runs                                                          |
| `edit.lock`    | held for one change of `loop.json`                                                |

- The lock says whether a loop runs, never the pid: a pid is reused. `Load` asks for the lock before it reads the status, so a loop that ends in between is never shown as cut off.
- A loop without the lock and without an end is cut off (`Interrupted`).
- A line in `rounds.jsonl` starts with its newline. A line that a crash cut short then spoils only itself.

## Folders

- Two agents or more in a repository get worktrees from `race.Start`, and the loop takes the race's id. So `race show`, `diff`, `pick` and `clean` work on it. `pick` and `clean` refuse while the loop runs (`loop.OfRace`).
- After each round the loop's process measures what the worktree holds (`race.ChangesOf`), so no reader runs git.
- `Remove` deletes a loop that ended with its worktrees and branches. It names agents whose work nobody merged and stops there without `force`, and it refuses while a session is open in one of the folders.
- In a shared folder the loop holds `delegate.LockDir` for its whole life. A round with full access takes no lock of its own, because the agents share the folder on purpose.

## Rounds

- Time is the clock on the wall. Go's timers stand still while the Mac sleeps, so `wait` sleeps at most `tick` and asks again.
- `until` is checked between rounds. A running round is never cut by it.
- The plan is read before each round (`account.UsageFor`), and read fresh after a wait or a failure. Claude Code can take half a minute to answer, so the agent says that it asks. From `planStop` (95%) the agent waits for the reset: a round begun closer to the limit could finish on paid credits. An unknown plan runs.
- A profile the user named is pinned. Only an agent without one falls back to the `failover` list.
- A failed round and a round under `quickRound` (30 s) lengthen the pause, from `pauseFirst` to `pauseMost`. A round that did work resets it.
- A round that failed before its conversation began counts as failed, but not towards `--rounds`.
- With `--same-chat`, two failures in a row give up on the conversation, as does a change of profile.
- The user's text comes first in the prompt, because the first words name the session. The note about the loop follows it.

## The screen

- `loopScreen` reads the state every `loopEvery` (1 s), or every `loopEveryIdle` when the loop on show does not run, in one chain of commands. A read that was replaced is dropped by its `gen`. The dot at the tab has a read of its own in the root, so it works before the screen was ever opened.
- `boardLayout` places the panes from the number of agents and the size of the terminal alone. `View` and the mouse both ask it. A row where nobody works gets less height, and the row of the selected agent always shows.
- A pane draws only the end of `live-N.jsonl` and stops as soon as it is full.
- The rounds keep their selection by round number, so it stays on a round that ends and when new ones come.
- `v` opens the reader of the sessions screen on a `readerTour`: the conversations of one agent, and the screen `esc` goes back to. A conversation too new for the session cache is found by a scan of its CLI.
- Starting and changing go through `bgSync.settled` and `track`: on a settled config, and leaving swrm waits for it. Half a start would leave worktrees behind.
- The form has a row for each profile and sends its name with `Want.Loose`: a profile that a direct launch in that folder would pick anyway keeps its failover.
- One form starts, changes and resumes. In the last two the agents that are there are the least the counts can be, and an end nobody touched stays what it was to the second.
- What could spoil a loop (`Preflight`, `DirWarning`) is read once with the form and shown under it for the agents and the folder chosen.
- A start or a change that fails comes back to the form as it was. A cancelled form keeps its prompt.
- Tests replace `startLoop` and its like. The real one runs the current executable, which in a test is the test itself.
