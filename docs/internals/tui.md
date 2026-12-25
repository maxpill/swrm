<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Terminal UI

The `internal/tui` package is the swrm terminal UI. A root model owns the terminal, the theme and the global keys. Screens draw their own bodies. This page covers the update loop, background writes, the transcript reader and preview, search, forms and the clis tab.

## No blocking I/O in Update or View

Rule: no synchronous I/O in `Update` or `View`. The package comment in `internal/tui/tui.go` states it. Every refresh is a `tea.Cmd` that resolves to a typed message.

Terminal queries count as I/O. `lipgloss.HasDarkBackground()` reads the background colour from stdin. Called from `Update`, it deadlocks against bubbletea's input reader. The UI then enters the alt screen and paints nothing, with no error. Probe the terminal in `NewTheme()`, before the program starts.

Other rules that follow from this:

- Opening an authoring form reads the store in a `tea.Cmd`. The form is built when its typed message arrives in `Update`.
- The policy form's live preview uses an in-memory policy snapshot. The snapshot is loaded when the screen opens. The file is never read per keystroke.
- `openEditorCmd` builds its `exec.Command` inside the Cmd. The command resolves the binary with `LookPath`, which is disk I/O.

## Program start and exit

`tui.Run` uses `tea.WithFPS(120)`. The first frame waits for a renderer tick, so a higher frame rate shortens the time to first paint.

`Run` waits for in-flight vendor writes after the program exits. It does this before the guard check and before exec. Exiting or exec-ing under a running sync kills it mid-write. That leaves half-written `.swrm-*` temp files and half-recorded baselines.

## Background writes (bgSync)

`bgSync` (`internal/tui/bgsync.go`) counts vendor writes in flight. A nil `bgSync` tracks nothing.

Grace periods:

- `syncGrace` (5 s): how long `Run` waits for the startup sync.
- `userGrace` (60 s): how long `Run` waits when a write the user started is in flight. Examples are a Manage sync or a Sync-screen apply.
- `launchGrace` (3 s): how long a launch into a new tab waits for the startup sync.
- `stopGrace` (2 s): how long a startup sync gets to stop after its grace has ended.

`Run` prints "finishing sync" only when it has to block.

A write the user starts goes through `bgSync.track`. It ends by `syncLimit` (2 min), so a held lock cannot hang it. Nothing new starts once `Run` is leaving.

The startup sync runs on `bgSync.context()`. That context is cancelled only when its grace is over. The sync then stops between two CLIs. Cancelling it at once would starve it on every quick launch.

`Layout.Sync` (`internal/store/sync.go`) returns right after a cancelled detection. A cut-short detection reads every CLI as uninstalled, so the sync must not go on to write.

## Frame and clipping

Root `View` cuts the body at `Frame.Height`. The terminal keeps the last rows of a frame. An overflowing body would push the header off the top.

- A screen that can outgrow its frame pages with `scroller` (`components.go`). Its heading stays in place (Stats, Sync plan and report).
- The mouse wheel goes through `wheelStep` and `scroller.by`.
- Root `View` ends an over-wide line with `…` (`clipLines`). bubbletea cuts such lines without a mark.
- Text that must be read in full goes through `wrapped`.

## Reader cursor and scrolling

The reader's message cursor is the message on screen. Every scroll (keys or wheel) runs `syncCursor`:

- top goes to the first message,
- bottom goes to the last message,
- otherwise the cursor goes to the message a third of the way down.

A search jump sets the cursor from the match line (`msgAt`). The status line, `[`/`]`, the rail and fork-at-cursor all read the cursor. Keep it in step with the screen, or `f` forks a message the user is not looking at.

Find keys:

- `esc` clears a find typed in the reader before the reader closes.
- The word a search hit opened on (`readerTerm`, the longest indexed term) goes with the reader at once.
- `n`/`N` step through matches from the screen.
- `e` opens the export picker (`sessions_export_picker.go`). The picker takes keys, wheel and view ahead of the reader.

Fork question:

- The fork question keeps the `Anchor` from when `f` was pressed.
- The wheel and a reload move the cursor, not the question.
- A fork failure is a note. It is never stored in `r.err`. `err` replaces the transcript, so a failed reload is also shown as a note.
- A fork tab gets the resume env verbatim (`session.Resume`, `account.ResumeEnv`). Merging `os.Environ()` back in restores `CODEX_HOME` and `CLAUDE_CONFIG_DIR`. `ResumeEnv` drops those for a default-home session.

