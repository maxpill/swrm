// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func rolloutMessages(t *testing.T, lines ...string) []adapter.Message {
	t.Helper()
	p := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	msgs, err := (&Adapter{}).Messages(context.Background(), adapter.Session{SourcePath: p})
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

const (
	cxEarly    = `{"timestamp":"2026-08-01T09:00:00Z","type":"response_item","payload":{"type":"function_call","name":"shell_command","arguments":"{\"command\":\"ls\",\"workdir\":\".\"}","call_id":"c0"}}`
	cxOutput   = `{"timestamp":"2026-08-01T09:00:00Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c0","output":"x"}}`
	cxArray    = `{"timestamp":"2026-08-01T09:00:05Z","type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"{\"command\":[\"bash\",\"-lc\",\"go test ./...\"]}","call_id":"c1"}}`
	cxPatch    = `{"timestamp":"2026-08-01T09:00:06Z","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","call_id":"c2","input":"*** Begin Patch\n*** Update File: /p/a.go\n@@\n-x\n+y\n*** Add File: /p/b.go\n+z\n*** End Patch"}}`
	cxTrailing = `{"timestamp":"2026-08-01T09:00:09Z","type":"response_item","payload":{"type":"function_call","name":"apply_patch","arguments":"{\"input\":\"*** Begin Patch\\n*** Delete File: /p/c.go\\n*** End Patch\"}","call_id":"c3"}}`
	cxUserItem = `{"timestamp":"2026-08-01T09:00:04Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"fix it"}]}}`
	cxAsstItem = `{"timestamp":"2026-08-01T09:00:07Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}}`
	cxUserEv   = `{"timestamp":"2026-08-01T09:00:04Z","type":"event_msg","payload":{"type":"user_message","message":"fix it"}}`
	cxAsstEv   = `{"timestamp":"2026-08-01T09:00:07Z","type":"event_msg","payload":{"type":"agent_message","message":"done"}}`
)

func TestMessagesFoldToolActivity(t *testing.T) {
	for name, c := range map[string]struct{ user, asst string }{
		"items":  {cxUserItem, cxAsstItem},
		"events": {cxUserEv, cxAsstEv},
	} {
		t.Run(name, func(t *testing.T) {
			// Both streams are present; the events stream wins when a user event exists.
			all := []string{cxEarly, cxOutput, cxUserItem, cxUserEv, cxArray, cxPatch, cxAsstItem, cxAsstEv, cxTrailing}
			if name == "items" {
				all = []string{cxEarly, cxOutput, c.user, cxArray, cxPatch, c.asst, cxTrailing}
			}
			got := rolloutMessages(t, all...)
			bare := rolloutMessages(t, slices.DeleteFunc(slices.Clone(all), func(l string) bool {
				return strings.Contains(l, "function_call") || strings.Contains(l, "custom_tool_call")
			})...)
			if len(got) != 2 || len(bare) != 2 {
				t.Fatalf("len = %d/%d, want 2", len(got), len(bare))
			}
			for i := range got {
				if got[i].Text != bare[i].Text || got[i].Speaker != bare[i].Speaker {
					t.Errorf("message %d differs: %#v vs %#v", i, got[i], bare[i])
				}
			}
			wantAnchors := map[string][2]string{"items": {"line:2", "line:5"}, "events": {"line:3", "line:7"}}[name]
			if got[0].Anchor != wantAnchors[0] || got[1].Anchor != wantAnchors[1] {
				t.Errorf("anchors = %q, %q", got[0].Anchor, got[1].Anchor)
			}
			// Calls made before the first turn stay with it; the reply's own calls are the reply's.
			u, a := got[0].Tools, got[1].Tools
			if len(u) != 1 || u[0].Name != "shell_command" || u[0].Summary != "ls" {
				t.Errorf("first turn tools = %#v", u)
			}
			if len(a) != 3 || a[0].Summary != "go test ./..." || !slices.Equal(a[1].Files, []string{"/p/a.go", "/p/b.go"}) || !slices.Equal(a[2].Files, []string{"/p/c.go"}) {
				t.Errorf("reply tools = %#v", a)
			}
		})
	}
}

func TestJSExecWrapperYieldsTheShellCommand(t *testing.T) {
	tc, ok := jsToolCall(`const r = await tools.exec_command({cmd:"go test ./... && echo \"done\"",yield_time_ms:10000});` + "\ntext(r)")
	if !ok || tc.Name != "exec_command" || tc.Summary != `go test ./... && echo "done"` {
		t.Fatalf("got %+v %v", tc, ok)
	}
	if _, ok := jsToolCall("console.log(1)"); ok {
		t.Fatal("non-tool script matched")
	}
}

