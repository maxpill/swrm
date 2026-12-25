// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package blame

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/config"
	"github.com/maxpill/swrm/internal/filelock"
)

const (
	workers = 4
	// A transcript this large is parsed alone, because parsing one needs a lot of memory.
	parseAlone  = 32 << 20
	promptRunes = 200
	// cacheVersion covers cachedEdit and how it is read out of a transcript.
	cacheVersion = 1
)

// target is the file asked about, in any checkout of its repository.
type target struct {
	rel   string
	roots []string
	real  *sync.Map // folder → the same folder with its symlinks followed
}

func newTarget(rel string, roots []string) target {
	t := target{rel: rel, real: &sync.Map{}}
	for _, r := range roots {
		t.roots = append(t.roots, t.follow(r))
	}
	return t
}

// follow resolves the symlinks of a folder, or of its nearest parent that still exists.
func (t target) follow(dir string) string {
	if real, ok := t.real.Load(dir); ok {
		return real.(string)
	}
	real, rest := dir, ""
	for head := dir; ; {
		if r, err := filepath.EvalSymlinks(head); err == nil {
			real = filepath.Join(r, rest)
			break
		}
		up := filepath.Dir(head)
		if up == head {
			break
		}
		head, rest = up, filepath.Join(filepath.Base(head), rest)
	}
	t.real.Store(dir, real)
	return real
}

// matches reports whether an edited path is the file: in a checkout git lists,
// or in one since removed from where agents put theirs.
func (t target) matches(path string) bool {
	path = filepath.ToSlash(path)
	cut := len(path) - len(t.rel) - 1
	if cut <= 0 || config.PathKey(path[cut:]) != "/"+config.PathKey(t.rel) {
		return false
	}
	head := config.PathKey(t.follow(path[:cut]))
	for _, r := range t.roots {
		root := config.PathKey(r)
		if head == root {
			return true
		}
		if rest, ok := strings.CutPrefix(head, root+"/.claude/worktrees/"); ok && !strings.Contains(rest, "/") {
			return true
		}
	}
	return false
}

// wrote reports whether an edit of path by a session started in cwd is one of
// the file.
func (t target) wrote(shell bool, path, cwd string) bool {
	if !shell {
		return t.matches(path)
	}
	return t.named(path) && (filepath.IsAbs(path) || t.around(cwd))
}

// named reports whether a path written in a shell command can be the file. A
// relative one counts from any folder: the command may have changed into it.
func (t target) named(path string) bool {
	if filepath.IsAbs(path) {
		return t.matches(filepath.Clean(path))
	}
	p, rel := config.PathKey(filepath.ToSlash(filepath.Clean(path))), config.PathKey(t.rel)
	return p == rel || strings.HasSuffix(rel, "/"+p)
}

// below reports whether a session started where it could have edited the file by
// a path that does not hold t.rel: below a checkout's root.
func (t target) below(cwd string) bool {
	cwd = t.follow(cwd)
	return slices.ContainsFunc(t.roots, func(r string) bool {
		return strings.HasPrefix(config.PathKey(cwd), config.PathKey(r)+"/")
	})
}

// around reports a session that ran in, above or below a checkout.
func (t target) around(cwd string) bool {
	return cwd != "" && (t.below(cwd) || slices.ContainsFunc(t.roots, func(r string) bool {
		return strings.HasPrefix(config.PathKey(r)+"/", config.PathKey(filepath.Clean(t.follow(cwd)))+"/")
	}))
}

// cachedEdit is what one call wrote to one file, its lines as hashes.
type cachedEdit struct {
	Paths        []string
	Shell        bool // Paths are as a command spelled them; no Loose
	Prompt       string
	At           time.Time
	Exact, Loose []uint64
}

type cachedSource struct {
	Print string
	Edits []cachedEdit
}

type cache struct {
	Version int
	Sources map[string]cachedSource // by session key
}

func cachePath() string { return filepath.Join(config.CacheDir(), "blame.gob") }

func loadCache() cache {
	c := cache{}
	if data, err := os.ReadFile(cachePath()); err == nil {
		_ = gob.NewDecoder(bytes.NewReader(data)).Decode(&c)
	}
	if c.Version != cacheVersion || c.Sources == nil {
		return cache{Version: cacheVersion, Sources: map[string]cachedSource{}}
	}
	return c
}