Geometry and loads:

- Geometry (viewport, rail, text width) is set by `layout()` in `Update`. `view` never changes it.
- A step, a reload or a close cancels the load it leaves behind (`startReaderLoad`).
- Loads and renders carry the open's `gen`. A render also carries `seq` and the width. Any other result is dropped.

Position on render:

- Only the first render of an open jumps to a match.
- Later renders (`t`, `space`, `m`, `b`, resize, `r`) go through `adopt`. It keeps a line on its screen row (`hold`): the start of the cursor message, or the top line once that has scrolled off.
- `enter` in find, `m`, `b` and a resize hold the match when it is on screen.
- A `spot` (message or call, letters above it, text) finds the line again. The current match stays the same one.
- A reload (`r`) finds the message again by `Anchor`. It follows the new end only when the user was at the bottom.
- Replies whose text did not change keep their rendered body (`carryBodies`).

Following a live session:

- `followCmd` stats the session file every 2 s (`followEvery`). Each command is chained by the reader's identity, so closing the reader ends the chain.
- If the user is at the end, the reader reloads. Otherwise it only shows "new turns · r".
- A session without a file of its own, or over 16 MB (`prefetchMaxBytes`), is not followed.

Control characters:

- Message text and tool output go through `adapter.StripControls` in `readerLoadCmd`. A recorded OSC 52 or cursor move must never reach the terminal.
- The preview pane, search snippets, the handoff pager and the export picker strip control characters too.
- File, tool and speaker names are stripped as well. Title, model, branch and cwd go through `onOneLine` where they are printed.

## Transcript layout

`renderTranscript` (`internal/tui/transcript.go`) is one pure function. It returns:

- the styled lines,
- the folded text that find searches (`plain`, blank on chrome lines),
- where each message and exchange starts,
- the rendered bodies.

Rules for changing it:

- Everything the agent did stays on the page. Fold only long output, and name the line count and the key that opens it. Do not hide tool work behind a "steps" summary, because the transcript must stay browsable.
- Two columns: a mark and the text. The mark is `❯` for you, `│` for the rest of your prompt, and `●` for the agent. Column 0 holds the cursor `▎`. Raw and markdown text line up on the same columns.
- An exchange is one prompt and everything up to the next (`splitExchanges`). The prompt is its heading. Its time, duration and `+/−` sit at the right edge of the prompt's first line. There are no rules between blocks.
- A new day gets a grey heading. A speaker name shows only when more than one model answers.
- `<pasted_content>` tags become a grey `[pasted]` line.

Calls (`internal/tui/toollog.go`):

- A call is one line: a verb from `toolVerbs`, what it was for, and `+/−` or `✗` at the right edge. A tool not in the map uses its own name.
- Under the line: the diff, the command, the last lines of a failure, questions with the answers (`ToolCall.Questions`), and a plan as markdown (`ToolCall.Plan`).
- Plain output shows only once the call is opened.
- The line limits are the arrays at the top of `toollog.go`. They are indexed by how far a call is opened.

Message positions:

- `Message.Before` is how many of the turn's tool calls ran before its text.
- So `msgLine` (where the turn starts) and `textLine` (where it speaks) can differ. The reader and the preview pane land on `textLine`.

Detail levels (`detail`, key `t`):

- normal shows the layout above, with prompts cut at 12 lines,
- full has no limits,
- brief keeps the prompts and the last reply over a count.

Opening and folding:

- `space` opens the cursor message in steps. `open` is the level per message, and `cut` says more is hidden. A further `space` folds it.
- In brief, `space` opens the whole exchange, prompt included. A cut call there names no key, because `space` would fold the exchange.
- A click opens or folds one call (`openCalls`, found through `calls`).
- `hold` keeps the message start, or the top line, on its screen row. A clicked call stays under the mouse.
- `msgLine` has an entry for every message at every level. A message that brief hides shares the count line, and `[`/`]` skip it.

Find on folded text:

- `reveal` (the query) unfolds whatever holds a match: prompt, command, diff, output, error, plan, clipped label or exchange.
- Output under its own diff, plan or answer shows only when nothing else in the call matches.
- `plain` has no quote or code bars, so a phrase that wraps inside one is still found.
- While the user types, find searches only the text on the page. `enter` lays the page out again with the folded text. `esc` restores the offset, the cursor and the previous query.

Caching and overlays:

