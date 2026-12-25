// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/session"
)

// previewCacheSize bounds how many laid-out conversations we keep.
const previewCacheSize = 64

// previewMessages is how much of a conversation's end the pane holds; the
// reader has the rest.
const previewMessages = 200

// prefetchRadius is how many neighbours above and below the cursor get
// rendered ahead of time, so holding j/k never waits on disk.
const prefetchRadius = 3

// excerpt is the end of a conversation as the preview pane shows it. It keeps
// the messages beside the lines made from them, so a resize lays them out again
// without reading the transcript.
type excerpt struct {
	msgs    []adapter.Message
	earlier int // messages before those
	tools   int
	files   []string // base names written, latest first
	// text replaces the conversation for a session without readable turns.
	text string

	width   int // the pane width lines were laid out for
	lines   []string
	msgLine []int
	land    int // the line the last answer starts on
}

// previewCache is a bounded LRU of excerpts, keyed by session and fingerprint
// so a session that gained messages is read again instead of showing a stale
// transcript.
//
// It also tracks in-flight reads: without that, every cursor move would
// re-spawn prefetches for neighbours already being read.
type previewCache struct {
	mu       sync.Mutex
	entries  map[string]excerpt
	order    []string // oldest first
	inflight map[string]bool
}

func newPreviewCache() *previewCache {
	return &previewCache{
		entries:  make(map[string]excerpt, previewCacheSize),
		inflight: map[string]bool{},
	}
}

func previewKey(s adapter.Session) string {
	return fmt.Sprintf("%s@%s\x00%s", session.Key(s), s.Fingerprint, s.Title)
}

func (c *previewCache) get(key string) (excerpt, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ex, ok := c.entries[key]
	if ok {
		c.touch(key)
	}
	return ex, ok
}

// claim reserves a key for rendering at a width, reporting false when the work
// is already done or already running.
func (c *previewCache) claim(key string, width int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ex, ok := c.entries[key]; ok && ex.width == width {
		return false
	}
	if c.inflight[key] {
		return false
	}
	c.inflight[key] = true
	return true
}

// release drops a reservation whose render produced nothing worth caching.
func (c *previewCache) release(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.inflight, key)
}

func (c *previewCache) put(key string, ex excerpt) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.inflight, key)
	if _, exists := c.entries[key]; !exists {
		c.order = append(c.order, key)
	}
	c.entries[key] = ex
	c.touch(key)
	for len(c.order) > previewCacheSize {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, oldest)
	}
}

// touch moves key to the newest end of the LRU order. Caller holds the lock.
func (c *previewCache) touch(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
	c.order = append(c.order, key)
}

// previewTimeout bounds one render; the screen's own cancel usually fires first.
const previewTimeout = 5 * time.Second

// prefetchMaxBytes is the transcript size above which a neighbour is not
// rendered ahead of time: parsing a huge session costs seconds and gigabytes.
const prefetchMaxBytes = 16 << 20

// previewHead is pinned above the conversation: which session this is, what it
// took and, in search results, why it is there. It is cheap and depends on costs
// and the clock, so it is built for every frame.
func (s *sessionsScreen) previewHead(sess adapter.Session) []string {
	t, ex, width := s.t, s.pane, s.paneWidth()
	title := onOneLine(sess.Title)
	if title == "" {
		title = "(untitled)"
	}
	cli := sess.CLI
	if sess.Account != "" {
		cli += "@" + sess.Account
	}
	// Branch, model and message count only earn a list column on a wide
	// terminal, so this is where a narrow one reads them. Each is omitted when
	// unrecorded rather than shown as a zero or a dash.
	where := []string{t.CLI(sess.CLI).Render(cli)}
	if sess.Model != "" {
		where = append(where, t.Dim.Render(onOneLine(adapter.ShortModel(sess.Model))))
	}
	if sess.Branch != "" {
		where = append(where, t.Dim.Render("⎇ "+onOneLine(sess.Branch)))
	}
	if sess.Cwd != "" {
		where = append(where, t.Dim.Render(onOneLine(tildePath(sess.Cwd, s.home))))
	}
	var facts []string
	if !sess.LastActiveAt.IsZero() {
		facts = append(facts, t.Faint.Render(strings.TrimSpace(relTimeFrom(sess.LastActiveAt, s.now()))))
	}
	if sess.MessageCount > 0 {
		facts = append(facts, t.Faint.Render(fmt.Sprintf("%d msgs", sess.MessageCount)))
	}
	if ex.tools > 0 {
		facts = append(facts, t.Faint.Render(plural(ex.tools, "tool")))
	}
	if d := sess.LastActiveAt.Sub(sess.CreatedAt); !sess.CreatedAt.IsZero() && d >= time.Minute {
		facts = append(facts, t.Faint.Render("over "+compactDuration(d)))
	}
	if cost := s.costs[session.Key(sess)]; cost > 0 {
		facts = append(facts, t.Warn.Render(fmt.Sprintf("$%.2f", cost)))
	}
	sep := t.Faint.Render(" · ")
	lines := []string{t.Title.Render(title), strings.Join(where, sep)}
	if len(facts) > 0 {
		lines = append(lines, strings.Join(facts, sep))
	}
	if len(ex.files) > 0 {
		lines = append(lines, t.Faint.Render("edited ")+t.Dim.Render(fileList(ex.files, width-len("edited "))))
	}
	for i, l := range lines {
		lines[i] = clip(l, width)
	}
	lines = append(lines, s.matchBlock(sess, width)...)
	return append(lines, t.Rule.Render(strings.Repeat("─", width)))
}

