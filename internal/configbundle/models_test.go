// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package configbundle

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/adapter/claude"
	"github.com/maxpill/swrm/internal/adapter/opencode"
)

func TestModelsTravelInABundle(t *testing.T) {
	snapshot := adapter.All()
	t.Cleanup(func() { adapter.Reset(snapshot) })
	adapter.Reset([]adapter.Adapter{claude.New(), opencode.New()})

	source := newHome(t)
	body := "[claude]\nmodel = \"opus\"\neffort = \"high\"\n\n[\"claude@work\"]\nmodel = \"sonnet\"\n"
	write(t, source.ModelsFile(), body, 0o644)
	b, err := Collect(context.Background(), source, "test", false, false, adapterRegistry())
	if err != nil {
		t.Fatal(err)
	}
	target := newHome(t)
	actions, err := Apply(target, b, ApplyOptions{})
	if err != nil || len(actions) != 1 || actions[0].Action != Written {
		t.Fatalf("actions = %+v, %v", actions, err)
	}
	if got, _ := os.ReadFile(target.ModelsFile()); string(got) != body {
		t.Errorf("imported:\n%s", got)
	}

	const path = prefixSwrm + "store/models.toml"
	for _, bad := range []string{"[claude]\nmodle = \"x\"\n", "[opencode]\neffort = \"high\"\n", "[\"claude@\"]\nmodel = \"x\"\n"} {
		fresh := newHome(t)
		actions, err := Apply(fresh, Bundle{Files: []File{{Path: path, Text: bad}}}, ApplyOptions{Force: true})
		if err != nil || actions[0].Action != Failed {
			t.Errorf("%q: %+v, %v", bad, actions, err)
		}
		if _, err := os.Stat(fresh.ModelsFile()); err == nil {
			t.Errorf("%q was written", bad)
		}
	}

	linked := newHome(t)
	outside := filepath.Join(t.TempDir(), "outside.toml")
	write(t, outside, "", 0o644)
	if err := os.Symlink(outside, linked.ModelsFile()); err != nil {
		t.Fatal(err)
	}
	actions, err = Apply(linked, Bundle{Files: []File{{Path: path, Text: body}}}, ApplyOptions{Force: true})
	if err != nil || actions[0].Action != Failed {
		t.Errorf("a link out of the store: %+v, %v", actions, err)
	}
}
