// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package blame says which conversation wrote a line of code: it matches what
// git blame reports against the edits agents recorded in their transcripts.
package blame

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/git"
	"github.com/maxpill/swrm/internal/race"
)

// Match is how sure a line's session is.
type Match string

const (
	Exact Match = "exact" // the session wrote this line in this file
	// Likely: the line stands in a shell command that names the file, or
	// differs from what the session wrote in blanks only.
	Likely Match = "likely"
	// Near: a line too common to trace on its own, taken from its neighbours.
	Near Match = "near"
)

// Range is a run of lines with one origin. Session is blank when no recorded
// edit wrote them.
type Range struct {
	Start   int       `json:"start"`
	End     int       `json:"end"`
	Session string    `json:"session,omitempty"`
	Title   string    `json:"title,omitempty"`
	Prompt  string    `json:"prompt,omitempty"`
	Model   string    `json:"model,omitempty"`
	At      time.Time `json:"at,omitzero"`
	Match   Match     `json:"match,omitempty"`
	Commit  string    `json:"commit,omitempty"` // blank for an uncommitted line
	Summary string    `json:"summary,omitempty"`
}

type line struct {
	n       int
	text    string
	commit  string
	summary string
	at      time.Time // when it was committed; now for an uncommitted line
}

// edit is what one turn of a session added to one file.
type edit struct {
	Session, Title, Model string
	Prompt                string
	At                    time.Time
	Exact, Loose          map[uint64]bool
	Shell                 bool // the lines of a command, not of a recorded edit
}

// commitSlack covers a clock read just after the commit an edit led to.
const commitSlack = time.Minute

// nearReach is how far a common line looks for a neighbour with a known origin.
const nearReach = 12

// File blames lines from..to of path (0, 0 for all of it).
func File(ctx context.Context, path string, from, to int, sessions []adapter.Session) ([]Range, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	root, err := git.Root(ctx, filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	// Git's own spelling: the folder can be typed in another case than on disk.
	prefix, err := git.Line(ctx, filepath.Dir(path), "rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	rel := prefix + filepath.Base(path)
	lines, err := gitBlame(ctx, root, rel, from, to)
	if err != nil {
		return nil, err
	}
	roots, err := git.Worktrees(ctx, root)
	if err != nil {
		return nil, err
	}
	races, err := race.Worktrees(roots[0])
	if err != nil {
		return nil, err
	}
	roots = append(roots, races...)
	edits, err := editsOf(ctx, newTarget(rel, roots), sessions)
	return join(attribute(lines, edits)), err
}

func gitBlame(ctx context.Context, root, rel string, from, to int) ([]line, error) {
	args := []string{"blame", "--porcelain"}
	if from > 0 {
		args = append(args, "-L", strconv.Itoa(from)+","+strconv.Itoa(max(from, to)))
	}
	out, err := git.Run(ctx, root, append(args, "--", rel)...)
	if err != nil {
		return nil, err
	}
	return parseBlame(out, time.Now())
}

func parseBlame(out string, now time.Time) ([]line, error) {
	type commit struct {
		summary string
		at      time.Time
	}
	commits := map[string]*commit{}
	var lines []line
	var cur *commit
	var l line
	for _, raw := range strings.Split(out, "\n") {
		if text, ok := strings.CutPrefix(raw, "\t"); ok {
			if cur == nil {
				return nil, errors.New("git blame printed a line without its commit")
			}
			l.text, l.summary, l.at = strings.TrimSuffix(text, "\r"), cur.summary, cur.at
			if strings.Trim(l.commit, "0") == "" {
				l.commit, l.summary, l.at = "", "", now
			}
			lines, cur = append(lines, l), nil
			continue
		}
		if cur == nil {
			f := strings.Fields(raw)
			if len(f) < 3 {
				continue
			}
			n, err := strconv.Atoi(f[2])
			if err != nil {
				return nil, fmt.Errorf("git blame: %q", raw)
			}
			l = line{n: n, commit: f[0]}
			if cur = commits[f[0]]; cur == nil {
				cur = &commit{}
				commits[f[0]] = cur
			}
			continue
		}
		key, val, _ := strings.Cut(raw, " ")
		switch key {
		case "summary":
			cur.summary = val
		case "committer-time":
			if s, err := strconv.ParseInt(val, 10, 64); err == nil {
				cur.at = time.Unix(s, 0)
			}
		}
	}
	return lines, nil
}

type origin struct {
	line
	edit  *edit
	match Match
}

// attribute picks each line's edit. A line only one session wrote settles it;
// one that several did goes with its settled neighbours, else to the newest.
func attribute(lines []line, edits []edit) []origin {
	out := make([]origin, len(lines))
	cands := make([][]*edit, len(lines))
	for i, l := range lines {
		out[i].line = l
		if common(l.text) {
			continue
		}
		exact, loose := hashes(l.text)
		found := writers(edits, l.at, func(e *edit) bool { return !e.Shell && e.Exact[exact] })
		out[i].match = Exact
		for _, wrote := range []func(*edit) bool{
			func(e *edit) bool { return e.Exact[exact] },
			func(e *edit) bool { return e.Loose[loose] },
		} {
			if len(found) == 0 {
				found = writers(edits, l.at, wrote)
				out[i].match = Likely
			}
		}
		if cands[i] = found; len(found) == 1 {
			out[i].edit = found[0]
		}
		if len(found) == 0 {
			out[i].match = ""
		}
	}
	settled := slices.Clone(out)
	for i := range out {
		if len(cands[i]) < 2 {
			continue
		}
		out[i].edit = cands[i][0]
		if n := neighbour(settled, i); n != nil {
			for _, c := range cands[i] {
				if c.Session == n.Session {
					out[i].edit = c
				}
			}
		}
	}
	settled = slices.Clone(out)
	for i, l := range lines {
		if common(l.text) {
			if n := neighbour(settled, i); n != nil {
				out[i].edit, out[i].match = n, Near
			}
		}
	}
	return out
}

// writers lists the edits that wrote a line before it was committed: each
// session's newest, newest first.
func writers(edits []edit, by time.Time, wrote func(*edit) bool) []*edit {
	newest := map[string]*edit{}
	for i := range edits {
		e := &edits[i]
		if e.At.After(by.Add(commitSlack)) || !wrote(e) {
			continue
		}
		if was := newest[e.Session]; was == nil || e.At.After(was.At) {
			newest[e.Session] = e
		}
	}
	var out []*edit
	for _, e := range newest {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b *edit) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(a.Session, b.Session)
	})
	return out
}

