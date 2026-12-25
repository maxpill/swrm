// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package live

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/adapter"
)

type fake struct {
	adapter.Adapter
	id  string
	ss  []adapter.LiveSession
	err error
	bad bool
}

func (f fake) Info() adapter.CLIInfo { return adapter.CLIInfo{ID: f.id} }
func (f fake) Live(context.Context, []adapter.Process) ([]adapter.LiveSession, error) {
	if f.bad {
		panic("boom")
	}
	return f.ss, f.err
}

func TestReadRanksAndKeepsWhatItCould(t *testing.T) {
	ss := []adapter.LiveSession{{ID: "idle", State: adapter.LiveIdle}, {ID: "work", State: adapter.LiveWorking}, {ID: "wait", State: adapter.LiveWaiting}}
	got, err := read(t.Context(), []adapter.Adapter{fake{id: "a", ss: ss}, fake{id: "b", err: errors.New("locked")}, fake{id: "c", bad: true}}, nil)
	if len(got) != 3 || got[0].ID != "wait" || got[2].ID != "idle" {
		t.Errorf("order = %+v", got)
	}
	if err == nil || !strings.Contains(err.Error(), "locked") || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v", err)
	}
}

func TestFinished(t *testing.T) {
	t0 := time.Now()
	at := func(id string, st adapter.LiveState, d time.Duration) adapter.LiveSession {
		return adapter.LiveSession{CLI: "x", ID: id, State: st, Since: t0.Add(d)}
	}
	before := ByKey([]adapter.LiveSession{at("long", "working", 0), at("quick", "working", 0), at("ask", "working", 0), at("was", "idle", 0), at("gone", "working", 0)})
	after := ByKey([]adapter.LiveSession{at("long", "idle", time.Minute), at("quick", "idle", 2*time.Second), at("ask", "waiting", time.Second), at("was", "waiting", 0), at("new", "idle", 0)})
	var ids []string
	for _, s := range Finished(before, after) {
		ids = append(ids, s.ID)
	}
	if strings.Join(ids, ",") != "ask,long" {
		t.Errorf("finished = %v", ids)
	}
	if got := Finished(nil, after); len(got) != 0 {
		t.Errorf("the first read reports %v", got)
	}
}

func TestNoticeAndQuoteStayInsideTheScript(t *testing.T) {
	head, body := Notice(adapter.LiveSession{CLI: "claude", ID: "i", Cwd: "/w/swrm", State: adapter.LiveWaiting, Reason: "input needed"}, "a\n\x1b[31m\"b\\")
	if head != "claude needs you · swrm" || strings.ContainsAny(body, "\n\x1b") {
		t.Errorf("%q / %q", head, body)
	}
	if q := quote(`a" & do shell script "x\`); q != `"a\" & do shell script \"x\\"` {
		t.Errorf("quote = %s", q)
	}
}

func TestClaimNotifierIsExclusive(t *testing.T) {
	t.Setenv("SWRM_HOME", t.TempDir())
	release, ok := ClaimNotifier()
	if !ok {
		t.Fatal("first claim refused")
	}
	if _, again := ClaimNotifier(); again {
		t.Error("two notifiers")
	}
	release()
	if release, ok := ClaimNotifier(); !ok {
		t.Error("the claim outlived its release")
	} else {
		release()
	}
}
