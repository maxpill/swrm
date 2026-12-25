// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package loop

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// Line is one thing an agent said or did in its latest round.
type Line struct {
	At   time.Time `json:"at"`
	Text string    `json:"text,omitempty"`
	Call *Call     `json:"call,omitempty"`
}

// Call is the part of a tool call that says what it was for.
type Call struct {
	Name    string   `json:"name"`
	Label   string   `json:"label,omitempty"`
	Summary string   `json:"summary,omitempty"`
	Files   []string `json:"files,omitempty"`
	Added   int      `json:"added,omitempty"`
	Removed int      `json:"removed,omitempty"`
}

// liveTail bounds one read of a round: more than any screen shows.
const liveTail = 64 << 10

func livePath(id string, agent int) string {
	return filepath.Join(dirOf(id), fmt.Sprintf("live-%d.jsonl", agent))
}

// LiveOf is the end of what the agent at that place in the loop said and did in
// its latest round, the oldest first.
func LiveOf(id string, agent int) ([]Line, error) {
	f, err := os.Open(livePath(id, agent))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	skip := max(0, st.Size()-liveTail)
	data, err := io.ReadAll(io.NewSectionReader(f, skip, liveTail))
	if err != nil {
		return nil, err
	}
	if skip > 0 {
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	var out []Line
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(nil, liveTail+1)
	for sc.Scan() {
		var l Line
		// The last line may still be on its way.
		if json.Unmarshal(sc.Bytes(), &l) == nil {
			out = append(out, l)
		}
	}
	return out, sc.Err()
}

// liveLog is the file a round writes its lines to. A round goes on without it.
type liveLog struct{ f *os.File }

func newLiveLog(id string, agent int) liveLog {
	f, err := os.OpenFile(livePath(id, agent), os.O_CREATE|os.O_TRUNC|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		logf("%v", err)
	}
	return liveLog{f}
}

func (l liveLog) add(at time.Time, ev adapter.TaskEvent) {
	if l.f == nil {
		return
	}
	if text := clip(ev.Text, answerRunes); text != "" {
		l.write(Line{At: at, Text: text})
	}
	if c := ev.Tool; c != nil {
		files := make([]string, 0, len(c.Files))
		for _, f := range c.Files[:min(len(c.Files), 5)] {
			files = append(files, oneLine(adapter.StripControls(f)))
		}
		l.write(Line{At: at, Call: &Call{
			Name: oneLine(adapter.StripControls(c.Name)), Label: clip(oneLine(c.Label), noteRunes), Summary: clip(oneLine(c.Summary), noteRunes),
			Files: files, Added: c.Added, Removed: c.Removed,
		}})
	}
}

func (l liveLog) write(line Line) {
	data, err := json.Marshal(line)
	if err == nil {
		_, err = l.f.Write(append(data, '\n'))
	}
	if err != nil {
		logf("%v", err)
	}
}

func (l liveLog) close() {
	if l.f != nil {
		_ = l.f.Close()
	}
}
