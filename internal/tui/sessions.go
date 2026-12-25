// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"os"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/race"
	"github.com/maxpill/swrm/internal/search"
	"github.com/maxpill/swrm/internal/session"
	"github.com/maxpill/swrm/internal/trash"
)

// scanResultMsg carries one adapter's results. Each adapter reports on its
// own so the list fills in as scans land instead of waiting for the slowest.
type scanResultMsg struct {
	result  session.ScanResult
	pending int // adapters still running after this one
}

type previewMsg struct {
	key  string
	pkey string // previewKey the conversation was laid out for
	ex   excerpt
	// canceled marks a render stopped because the selection moved on.
	canceled bool
}

// visibleRow is a rendered list entry: a session, a group heading, or the
// excerpt under a session found by what was said in it.
type visibleRow struct {
	session adapter.Session
	match   []int // matched indices into the title
	inside  bool  // found by what was said, not by its name
	excerpt *search.Match
	// clock shows the time of day: the heading above already says which day.
	clock bool
	// active is a row of the Active group, which says what the session is doing.
	active  bool
	heading string
	count   int     // sessions under the heading
	cost    float64 // what they spent
	// isHeader marks a line the cursor skips: a heading or an excerpt.
	isHeader bool
	// isNewChat marks the action row pinned to the top of the list.
	isNewChat bool
}

type sessionsScreen struct {
	t        *Theme
	keys     sessionsKeys
	cache    *session.Cache
	previews *previewCache

	rows        []visibleRow
	cursor      int
	windowStart int

	filter    textinput.Model
	filtering bool
	tag       textinput.Model
	tagging   bool
	tagTarget adapter.Session

	spin     spinner.Model
	scanning int // adapters still scanning

	rescanPending bool // an undo, a trash or a fork landed mid-scan; rescan once it settles

	// scope is the project directory the list is narrowed to, blank for all.
	scope string
	// Names are matched as you type; what was said comes from the inverted
	// index, loaded once the search box first opens.
	index       *search.Index
	indexing    bool
	contentHits map[string]contentHit // session key → hit, nil when not in use
	// query is the parsed filter box. snippetsFor records which query the
	// excerpts belong to, so a slow read landing late can't be adopted for a
	// query the user has already moved off.
	query       search.Query
	queryErr    error
	snippetsFor string
	// snippetSeq numbers the latest query so a debounce tick for an earlier
	// one is dropped; snippetCancel stops its excerpt read once superseded.
	snippetSeq    int
	seatedQuery   string // the filter text the cursor was last seated for
	snippetCancel context.CancelFunc
	// indexStale marks that sessions changed under a built index. The rebuild
	// waits for the scan to settle: reindexing against a half-merged list
	// would just have to be redone.
	indexStale bool

	// handoff, when non-nil, is the "continue this session in another CLI"
	// picker: which launch target receives the context, and how much of it.
	handoff  *handoffState
	forkList *forkListState
	// lastHandoff is the handoff target used last, preselected in the picker.
	lastHandoff string

	// exportPicker, when non-nil, is the destination picker behind `e`:
	// which directory and filename receive the rendered markdown. Handoff
	// and exportPicker cannot both be open at once — opening either
	// dismisses the other.
	exportPicker *exportPickerState
	saves        *saveQueue

	// accountPicker, when non-nil, is the account switcher modal behind `@`:
	// which account is active/default or to rotate between.
	accountPicker *accountPickerState

	// reader, when non-nil, is the full-transcript overlay. It owns the
	// keyboard while open — see reader.go for why it isn't its own screen.
	reader      *reader
	readerPrefs readerPrefs
	readerGen   int
	// tour is what the reader steps through when another screen opened it.
	tour *readerTour
	// readerCancel stops the transcript read in flight.
	readerCancel context.CancelFunc

	// Trashing moves a real file, so it takes a confirmation and keeps the
	// last entry around for a one-key undo.
	savedBackend string // the persisted launch target, applied once its preset resolves
	costsReq     int    // latest costsCmd; older results are dropped
	targetsReq   int    // latest new-chat targets load; older results are dropped
	// repoint is a default switch from the clis screen to follow once the targets reload.
	repoint      *variantSwitchedMsg
	switchGen    int // gen of the last applied picker switch
	confirmTrash bool
	trashTarget  adapter.Session // the row the prompt opened on, not wherever the cursor drifts to
	lastTrashed  *trash.Entry
	note         string
	// resuming marks a launch being planned; enter waits for it to land.
	resuming bool

	// live holds the sessions running now by key, nil before the first read;
	// liveOrder is how they rank. openAnyway is one enter may open twice.
	live       map[string]adapter.LiveSession
	liveOrder  []string
	openAnyway string

	// newChatBackend is the launch target the action row will start on. It is seeded
	// from the last conversation once that read comes back off the paint path.
	newChatBackend string
	backendChosen  bool
	newChatTargets []newChatTarget
	// installed are the CLIs found on this machine, known once detected is.
	installed map[string]bool
	detected  bool
	// bound maps a CLI to the target its project binding names for workDir.
	bound map[string]string

	// costs maps a session key to what it spent. Absent means unattributable
	// rather than free, so the column is blank rather than $0.00.
	costs      map[string]float64
	sortByCost bool

	// pane is what the preview shows and paneTop its first line on screen;
	// previewOf is its key, blank while one loads.
	pane      excerpt
	paneTop   int
	previewOf string
	// previewSel is the key of the selected render in flight; previewCancel
	// stops it when the selection moves.
	previewSel    string
	previewCancel context.CancelFunc
	// prefetchSeq numbers the latest cursor rest; prefetchCancel stops the
	// neighbour reads started for it.
	prefetchSeq    int
	prefetchCancel context.CancelFunc
	// resizeSeq numbers the latest resize so only its debounce tick lays out.
	resizeSeq int

	workDir string // cwd at construction; Update never stats it
	home    string
	raceDir string
	width   int
	height  int

	// newTab says f and c open a new tab; elsewhere they continue in this terminal.
	newTab bool
	// bg is root's, so Run waits for the writes started here.
	bg *bgSync

	// now returns the current clock. Defaults to time.Now; tests override
	// it so day headings render against a fixed date.
	now func() time.Time
}

