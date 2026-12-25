// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

// fakeTask answers a headless turn in the event shapes the real CLIs print
// (recorded in the adapters' testdata/task.jsonl). The answer says what it was
// asked and how, so a test sees the prompt, the resumed id and the mode. A
// prompt that begins with "sleep" keeps a child running for a minute before it
// answers and leaves its process id in the folder.
func fakeTask(cli string, args []string) bool {
	line := strings.Join(args, " ")
	after := func(flag, fallback string) string {
		if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return fallback
	}
	var id, mode string
	switch {
	case cli == "claude" && strings.HasPrefix(line, "-p --output-format stream-json"):
		id, mode = after("--resume", "fake-session-1"), after("--permission-mode", "read")
	case cli == "codex" && strings.HasPrefix(line, "exec --json"):
		id, mode = after("resume", "fake-thread-1"), after("--sandbox", "")
	case cli == "agy" && strings.HasPrefix(line, "--output-format stream-json"):
		id, mode = after("--conversation", "fake-conv-1"), after("--mode", "")
	case cli == "opencode" && line == "--version":
		fmt.Println("2.5.1")
		return true
	case cli == "opencode" && strings.HasPrefix(line, "run --standalone --auto --format json"):
		id, mode = after("--session", "ses_fake1"), "full"
	default:
		return false
	}
	if slices.Contains(args, "--dangerously-skip-permissions") || slices.Contains(args, "--dangerously-bypass-approvals-and-sandbox") {
		mode = "full"
	}
	prompt, _ := io.ReadAll(os.Stdin)
	if cli == "claude" {
		emit(obj{"type": "system", "subtype": "init", "session_id": id})
		emit(obj{"type": "assistant", "session_id": id, "message": obj{"content": []obj{{"type": "tool_use", "name": "Read", "input": obj{"file_path": "a.go"}}}}})
	}
	if strings.HasPrefix(string(prompt), "sleep") {
		child := exec.Command("sleep", "60")
		if err := child.Start(); err == nil {
			_ = os.WriteFile("sleep.pid", []byte(strconv.Itoa(child.Process.Pid)), 0o600)
			_ = child.Wait()
		}
	}
	answer := cli + " " + id + " " + mode + ": " + string(prompt)
	switch cli {
	case "claude":
		emit(obj{"type": "result", "subtype": "success", "is_error": false, "session_id": id, "result": answer})
	case "codex":
		emit(obj{"type": "thread.started", "thread_id": id})
		emit(obj{"type": "item.completed", "item": obj{"type": "agent_message", "text": answer}})
		emit(obj{"type": "turn.completed"})
	case "agy":
		emit(obj{"event": "init", "conversation_id": id})
		emit(obj{"event": "result", "result": obj{"conversation_id": id, "status": "SUCCESS", "response": answer}})
	case "opencode":
		emit(obj{"type": "text", "sessionID": id, "part": obj{"type": "text", "text": answer}})
		emit(obj{"type": "step_finish", "sessionID": id, "part": obj{"type": "step-finish", "reason": "stop"}})
	}
	return true
}