// fileList fits as many names as the width allows and counts the rest.
func fileList(files []string, width int) string {
	out := files[0]
	for i, f := range files[1:] {
		rest := fmt.Sprintf(" +%d", len(files)-1-i)
		if len(out)+1+len(f)+len(rest) > width {
			return out + rest
		}
		out += " " + f
	}
	return out
}

// readExcerpt reads one session's transcript. Slow — only ever called from a
// tea.Cmd goroutine. cacheable is false when ctx cut the read short, so a
// timeout never becomes the cached preview.
func readExcerpt(ctx context.Context, t *Theme, s adapter.Session) (ex excerpt, cacheable bool) {
	a, ok := adapter.ByID(s.CLI)
	if !ok {
		return excerpt{}, true
	}
	if msgs, err := a.Messages(ctx, s); err == nil && len(msgs) > 0 {
		stripMessageControls(msgs)
		ex = excerptOf(msgs)
	} else if text, err := a.Preview(ctx, s, 8); err == nil {
		ex.text = adapter.StripControls(text)
	} else {
		ex.text = t.Dim.Render(err.Error())
	}
	if ctx.Err() != nil {
		return excerpt{text: t.Dim.Render(ctx.Err().Error())}, false
	}
	return ex, true
}

// excerptOf keeps the end of a conversation, less the tool output the pane never
// shows: it is most of a transcript's weight.
func excerptOf(msgs []adapter.Message) excerpt {
	var ex excerpt
	for _, m := range msgs {
		ex.tools += len(m.Tools)
		for _, c := range m.Tools {
			for _, f := range c.Files {
				name := filepath.Base(f)
				ex.files = slices.DeleteFunc(ex.files, func(have string) bool { return have == name })
				ex.files = append(ex.files, name)
			}
		}
	}
	slices.Reverse(ex.files)
	ex.earlier = max(0, len(msgs)-previewMessages)
	ex.msgs = slices.Clone(msgs[ex.earlier:])
	for i := range ex.msgs {
		tools := slices.Clone(ex.msgs[i].Tools)
		for j, c := range tools {
			if !c.Failed && len(c.Questions) == 0 {
				tools[j].Output = ""
			}
		}
		ex.msgs[i].Tools = tools
	}
	return ex
}

// layOut draws the conversation with the reader's own layout, beside the
// scrollbar.
func (ex excerpt) layOut(t *Theme, sess adapter.Session, home string, width int) excerpt {
	ex.width = width
	if ex.text != "" {
		ex.lines = strings.Split(wrapPlain(ex.text, width-barCols), "\n")
		return ex
	}
	doc := renderTranscript(t, ex.msgs, transcriptOpts{
		cli: sess.CLI, cwd: sess.Cwd, home: home, width: width - barCols + len(readerGutter), pane: true, earlier: ex.earlier,
	}, nil)
	ex.lines, ex.msgLine = doc.lines, doc.msgLine
	for i, l := range ex.lines {
		ex.lines[i] = strings.TrimPrefix(l, readerGutter)
	}
	if n := len(doc.textLine); n > 0 {
		ex.land = doc.textLine[n-1]
	}
	return ex
}

// excerptCmd lays a claimed conversation out for the pane and reports it as a
// previewMsg. The transcript is read only if no earlier width has. A read ctx
// cut short is released, not cached, and flagged so it is not shown.
func (s *sessionsScreen) excerptCmd(ctx context.Context, sess adapter.Session, key string) tea.Cmd {
	t, c, home, width := s.t, s.previews, s.home, s.paneWidth()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, previewTimeout)
		defer cancel()
		ex, ok := c.get(key)
		if !ok {
			ex, ok = readExcerpt(ctx, t, sess)
		}
		ex = ex.layOut(t, sess, home, width)
		if !ok {
			c.release(key)
			return previewMsg{key: session.Key(sess), pkey: key, ex: ex, canceled: errors.Is(ctx.Err(), context.Canceled)}
		}
		c.put(key, ex)
		return previewMsg{key: session.Key(sess), pkey: key, ex: ex}
	}
}

// previewCmd lays out the selected session's conversation unless that is already
// done or in flight (a prefetch's message will paint it).
func (s *sessionsScreen) previewCmd(ctx context.Context, sess adapter.Session) tea.Cmd {
	key := previewKey(sess)
	if !s.previews.claim(key, s.paneWidth()) {
		return nil
	}
	return s.excerptCmd(ctx, sess, key)
}

// prefetchCmd warms the cache for sessions around the cursor. Each result
// arrives as a previewMsg, so a neighbour that became the selection still paints.
func (s *sessionsScreen) prefetchCmd(ctx context.Context, sessions []adapter.Session) tea.Cmd {
	var cmds []tea.Cmd
	for _, sess := range sessions {
		if transcriptBytes(sess) <= prefetchMaxBytes {
			cmds = append(cmds, s.previewCmd(ctx, sess))
		}
	}
	return tea.Batch(cmds...)
}

// transcriptBytes reads the size from a "<mtime-ns>:<size>[+wal:…]" fingerprint;
// 0 when it can't be parsed, so the session is prefetched.
func transcriptBytes(s adapter.Session) int64 {
	_, rest, ok := strings.Cut(s.Fingerprint, ":")
	if !ok {
		return 0
	}
	size, _, _ := strings.Cut(rest, "+")
	n, err := strconv.ParseInt(size, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// prefetchDebounce is how long the cursor rests before its neighbours are read.
const prefetchDebounce = 150 * time.Millisecond

// prefetchTickMsg fires prefetchDebounce after the cursor moved; seq says which move.
type prefetchTickMsg struct{ seq int }
