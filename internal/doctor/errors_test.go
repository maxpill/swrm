// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package doctor

import (
	"context"
	"os"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/store"
)

func TestMCPChecksFailOnMalformedServersFile(t *testing.T) {
	l := doctorLayout(t)
	if err := os.WriteFile(l.MCPFile(), []byte("[servers\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, targets, _ := jsonTargetWithTavily(t)
	if c := mcpCheck(l, &store.Lock{}, targetsStub{id: "claude", t: targets}, store.PluginContents{}, &store.Manifest{}); c.Status != Fail || c.Detail == "" {
		t.Errorf("mcp = %+v", c)
	}
	if c := mcpCollisionCheck(l, "claude", targets); c.Status != Fail || c.Detail == "" {
		t.Errorf("mcp names = %+v", c)
	}
}

func TestRunReportsUnreadableLock(t *testing.T) {
	l := doctorLayout(t)
	if err := os.MkdirAll(l.LockPath(), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range Run(context.Background(), l) {
		if c.Name == "materialize lock" && c.Status == Warn && c.Detail != "" {
			return
		}
	}
	t.Fatal("no materialize lock row")
}

func TestUndetectedCheckDistinguishesFailedDetectFromMissing(t *testing.T) {
	if c := undetectedCheck(adapter.CLIInfo{ID: "x", Binary: "sh"}, nil); c.Status != Warn {
		t.Errorf("resolvable binary = %+v", c)
	}
	if c := undetectedCheck(adapter.CLIInfo{ID: "x", Binary: "swrm-no-such-binary"}, nil); c.Status != Skip || c.Detail != "not installed" {
		t.Errorf("missing binary = %+v", c)
	}
}
