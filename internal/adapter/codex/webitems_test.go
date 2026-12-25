// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"encoding/json"
	"strings"
	"testing"
)

func itemCall(t *testing.T, raw string) (string, string, string, bool) {
	t.Helper()
	var it completedItem
	if err := json.Unmarshal([]byte(raw), &it); err != nil {
		t.Fatal(err)
	}
	tc, ok := it.toolCall()
	return tc.Name, tc.Summary, tc.Output, ok
}

func TestWebSearchShowsItsResults(t *testing.T) {
	for _, raw := range []string{
		`{"type":"webSearch","query":"go sqlite","results":[{"title":"modernc\u001b]52;c;x\u0007 sqlite","url":"https://pkg.go.dev/modernc.org/sqlite","snippet":"s"},{"title":"Other","url":"https://x.test"}]}`,
		`{"type":"Extension","kind":"web.search","query":"go sqlite","results":[{"title":"modernc\u001b]52;c;x\u0007 sqlite","url":"https://pkg.go.dev/modernc.org/sqlite"},{"title":"Other","url":"https://x.test"}]}`,
	} {
		name, sum, out, ok := itemCall(t, raw)
		if !ok || name != "web_search" || sum != "go sqlite" {
			t.Fatalf("%s %q %v", name, sum, ok)
		}
		lines := strings.Split(out, "\n")
		if len(lines) != 2 || lines[1] != "Other — https://x.test" || strings.ContainsAny(out, "\x1b\x07") {
			t.Errorf("output = %q", out)
		}
	}
	if _, _, out, ok := itemCall(t, `{"type":"webSearch","query":"q","results":null}`); !ok || out != "" {
		t.Errorf("no results: %q %v", out, ok)
	}
}

func TestHistoryShowsStartedSubAgentsAndImages(t *testing.T) {
	name, sum, _, ok := itemCall(t, `{"type":"subAgentActivity","kind":"started","agentPath":"/root/learn_baseline"}`)
	if !ok || name != "spawn_agent" || sum != "/root/learn_baseline" {
		t.Errorf("started: %s %q %v", name, sum, ok)
	}
	if _, _, _, ok := itemCall(t, `{"type":"subAgentActivity","kind":"completed","agentPath":"/root/x"}`); ok {
		t.Error("only a start is a call")
	}
	name, sum, _, ok = itemCall(t, `{"type":"imageGeneration","savedPath":"/home/u/.codex/generated_images/a.png","revisedPrompt":"a red fox"}`)
	if !ok || name != "generate_image" || sum != "/home/u/.codex/generated_images/a.png" {
		t.Errorf("image: %s %q %v", name, sum, ok)
	}
}
