//go:build ignore

// Command seed fills a temporary home with made-up sessions and stub CLIs, so
// the demo is recorded without any real conversation.
//
// Usage: go run scripts/demo/seed.go <dir>
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type object = map[string]any

// step is a prompt, a reply or a tool call; exactly one field group is set.
type step struct {
	user, agent string
	tool        string
	input       object
	output      string
	failed      bool
}

type chat struct {
	cli, project, branch, model string
	ago                         time.Duration
	tokens                      int
	steps                       []step
}

var chats = []chat{
	{"claude", "importer", "stream-csv", "claude-opus-5-6", 12 * time.Minute, 90_000, []step{
		{user: "The CSV importer runs out of memory on large files. Make it stream."},
		{agent: "I'll look at how the file is read first."},
		{tool: "Read", input: object{"file_path": "internal/importer/csv.go", "description": "Read the importer"}},
		{agent: "It loads the whole file with `io.ReadAll` and only then splits it into rows. I'll switch it to a row-by-row reader."},
		{tool: "Edit", input: object{
			"file_path":  "internal/importer/csv.go",
			"old_string": "\tdata, err := io.ReadAll(r)\n\tif err != nil {\n\t\treturn err\n\t}\n\trows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()",
			"new_string": "\tcr := csv.NewReader(r)\n\tcr.ReuseRecord = true\n\tfor {\n\t\trow, err := cr.Read()\n\t\tif err == io.EOF {\n\t\t\treturn nil\n\t\t}",
		}},
		{tool: "Bash", input: object{"command": "go test ./internal/importer", "description": "Run the importer tests"},
			output: "--- FAIL: TestImportKeepsRowOrder\n    csv_test.go:41: row 2 = [c d], want [a b]\nFAIL", failed: true},
		{agent: "`ReuseRecord` overwrites the previous row, and one caller keeps a reference to it. I'll copy the row there."},
		{tool: "Edit", input: object{
			"file_path":  "internal/importer/batch.go",
			"old_string": "\tb.rows = append(b.rows, row)",
			"new_string": "\tb.rows = append(b.rows, slices.Clone(row))",
		}},
		{tool: "Bash", input: object{"command": "go test ./...", "description": "Run all tests"}, output: "ok  \texample.com/importer\t0.412s"},
		{agent: "The importer now streams.\n\n| File | Memory before | Memory after |\n| --- | --- | --- |\n| 10 MB | 48 MB | 6 MB |\n| 1 GB | 4.6 GB | 6 MB |\n\nAll tests pass. The row order test caught a reused buffer, which I fixed in `batch.go`."},
	}},
	{"codex", "importer", "main", "gpt-6.2-sol", 50 * time.Minute, 60_000, []step{
		{user: "Review the retry logic in the uploader"},
		{tool: "shell", input: object{"command": []string{"bash", "-lc", "rg -n retry internal/upload"}}, output: "internal/upload/client.go:88: for retry := 0; retry < 5; retry++ {"},
		{agent: "Two problems:\n\n1. It retries on `400`, which can never succeed.\n2. The delay has no jitter, so all workers retry at the same moment."},
	}},
	{"claude", "website", "main", "claude-sonnet-5-6", 3 * time.Hour, 40_000, []step{
		{user: "Add a dark theme that follows the system setting"},
		{agent: "Done. The theme uses `prefers-color-scheme`, and the toggle in the footer overrides it."},
	}},
	{"codex", "website", "a11y", "gpt-6.2-sol", 26 * time.Hour, 30_000, []step{
		{user: "Check the forms for accessibility problems"},
		{agent: "Three inputs have no label, and the error text is not announced to a screen reader. I fixed both."},
	}},
	{"claude", "infra", "main", "claude-opus-5-6", 28 * time.Hour, 120_000, []step{
		{user: "Why does the nightly backup take four hours?"},
		{agent: "It copies every file again each night. An incremental backup would copy about 2 GB instead of 900 GB."},
	}},
	{"codex", "importer", "main", "gpt-6.2-sol", 30 * time.Hour, 20_000, []step{
		{user: "Write a changelog entry for version 2.4"},
		{agent: "Added to `CHANGELOG.md` under 2.4.0."},
	}},
	{"claude", "website", "main", "claude-sonnet-5-6", 52 * time.Hour, 25_000, []step{
		{user: "Speed up the image pipeline"},
		{agent: "Images are now resized in parallel. The build went from 74 to 19 seconds."},
	}},
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go run scripts/demo/seed.go <dir>")
	}
	home := os.Args[1]
	for i, c := range chats {
		id := fmt.Sprintf("%08d-aaaa-4bbb-8ccc-dddddddddddd", i+1)
		cwd := filepath.Join(home, "code", c.project)
		must(os.MkdirAll(cwd, 0o755))
		start := time.Now().Add(-c.ago)
		if c.cli == "claude" {
			dir := strings.NewReplacer("/", "-", ".", "-").Replace(cwd)
			write(filepath.Join(home, ".claude", "projects", dir, id+".jsonl"), start, claudeLines(c, id, cwd, start))
		} else {
			name := "rollout-" + start.Format("2006-01-02T15-04-05") + "-" + id + ".jsonl"
			write(filepath.Join(home, ".codex", "sessions", start.Format("2006/01/02"), name), start, codexLines(c, id, cwd, start))
		}
	}
	for name, version := range map[string]string{
		"claude": "2.1.355 (Claude Code)", "codex": "codex-cli 0.180.0", "opencode": "2.5.1", "agy": "1.6.0", "cursor-agent": "2026.10.01",
	} {
		path := filepath.Join(home, "bin", name)
		must(os.MkdirAll(filepath.Dir(path), 0o755))
		must(os.WriteFile(path, []byte("#!/bin/sh\necho '"+version+"'\n"), 0o755))
	}
}