- Bodies are cached by width and raw form (`transcript.bodies`). So `t`, `space` and find never render markdown again.
- `renderBodies` splits a long session between workers.
- `window()` adds the cursor mark and inks matches on the visible lines only, through `styledCells`. A cursor move costs one screenful, whatever the transcript size.
- The rail, the sticky prompt and the scrollbar (a thumb and a dot per match, no track) come from the same state.
- The reader's `header` (title, sticky prompt, find box or fork question) replaces the root's tabs through the optional `headed` interface. So `view` draws the body alone.
- `?` in the reader sends `readerHelpMsg`. The root opens help with the reader's keys first.

View choices (`readerPrefs`: raw, detail, rail) belong to the sessions screen, not to one open reader. `J`/`K` open the next or previous session with the same choices.

Another screen opens the reader with `openChatMsg` (`reader_tour.go`). Its `readerTour` replaces the session list for `J`/`K`, and `esc` goes back to that screen. Any other way into the reader drops the tour.

## Markdown

`markdown.go` (`internal/tui/markdown.go`) is swrm's own renderer. It runs on goldmark's parser.

- Line breaks the model wrote are kept. Only lines an editor wrapped are joined (source line ≥ `wrappedSource`, 60).
- List items get spacing only where the source has it.
- Strikethrough is off (`markdownParser`). `~5 to ~10` must not be struck through.
- A table too wide for its column becomes `header: value` records.
- A link definition that no link uses is shown as written. For example `[Result]: passed` stays text.
- Cells past the header count join the last column.
- A panic in `renderReply` falls back to `wrapPlain`.
- A code block that names no language stays plain. Guessing the language would try every lexer.

Lexers:

- `internal/chromalexers` is a copy of chroma v2.20.0's `lexers`. Its registry is built on first use. Upstream builds it at init, which adds milliseconds to every hook call.
- Jungle is left out, because its lexer never finishes.
- Only the test of that package may import `chroma/v2/lexers`.

Wrapping and width:

- Prose is wrapped by `flow` (`styled.go`). It hangs list items and closes and reopens styles at every line end, because the rail and the scrollbar sit beside each line.
- `FuzzFlow` and `FuzzRenderMarkdown` check that no line is too wide.
- Never put `\n` into a lipgloss `Render` call. lipgloss pads the block to a rectangle, and the next line then starts inside that padding. `paint` renders line by line instead.

## Selected rows and colours

A selected row is one style over plain text.

- `Theme.Highlight` is a background bar. A background does not survive the reset that ends a nested style. The rest of the line would lose it, and the bar would come out patchy.
- Row renderers take their styles from `Theme.Ink(selected)`. When the row is selected it returns zero-value styles, and the bar colours the finished line.
- Using `t.Dim` directly inside a row hides this bug from the golden files, because the test profile emits no colour.

Greys must stay legible on a tinted background. `TestThemeGreysReadOnATintedBackground` checks both themes.

Accent, warn, err and good are the ANSI colours 6, 3, 1 and 2 on dark terminals (`theme.go`). Using them keeps the user's palette.

## Keys, focus and messages

Key rules. One key means one thing on every screen:

- `tab`/`shift+tab` cycle the top-level screens.
- `←/→` (and `h`/`l`) move between the tabs inside a screen.
- `↑/↓` move within a list, `enter` acts, `esc` backs out.
- Do not bind `tab` in a screen. The root claims it whenever `Capturing()` is false, so a screen binding would fire only while a text input has focus.
- A new sub-tab strip uses `segments()` (`components.go`).

Help and footer:

- `helpKeys()` gives the full key list shown in help, when a screen has one.
- `Keys()` gives the footer. It holds at most six keys worth pressing next, following the screen's sub-state (handoff note, filter, summary, pager, export typing). Then `? keys` follows. `TestFooterStaysShort` enforces this.
- A modal where `?` does not work lists all of its keys.

Focus:

- `Capturing()` tells the root that a text field has focus. If it is wrong, `q` quits while the user types, or plain keys stop working.
- `ctrl+←/→` ignores `Capturing()`. It is the only way off a screen whose text input captures every key.
- A modal that binds plain keys counts as capturing. This covers the export, handoff and account pickers and every y/n confirm. Otherwise the root takes `q` and `1`–`5` before the modal sees them.

Messages:

- The root sends every non-key message to all screens. A result that lands after the user tabbed away would otherwise be lost, and its screen would stay on "loading" forever.
- Screens ignore messages they do not own. Bubbles spinners ignore ticks with another ID.
- Async results that can be overtaken carry what they were for, and are dropped on mismatch. Examples: the stats range, the plan-usage probe, the picker directory.
- Manage syncs use `syncDoneMsg.gen`. Autosync and a Sync-screen apply carry 0, so neither ends Manage's own sync.
- Form saves use `manageMutatedMsg.seq`. Only that submit's failure reopens its form.
- The Sync scan uses `gen`. `esc` cancels a scan into `phaseCancelled`. An apply is never cut short.
- A late `trashedMsg` never touches `confirmTrash`.
- TUI detection always runs under `detectTimeout` (10 s).

Channels:

- Never close a channel from the consumer side. A check of a closed flag followed by a send can still panic on a send to a closed channel.
- That panic on a goroutine bubbletea cannot recover kills the process, and the terminal is left in the alt screen.
- The safe order: close a `done` channel first. Then take a write lock that in-flight sends hold for reading. Only then close the data channel.

## Forms

A form saves what it shows, and it survives a failed save.

- `textField` (`form.go`) sets `CharLimit` to 0. `SetValue` silently cut long env lists and args, and the save then stored the cut value.
- An untouched field saves verbatim (`formField.stored`). Input cannot hold a newline or tab. A quote inside an MCP argument does not survive the `store.JoinArgs` round trip.
- `areaField` is a text of many lines. It keeps `enter`, and `↑/↓` leave it only from its first and last line. `countField` is a number.
- Text that arrives in one message is marked as pasted (`form.Update`). Otherwise the word "down", typed fast, moves to the next field.
- A field behind a closed `foldField` is `hidden`, and one with nothing to choose is `static`. Move the focus with `step`, which passes both.
- `onChange` runs after every change of a value. The loop form writes its notes and its summary there.
- `form.fit` scrolls the fields in a short terminal and keeps the focused one and the error in view.
- `opened` is the input's value when the form opened. It is used to tell whether the field was edited.
- `submitForm` keeps the submitted form (`inFlight`). A failed `manageMutatedMsg` reopens it with the error.
- A failed sync report stays on Manage after the reload it triggers. The done view of the Sync screen shows the run's Notes.

## Session list

The cursor follows the session, not the row number.

- `rebuild` finds the selected session again by `cli/id`. A scan or a pin re-sorts the list. Without this, `enter`, trash and export would act on a row the user never looked at.
- Exception: a changed search seats the cursor on the top hit, if there is one. A query with no hits forgets the seat, so a corrected query seats the cursor again.
- Esc keeps following the session.

While a resume or a new chat is planned, the list and the reader show "resuming <cli>…". They ignore enter until the launch lands or `resumeFailedMsg` arrives. A keychain lookup can take seconds (`sessions_newchat.go`).

Headings group a timeline. They never group a ranking.

- The list shows `Pinned` first, then a heading per day with its count and cost.
- A row shows how long ago under `Today` and `Pinned`. Under a dated heading it shows the clock time.
- Cost order and search results have no day headings. A ranked list is not in date order.
- The only heading in results is `In conversations`. It says why those rows matched.

Columns:

- Optional columns are budgeted against the list pane, not the terminal. The pane is 48% of the width (`listPane`). A column added on the terminal's width would clip titles.
- `sessionColumns` adds columns in this order: project, messages, model, branch.
- A pane too narrow for the project column writes the project inline, before the title.
- Below 100 columns (`minSplit`) there is no preview pane. The row then has the full width. In the split layout the preview header carries branch, model and count.
- Every optional cell is blank when unrecorded. It is never a zero or a dash. A session whose CLI records no branch is not on a branch named "none".

## Search

`/` has one grammar and no modes.

- Sessions whose title, project, CLI or tags hold every word come first.
- Under `In conversations` come the index hits. Each has an excerpt row below it.
- Scattered-letter matching (`matchLetters`) is only a fallback, used when nothing else matches. Without it, `/reader` would match titles that hold its letters but not the word.
- Excerpt rows are reserved before they are read, so nothing moves under the cursor. The cursor skips them. A click on one selects its session.
- `enter` on a hit opens the reader on the word.
- `.` narrows the list to the selected session's project (`inScope`). That is the directory and what is under it, case-insensitive. Home matches only itself.

Query syntax:

- `search.Query` (`internal/search/query.go`) parses `cli:`, `project:`, `path:`, `branch:`, `model:`, `after:` and `before:`.
- The TUI filter and `swrm search` both use it. Two parsers would drift apart.
- The key set is closed. An unrecognised prefix stays free text. So `https://x` and `TODO:fix` are searched for, not read as filters.
- Words too short to be indexed find nothing, with or without filters.
- `ParseQueryAt` takes "now" as an argument, so date tests do not depend on when the suite runs.

Search does no I/O, but snippets do.

- `Index.Search` is called from `Update`, so it must stay pure memory.
- An excerpt depends on the query, and it needs the transcript. So it cannot be precomputed at index time, and it cannot run inside `Search`.
- `search.Snippets` runs in a command and is tagged with the query it ran for. Its result is discarded if the filter has moved on.
- Only the first `excerptsShown` hits are read. The read starts 150 ms after the last keystroke (`snippetTickMsg` with a seq).
- Each new query cancels the previous read (`supersedeSnippets`). `Snippets` reads through `scanWorkers()` and keeps the result order.

Index build:

- `buildIndexCmd` (`sessions_filter.go`) runs `search.Update`.
- When no document changed, `Update` returns the old index unsaved. The unchanged check compares the documents with `Doc.sameAs`.
- `Doc.sameAs` compares `LastActiveAt` with `Equal`. A time decoded from the cache and one decoded from the index differ only in location. A plain `==` would report a change on every run.
- A cancelled run is not saved. It is missing every transcript it did not reach, and saving it would make those unsearchable until their files changed.

## Preview pane

The pane shows the end of the conversation, drawn by `renderTranscript`.

- An `excerpt` holds the last `previewMessages` messages, minus the tool output the pane never shows. It also holds the lines laid out for one width.
- The excerpt is cached by session, fingerprint and title.
- `excerptCmd` reads and lays out the excerpt. `Update` and `View` do neither.
- `previewHead` (title, account, model, cost, files, the search match) is pinned above the conversation. It is built on every frame. A cost or snippet result repaints the header without moving the conversation.
- `showPreview` lands on the last answer.
- Fold notes in the pane use `v`, not `space` (`transcriptOpts.pane`).

Resize:

- The pane clips its old lines until a resize settles.
- One `resizeTickMsg` (with a seq, after `resizeDebounce`, 120 ms) fires for the pane and for the reader.
- Then the held messages are laid out again, without reading the file, and the reading position is kept.

Preview never parses on the UI path:

- A cache miss paints the header and "loading…" at once. It never leaves the previous session's text on screen.
- `claim`/`inflight` dedupe the selected render against prefetch. Prefetch results arrive as `previewMsg`.
- The selected render is cancelled when the selection moves. A render cut short is released and never cached. If the selection returns before a cancelled render lands, that landing starts a new render.
- Prefetch skips transcripts over 16 MB (`prefetchMaxBytes`). The size is read from the `Fingerprint` by `transcriptBytes`. Parsing a large transcript is slow and memory-heavy.
- Neighbour prefetch is debounced: `prefetchTickMsg` with a seq, after `prefetchDebounce` (150 ms). Each batch runs under one context. The next `previewSelected` cancels it.

## Clis tab

The clis tab is Manage's first tab. It is a `clisScreen` held by `manageScreen.clis`, not a screen of its own. A separate `5 clis` tab beside `3 manage` would give two places to manage one setup.

Key routing:

- On that tab Manage keeps `←/→`, `s`, `a` and `A`. It hands every other key and the mouse to the clis screen.
- While a form or a question is open, every key goes to it.
- Every other message reaches it, whichever tab is open. A login or recipe result that lands on another tab waits until the user returns. Its question captures keys only while the tab is open.

Loading:

- The first frame comes from the caches (`account.Inventory`).
- Each profile is then asked in its own command (`cliLoginMsg`, `cliUsageMsg`). The command is tagged with the load's generation. An answer to an older load is dropped.
- The cursor sits on profiles and skips the headings of CLIs. It follows the profile by `cli@name`. `next` names the profile to select after a change.

Logins and installs:

- A vendor login or installer takes the terminal through `tea.Exec`, wrapped as a `heldCmd`.
- `heldCmd` waits for enter only after a failure. Otherwise the reason disappears with the screen.
- A new account's home is synced before its login is offered. Both write that home's `.claude.json`.
- Install and update commands come from `install.Recipe`, which the CLI uses too. The question shows the exact command.

Other:

- A form or a question counts as `Capturing()`.
- Plan gauges are drawn by `usageLines`, for Stats and for the detail pane alike.