// neighbour is the nearest settled line's edit within the same commit.
func neighbour(settled []origin, i int) *edit {
	for d := 1; d <= nearReach; d++ {
		for _, j := range []int{i - d, i + d} {
			if j >= 0 && j < len(settled) && settled[j].edit != nil && settled[j].commit == settled[i].commit {
				return settled[j].edit
			}
		}
	}
	return nil
}

// common reports a line that says nothing of its own: blank, or a bracket.
func common(s string) bool {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n < 3
}

func hashes(s string) (exact, loose uint64) {
	return hash(s), hash(strings.Join(strings.Fields(s), ""))
}

func hash(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

// sameOrigin reports whether two lines came from one answer to one prompt, or
// with no known session from one commit.
func sameOrigin(a, b origin) bool {
	if a.edit == nil || b.edit == nil {
		return a.edit == b.edit && a.commit == b.commit
	}
	return a.edit.Session == b.edit.Session && a.edit.Prompt == b.edit.Prompt
}

// join merges neighbouring lines of one origin. A range is as sure as its least
// sure line; Near ones only count when there is no other.
func join(lines []origin) []Range {
	var out []Range
	var last origin
	for i, l := range lines {
		if i > 0 && sameOrigin(l, last) && l.n == last.n+1 {
			r := &out[len(out)-1]
			r.End = l.n
			if r.Match == Near || l.match == Likely {
				r.Match = l.match
			}
			if l.edit != nil && l.edit.At.After(r.At) {
				r.At = l.edit.At
			}
			if l.commit != r.Commit {
				r.Commit, r.Summary = "", ""
			}
		} else {
			r := Range{Start: l.n, End: l.n, Commit: l.commit, Summary: l.summary, Match: l.match}
			if e := l.edit; e != nil {
				r.Session, r.Title, r.Prompt, r.Model, r.At = e.Session, e.Title, e.Prompt, e.Model, e.At
			}
			out = append(out, r)
		}
		last = l
	}
	return out
}