func claudeLines(c chat, id, cwd string, at time.Time) []object {
	var out []object
	parent := any(nil)
	add := func(kind string, message object) {
		n := len(out)
		uuid := fmt.Sprintf("%s-%d", id[:8], n)
		out = append(out, object{
			"type": kind, "uuid": uuid, "parentUuid": parent, "sessionId": id, "cwd": cwd, "gitBranch": c.branch,
			"timestamp": stamp(at, n), "version": "2.1.355", "userType": "external", "entrypoint": "cli",
			"isSidechain": false, "message": message, "requestId": "req-" + uuid,
		})
		parent = uuid
	}
	agent := func(block object) {
		add("assistant", object{
			"role": "assistant", "type": "message", "id": fmt.Sprintf("msg-%s-%d", id[:8], len(out)), "model": c.model,
			"content": []object{block}, "usage": object{"input_tokens": c.tokens, "output_tokens": c.tokens / 40},
		})
	}
	for i, s := range c.steps {
		switch {
		case s.user != "":
			add("user", object{"role": "user", "content": s.user})
		case s.agent != "":
			agent(object{"type": "text", "text": s.agent})
		default:
			call := fmt.Sprintf("toolu_%s%d", id[:8], i)
			agent(object{"type": "tool_use", "id": call, "name": s.tool, "input": s.input})
			add("user", object{"role": "user", "content": []object{
				{"type": "tool_result", "tool_use_id": call, "content": s.output, "is_error": s.failed},
			}})
		}
	}
	return out
}

func codexLines(c chat, id, cwd string, at time.Time) []object {
	var out []object
	add := func(kind string, payload object) {
		out = append(out, object{"timestamp": stamp(at, len(out)), "type": kind, "payload": payload})
	}
	add("session_meta", object{
		"id": id, "cwd": cwd, "originator": "codex_cli", "cli_version": "0.180.0", "model_provider": "openai",
		"git": object{"branch": c.branch},
	})
	add("turn_context", object{"model": c.model, "cwd": cwd})
	message := func(role, kind, text string) {
		add("response_item", object{"type": "message", "role": role, "content": []object{{"type": kind, "text": text}}})
	}
	for i, s := range c.steps {
		switch {
		case s.user != "":
			message("user", "input_text", s.user)
		case s.agent != "":
			message("assistant", "output_text", s.agent)
		default:
			call := fmt.Sprintf("call_%d", i)
			args, err := json.Marshal(s.input)
			must(err)
			add("response_item", object{"type": "function_call", "name": s.tool, "arguments": string(args), "call_id": call})
			add("response_item", object{"type": "function_call_output", "call_id": call, "output": s.output})
		}
	}
	usage := object{"input_tokens": c.tokens, "output_tokens": c.tokens / 40, "total_tokens": c.tokens + c.tokens/40}
	add("event_msg", object{"type": "token_count", "info": object{"total_token_usage": usage, "last_token_usage": usage}})
	return out
}

func stamp(at time.Time, n int) string {
	return at.Add(time.Duration(n) * 20 * time.Second).UTC().Format(time.RFC3339Nano)
}

func write(path string, at time.Time, lines []object) {
	must(os.MkdirAll(filepath.Dir(path), 0o755))
	var b strings.Builder
	for _, l := range lines {
		data, err := json.Marshal(l)
		must(err)
		b.Write(data)
		b.WriteByte('\n')
	}
	must(os.WriteFile(path, []byte(b.String()), 0o644))
	must(os.Chtimes(path, at, at))
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