func newSessionsScreenWith(t *Theme, cache *session.Cache) *sessionsScreen {
	wd, _ := os.Getwd()
	home, _ := config.UserHome()
	s := &sessionsScreen{
		workDir:  wd,
		home:     home,
		raceDir:  race.Dir(),
		t:        t,
		keys:     newSessionsKeys(),
		cache:    cache,
		previews: newPreviewCache(),
		filter:   newTextInput(t, "titles, projects, tags and what was said"),
		tag:      newTextInput(t, "tag name"),
		spin:     newSpinner(t),

		newChatTargets: adapterTargets(),
		now:            time.Now,
		newTab:         tabsSupported(),
	}
	if !s.newTab {
		s.keys.Fork.SetHelp("f", "fork here")
	}
	s.newChatBackend = s.defaultNewChatBackend()
	s.rebuild()
	return s
}

func (s *sessionsScreen) ID() ScreenID { return ScreenSessions }

func (s *sessionsScreen) Init() tea.Cmd {
	return tea.Batch(s.spin.Tick, s.scanCmd(), uiStateCmd(), s.costsCmd(), s.newChatTargetsCmd(), liveCmd(liveFirst))
}

func (s *sessionsScreen) modalOpen() bool { return s.filtering || s.overlayOpen() }

// overlayOpen reports anything that covers the list; the search box does not.
func (s *sessionsScreen) overlayOpen() bool {
	return s.exportPicker != nil || s.handoff != nil || s.forkList != nil || s.accountPicker != nil || s.confirmTrash || s.reader != nil || s.tagging
}

func (s *sessionsScreen) Capturing() bool {
	// A modal owns every key: otherwise q quits and 1-4 leave mid-prompt.
	if s.exportPicker != nil || s.handoff != nil || s.forkList != nil || s.accountPicker != nil || s.confirmTrash {
		return true
	}
	if s.reader != nil && s.reader.confirmFork {
		return true
	}
	return s.filtering || s.tagging || s.reader != nil
}

// scanCmd fans out to every adapter and reports each result separately, so
// a slow CLI never holds up the ones that already finished.
func (s *sessionsScreen) scanCmd() tea.Cmd {
	adapters := adapter.All()
	total := 0
	for _, a := range adapters {
		if a.Capabilities().LocalSessionEnumeration {
			total++
		}
	}
	s.scanning = total
	if total == 0 {
		return nil
	}

	ch := make(chan session.ScanResult, total)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	results := s.cache.Scan(ctx, adapters)
	go func() {
		defer cancel()
		for r := range results {
			ch <- r
		}
		close(ch)
	}()

	// One command per expected result: bubbletea runs them concurrently and
	// each delivers as soon as its adapter reports.
	cmds := make([]tea.Cmd, 0, total)
	for i := range total {
		remaining := total - i - 1
		cmds = append(cmds, func() tea.Msg {
			r, ok := <-ch
			if !ok {
				return scanResultMsg{pending: remaining}
			}
			return scanResultMsg{result: r, pending: remaining}
		})
	}
	return tea.Batch(cmds...)
}

func (s *sessionsScreen) countSessions() int {
	n := 0
	for _, r := range s.rows {
		if !r.isHeader && !r.isNewChat {
			n++
		}
	}
	return n
}

// sessionsOf returns the cached sessions belonging to one CLI. Merge replaces a
// CLI's whole set, so adding one session means handing back the rest with it.
func (s *sessionsScreen) sessionsOf(cli string) []adapter.Session {
	var out []adapter.Session
	for _, sess := range s.cache.Sessions {
		if sess.CLI == cli {
			out = append(out, sess)
		}
	}
	return out
}
