// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
)

func TestModelCheck(t *testing.T) {
	l := doctorLayout(t)
	path := filepath.Join(t.TempDir(), "settings.json")
	spec := adapter.ModelSpec{Path: path, ModelKey: "model", EffortKey: "effortLevel"}
	stub := detectedStub{targetsStub{id: "claude", t: adapter.ConfigTargets{Models: spec}}, "1"}
	snapshot := adapter.All()
	t.Cleanup(func() { adapter.Reset(snapshot) })
	adapter.Reset([]adapter.Adapter{stub})
	m, lock := &store.Manifest{}, &store.Lock{}
	expect := func(when string, status Status, treatment Treatment, detail string) {
		t.Helper()
		if c := modelCheck(l, lock, "claude", spec, "", m); c.Status != status || c.Treatment != treatment || !strings.Contains(c.Detail, detail) {
			t.Errorf("%s: %+v", when, c)
		}
	}
	expect("nothing set", Skip, TreatmentNone, "not set")
	mustWrite(t, path, `{"model": "opus", "effortLevel": "high"}`)
	expect("never synced", Warn, TreatmentSync, "swrm sync")
	m.Sync.OneWay = true
	expect("one way, not in the store", Skip, TreatmentNone, "not set")
	m.Sync.OneWay = false

	lock = syncStubs(t, l, stub)
	expect("synced", OK, TreatmentNone, "opus, effort high")
	mustWrite(t, path, `{"model": "haiku"}`)
	expect("changed in the CLI", Warn, TreatmentSync, "haiku")
	mustWrite(t, path, `{`)
	expect("unreadable", Warn, TreatmentNone, path)
	mustWrite(t, path, `{"model": 1}`)
	expect("not a string", Skip, TreatmentNone, "left as yours")
	mustWrite(t, l.ModelsFile(), "[claude]\nmodle = \"x\"\n")
	expect("broken store file", Fail, TreatmentNone, "modle")
	if err := os.Remove(l.ModelsFile()); err != nil {
		t.Fatal(err)
	}
	expect("missing store file", Skip, TreatmentNone, "gone")
	if c := modelCheck(l, lock, "claude@work", spec, path, m); c.Status != Skip {
		t.Errorf("a shared settings file: %+v", c)
	}
	if c := modelCheck(l, lock, "cursor", adapter.ModelSpec{}, "", m); c.Status != Skip {
		t.Errorf("unsupported: %+v", c)
	}
}