// saveCache adds what this run read to the file; sessions no longer listed go.
func saveCache(fresh map[string]cachedSource, listed map[string]bool) error {
	release, err := filelock.Acquire(context.Background(), cachePath()+".lock")
	if err != nil {
		return err
	}
	defer release()
	c := loadCache()
	for k, v := range fresh {
		c.Sources[k] = v
	}
	for k := range c.Sources {
		if !listed[k] {
			delete(c.Sources, k)
		}
	}
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(c); err != nil {
		return err
	}
	return config.WriteFileAtomic(cachePath(), b.Bytes(), 0o600)
}

// editsOf collects every recorded edit of the file. A transcript that cannot
// be read is reported beside the edits of the others.
func editsOf(ctx context.Context, t target, sessions []adapter.Session) ([]edit, error) {
	c := loadCache()
	fresh, listed := map[string]cachedSource{}, map[string]bool{}
	var mu, alone sync.Mutex
	var errs []error
	var out []edit
	work := make(chan adapter.Session)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for s := range work {
				key := s.CLI + "/" + s.ID
				files := sources(s)
				print := prints(files)
				got, hit := c.Sources[key]
				if hit = hit && print != "" && got.Print == print; !hit {
					edits, read, err := readSource(ctx, t, s, files, &alone)
					if err != nil {
						mu.Lock()
						errs = append(errs, fmt.Errorf("%s: %w", key, err))
						mu.Unlock()
						continue
					}
					if !read {
						continue
					}
					got = cachedSource{Print: print, Edits: edits}
				}
				mu.Lock()
				if !hit {
					fresh[key] = got
				}
				for _, e := range got.Edits {
					if slices.ContainsFunc(e.Paths, func(p string) bool { return t.wrote(e.Shell, p, s.Cwd) }) {
						out = append(out, edit{Session: key, Title: s.Title, Model: s.Model, Prompt: e.Prompt, At: e.At,
							Exact: set(e.Exact), Loose: set(e.Loose), Shell: e.Shell})
					}
				}
				mu.Unlock()
			}
		}()
	}
	for _, s := range sessions {
		listed[s.CLI+"/"+s.ID] = true
		if ctx.Err() == nil && s.SourcePath != "" {
			work <- s
		}
	}
	close(work)
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if len(fresh) > 0 {
		if err := saveCache(fresh, listed); err != nil {
			errs = append(errs, err)
		}
	}
	return out, errors.Join(errs...)
}

func set(hs []uint64) map[uint64]bool {
	m := make(map[uint64]bool, len(hs))
	for _, h := range hs {
		m[h] = true
	}
	return m
}

// sources are the files a session's edits are read from: its transcript and
// those of its sub-agents.
func sources(s adapter.Session) []string {
	path, _, _ := strings.Cut(s.SourcePath, "#")
	files := []string{path}
	if a, ok := adapter.ByID(s.CLI); ok {
		if sub, ok := a.(adapter.SubagentEditor); ok {
			files = append(files, sub.SubagentFiles(s)...)
		}
	}
	return files
}

func prints(files []string) string {
	var b strings.Builder
	for _, f := range files {
		st, err := os.Stat(f)
		if err != nil {
			return ""
		}
		b.WriteString(adapter.DBFingerprint(f, st) + ";")
	}
	return b.String()
}

// readSource reads a session's edits; read is false when it cannot have
// touched the file, which the raw bytes say far sooner than a parse.
func readSource(ctx context.Context, t target, s adapter.Session, files []string, alone *sync.Mutex) (edits []cachedEdit, read bool, err error) {
	a, ok := adapter.ByID(s.CLI)
	if !ok || !a.Capabilities().StructuredTranscript {
		return nil, false, nil
	}
	if strings.HasSuffix(files[0], ".jsonl") {
		needle := t.rel
		if t.around(s.Cwd) {
			needle = filepath.Base(t.rel)
		}
		named := false
		for _, f := range files {
			if named, err = contains(ctx, f, []byte(needle)); named || err != nil {
				break
			}
		}
		if err != nil || !named {
			if errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
			return nil, false, err
		}
	} else if !t.around(s.Cwd) {
		return nil, false, nil
	}
	defer func() {
		if r := recover(); r != nil {
			edits, read, err = nil, false, fmt.Errorf("unreadable: %v", r)
		}
	}()
	if st, err := os.Stat(files[0]); err == nil && st.Size() > parseAlone {
		alone.Lock()
		defer alone.Unlock()
	}
	msgs, err := a.Messages(ctx, s)
	if err != nil {
		return nil, false, err
	}
	var subs []adapter.Message
	if sub, ok := a.(adapter.SubagentEditor); ok {
		if subs, err = sub.SubagentEdits(ctx, s); err != nil {
			return nil, false, err
		}
	}
	return extract(msgs, subs, s), true, nil
}