// Codex wraps a patch in a JS string literal, so its newlines arrive escaped.
func TestJSWrappedPatchNamesItsFiles(t *testing.T) {
	line := `{"timestamp":"2026-08-01T09:00:06Z","type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c9","input":"const patch = \"*** Begin Patch\\n*** Update File: /p/a.md\\n@@\\n-x \\\"q\\\"\\n+y\\n*** End Patch\";\nawait tools.apply_patch(patch);"}}`
	msgs := rolloutMessages(t, cxUserItem, cxAsstItem, line)
	tools := msgs[len(msgs)-1].Tools
	if len(tools) != 1 || tools[0].Name != "apply_patch" || !slices.Equal(tools[0].Files, []string{"/p/a.md"}) {
		t.Fatalf("got %#v", tools)
	}
}

func TestMessagesToolOutputs(t *testing.T) {
	call := func(typ, id string) string {
		return `{"timestamp":"2026-08-01T09:00:05Z","type":"response_item","payload":{"type":"` + typ + `","name":"shell_command","arguments":"{\"command\":\"ls\"}","input":"x","call_id":"` + id + `"}}`
	}
	out := func(typ, id, output string) string {
		return `{"timestamp":"2026-08-01T09:00:06Z","type":"response_item","payload":{"type":"` + typ + `","call_id":"` + id + `","output":` + output + `}}`
	}
	big := strings.Repeat("x", 20000)
	got := rolloutMessages(t, cxUserItem,
		call("function_call", "a"), out("function_call_output", "a", `"file1\nfile2"`),
		call("custom_tool_call", "b"), out("custom_tool_call_output", "b", `[{"type":"input_text","text":"one"},{"type":"output_text","text":"two"}]`),
		call("function_call", "c"),
		call("function_call", "d"), out("function_call_output", "d", `"`+big+`"`),
		cxAsstItem)
	if len(got) != 2 || len(got[1].Tools) != 4 {
		t.Fatalf("got %+v", got)
	}
	tools := got[1].Tools
	if tools[0].Output != "file1\nfile2" {
		t.Errorf("string output = %q", tools[0].Output)
	}
	if tools[1].Output != "one\ntwo" {
		t.Errorf("array output = %q", tools[1].Output)
	}
	if tools[2].Output != "" {
		t.Errorf("call with no output = %q", tools[2].Output)
	}
	if tools[3].Output != adapter.ClipOutput(big) || len(tools[3].Output) >= len(big) {
		t.Errorf("oversized output not truncated: %d bytes", len(tools[3].Output))
	}
}

func TestCompletedItemsCarryFailuresAndDiffs(t *testing.T) {
	cases := []struct {
		name, item, diff string
		files            int
		failed           bool
	}{
		{"failed command", `{"type":"CommandExecution","command":["sh","-c","false"],"exit_code":1,"status":"failed"}`, "", 0, true},
		{"command", `{"type":"CommandExecution","command":["true"],"exit_code":0,"status":"completed"}`, "", 0, false},
		{"rollout update", `{"type":"FileChange","status":"completed","changes":{"/w/a.go":{"type":"update","unified_diff":"@@ -1,2 +1,2 @@\n a\n-b\n+c\n","move_path":null}}}`, " a\n-b\n+c", 1, false},
		{"rollout add and delete", `{"type":"FileChange","changes":{"/w/b.go":{"type":"delete","content":"old\n"},"/w/a.go":{"type":"add","content":"x\ny\n"}}}`, "*** /w/a.go\n+x\n+y\n*** /w/b.go\n-old", 2, false},
		{"history update", `{"type":"fileChange","changes":[{"path":"/w/a.go","kind":{"type":"update","move_path":null},"diff":"@@ -1 +1 @@\n-b\n+c\n"}]}`, "-b\n+c", 1, false},
		{"history add", `{"type":"fileChange","changes":[{"path":"/w/a.go","kind":{"type":"add"},"diff":"x\n"}]}`, "+x", 1, false},
		{"declined change", `{"type":"FileChange","status":"failed","changes":{"/w/a.go":{"type":"add","content":"x"}}}`, "+x", 1, true},
	}
	for _, c := range cases {
		var it completedItem
		if err := json.Unmarshal([]byte(c.item), &it); err != nil {
			t.Fatal(err)
		}
		tc, ok := it.toolCall()
		if !ok || tc.Failed != c.failed || tc.Diff != c.diff || len(tc.Files) != c.files {
			t.Errorf("%s: %#v", c.name, tc)
		}
	}
}
