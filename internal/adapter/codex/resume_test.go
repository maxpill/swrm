// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

// resumeSeeds are rollouts of every shape the scan reads: legacy headers,
// event and item streams, imports, plans, cwd tags and sub-agents.
func resumeSeeds() []string {
	legacy := []string{
		`{"id":"` + legacyID + `","timestamp":"2025-08-20T07:50:23.554Z","instructions":null,"git":{"branch":"dev"}}`,
		`{"record_type":"state"}`,
		`{"type":"message","id":null,"role":"user","content":[{"type":"input_text","text":"<environment_context>\n<cwd>/Users/x/proj</cwd>\n</environment_context>"}]}`,
		`{"type":"message","id":null,"role":"user","content":[{"type":"input_text","text":"analyze the codebase"}]}`,
		`{"type":"message","id":null,"role":"assistant","content":[{"type":"output_text","text":"ok"}]}`,
	}
	imported := append(eventRollout(newID, ""),
		`{"timestamp":"2026-12-16T13:31:52.042Z","type":"event_msg","payload":{"type":"task_started","turn_id":"external-import-turn-1","started_at":1795513964}}`,
		`{"timestamp":"2026-12-16T13:31:52.048Z","type":"event_msg","payload":{"type":"task_started","turn_id":"external-import-turn-2","started_at":1795511056}}`)
	var many []string
	for range 9 {
		many = append(many, eventRollout(newID, "")[4:8]...)
	}
	seeds := [][]string{
		legacy,
		eventRollout(newID, ""),
		eventRollout(newID, `,"source":{"subagent":{"other":"guardian"}}`),
		currentRollout(newID),
		importRollout(newID, true),
		importRollout(newID, false),
		planRollout(newID),
		imported,
		append(eventRollout(newID, "")[:1], many...),
	}
	out := make([]string, 0, len(seeds)+1)
	for _, s := range seeds {
		out = append(out, strings.Join(s, "\n")+"\n")
	}
	return append(out, strings.Join(currentRollout(newID), "\r\n"))
}

func sameMeta(a, b rolloutMeta) bool {
	if !a.created.Equal(b.created) || !a.last.Equal(b.last) {
		return false
	}
	a.created, a.last, b.created, b.last = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	return a == b
}

// checkResume scans body[:cut], appends the rest in place and resumes: the
// result must be the full scan's.
func checkResume(t *testing.T, path, body string, cut int) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body[:cut]), 0o644); err != nil {
		t.Fatal(err)
	}
	prefix, state, err := resumeRollout(context.Background(), path, nil, adapter.SourceState{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if state == nil {
		if !prefix.subagent {
			t.Fatalf("cut %d: no state for a rollout that is not a sub-agent", cut)
		}
		return
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	resumed, _, err := resumeRollout(context.Background(), path, nil, *state, true)
	if err != nil {
		t.Fatal(err)
	}
	full, err := scanRollout(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if !sameMeta(resumed, full) {
		t.Fatalf("cut %d of %q:\nresumed %+v\nfull    %+v", cut, body, resumed, full)
	}
}

// Every line boundary, a byte either side of it (a cut between \r and \n),
// and the middle of every line.
func TestResumeEqualsFullScanAtEveryLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout-2026-09-01T10-00-00-"+newID+".jsonl")
	for _, body := range resumeSeeds() {
		start := 0
		for i := 0; i <= len(body); i++ {
			if i < len(body) && body[i] != '\n' {
				continue
			}
			for _, cut := range []int{start, (start + i) / 2, i, min(i+1, len(body)), min(i+2, len(body))} {
				checkResume(t, path, body, cut)
			}
			start = i + 1
		}
	}
}

func FuzzResumeEqualsFullScan(f *testing.F) {
	for _, s := range resumeSeeds() {
		f.Add(s, uint16(len(s)/2))
	}
	f.Fuzz(func(t *testing.T, body string, cut uint16) {
		path := filepath.Join(t.TempDir(), "rollout-2026-09-01T10-00-00-"+newID+".jsonl")
		checkResume(t, path, body, int(cut)%(len(body)+1))
	})
}

// A rollout the scan did not read (its fingerprint matched) keeps its state; a
// removed one loses it; one under the size threshold gets none.
func TestScanKeepsStatesOfUnreadRollouts(t *testing.T) {
	home := t.TempDir()
	a := &Adapter{Home: home}
	other := "01a0aecd-81ba-7e52-943a-8a2126cc4f99"
	kept := writeRollout(t, home, "rollout-2026-09-01T10-00-00-"+newID+".jsonl", eventRollout(newID, "")...)
	gone := writeRollout(t, home, "rollout-2026-09-01T11-00-00-"+other+".jsonl", eventRollout(other, "")...)
	list := func(known map[string]adapter.Session, prior map[string]adapter.SourceState, min int64) ([]adapter.Session, map[string]adapter.SourceState) {
		src := adapter.NewSources(prior)
		src.Min = min
		got, err := a.ListSessions(context.Background(), adapter.ListOpts{Known: known, Sources: src})
		if err != nil {
			t.Fatal(err)
		}
		return got, src.States()
	}
	if _, states := list(nil, nil, adapter.ResumeMin); len(states) != 0 {
		t.Errorf("states for rollouts under %d bytes: %v", adapter.ResumeMin, states)
	}
	first, states := list(nil, nil, 0)
	if len(states) != 2 || states[kept].Off == 0 {
		t.Fatalf("states = %v", states)
	}
	known := map[string]adapter.Session{}
	for _, s := range first {
		known[s.SourcePath] = s
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	_, next := list(known, states, 0)
	if len(next) != 1 || next[kept].Off != states[kept].Off {
		t.Errorf("states after an unread scan = %v, want only the kept rollout's, unchanged", next)
	}
}

// bigRollout writes a rollout of about size bytes: tool output, reasoning and
// a turn every 50 records, the mix an active session grows by.
func bigRollout(b *testing.B, size int) (string, []byte) {
	b.Helper()
	path := filepath.Join(b.TempDir(), "rollout-2026-09-01T10-00-00-"+newID+".jsonl")
	out := strings.Repeat("x", 1800)
	var sb strings.Builder
	sb.WriteString(strings.Join(eventRollout(newID, ""), "\n") + "\n")
	tail := ""
	for i := 0; sb.Len() < size; i++ {
		line := `{"timestamp":"2026-09-01T11:00:00.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"` + out + `"}}` + "\n"
		if i%50 == 0 {
			line = `{"timestamp":"2026-09-01T11:00:00.000Z","type":"event_msg","payload":{"type":"agent_message","message":"step done"}}` + "\n"
		}
		sb.WriteString(line)
		if i < 100 {
			tail += line
		}
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		b.Fatal(err)
	}
	return path, []byte(tail)
}

func BenchmarkRolloutFullScan(b *testing.B) {
	path, _ := bigRollout(b, 80<<20)
	b.ResetTimer()
	for b.Loop() {
		if _, err := scanRollout(context.Background(), path); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRolloutResumeAfter100Lines(b *testing.B) {
	path, more := bigRollout(b, 80<<20)
	_, state, err := resumeRollout(context.Background(), path, nil, adapter.SourceState{}, true)
	if err != nil || state == nil {
		b.Fatal(state, err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := f.Write(more); err != nil {
		b.Fatal(err)
	}
	_ = f.Close()
	b.ResetTimer()
	for b.Loop() {
		if _, _, err := resumeRollout(context.Background(), path, nil, *state, true); err != nil {
			b.Fatal(err)
		}
	}
}