// extract lists the additions of each turn, with the prompt it answered.
func extract(msgs, subs []adapter.Message, s adapter.Session) []cachedEdit {
	var out []cachedEdit
	type asked struct {
		at   time.Time
		text string
	}
	var prompts []asked
	prompt, last := "", s.CreatedAt
	keep := func(e cachedEdit, lines []string) {
		for _, l := range lines {
			if !common(l) {
				exact, loose := hashes(l)
				e.Exact = append(e.Exact, exact)
				if !e.Shell {
					e.Loose = append(e.Loose, loose)
				}
			}
		}
		if len(e.Exact) > 0 {
			out = append(out, e)
		}
	}
	add := func(m adapter.Message, prompt string) {
		for _, c := range m.Tools {
			if !c.Failed && c.Diff == "" && strings.Contains(c.Command, "\n") {
				if paths := commandPaths(c.Command); len(paths) > 0 {
					keep(cachedEdit{Paths: paths, Shell: true, Prompt: prompt, At: m.At}, commandLines(c.Command))
				}
			}
			if c.Failed || len(c.Files) == 0 || c.Diff == "" {
				continue
			}
			for path, added := range additions(c) {
				if !filepath.IsAbs(path) {
					path = filepath.Join(s.Cwd, path)
				}
				keep(cachedEdit{Paths: []string{path}, Prompt: prompt, At: m.At}, added)
			}
		}
	}
	for _, m := range msgs {
		if m.At.IsZero() {
			m.At = last // formats without turn times are placed by the turn before
		}
		last = m.At
		if m.Speaker == "You" {
			prompt = adapter.Truncate(strings.Join(strings.Fields(m.Text), " "), promptRunes)
			prompts = append(prompts, asked{m.At, prompt})
		}
		add(m, prompt)
	}
	for _, m := range subs {
		by := ""
		for _, p := range prompts {
			if !p.at.After(m.At) {
				by = p.text
			}
		}
		add(m, by)
	}
	return out
}

// maxCommandPaths bounds the files one command is taken to write.
const maxCommandPaths = 32

var commandPath = regexp.MustCompile(`[\w@%+~./-]*[\w-]\.\w{1,12}\b`)

// commandPaths are the file names a command mentions.
func commandPaths(cmd string) []string {
	var out []string
	for _, p := range commandPath.FindAllString(cmd, -1) {
		if !slices.Contains(out, p) {
			if out = append(out, p); len(out) == maxCommandPaths {
				break
			}
		}
	}
	return out
}

var textQuotes = strings.NewReplacer("\"\"\"", "\n", "'''", "\n")

// commandLines are the lines a command holds, a heredoc's or a script's. Text
// that starts or ends at a Python quote is a line without it.
func commandLines(cmd string) []string {
	lines := strings.Split(cmd, "\n")
	if quoted := textQuotes.Replace(cmd); quoted != cmd {
		lines = append(lines, strings.Split(quoted, "\n")...)
	}
	return lines
}

// additions are the lines a call added, by file.
func additions(c adapter.ToolCall) map[string][]string {
	out := map[string][]string{}
	file := c.Files[0]
	for _, l := range strings.Split(c.Diff, "\n") {
		if f, ok := strings.CutPrefix(l, "*** "); ok {
			file = strings.TrimSpace(f)
		} else if text, ok := strings.CutPrefix(l, "+"); ok {
			out[file] = append(out[file], strings.TrimSuffix(text, "\r"))
		}
	}
	return out
}

// contains searches a file for needle without holding it in memory.
func contains(ctx context.Context, path string, needle []byte) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 1<<20)
	kept := 0
	for ctx.Err() == nil {
		n, err := f.Read(buf[kept:])
		if bytes.Contains(buf[:kept+n], needle) {
			return true, nil
		}
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		tail := min(kept+n, len(needle)-1)
		copy(buf, buf[kept+n-tail:kept+n])
		kept = tail
	}
	return false, ctx.Err()
}
