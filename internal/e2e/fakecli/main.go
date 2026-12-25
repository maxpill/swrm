// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Command fakecli impersonates the agentic CLIs swrm drives, so the drivers
// can be tested against a real subprocess.
//
// A strings.Reader cannot reproduce what breaks drivers: pipes that close mid-message,
// processes that exit non-zero, output in fragments, and a backend that says nothing at all.
//
// Usage: fakecli -protocol <name> [-scenario <name>] [CLI's own args…]
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// protocolForName maps the name the binary was invoked as to a protocol, so
// tests can just symlink it as `claude`, `codex`, … onto PATH and let the
// drivers' own exec.LookPath find it.
var protocolForName = map[string]string{
	"claude":       "claude",
	"codex":        "codex-exec",
	"cursor-agent": "cursor",
	"opencode":     "opencode",
	"agy":          "agy",
}

func main() {
	// gh is a supporting tool rather than an agent protocol: it records how it
	// was called and answers with the shape the real one would.
	if filepath.Base(os.Args[0]) == "gh" {
		fakeGH(os.Args[1:])
		return
	}
	if fakeLogin(filepath.Base(os.Args[0]), os.Args[1:]) {
		return
	}
	if fakeTask(filepath.Base(os.Args[0]), os.Args[1:]) {
		return
	}
	defaultProto := "claude"
	if p, ok := protocolForName[filepath.Base(os.Args[0])]; ok {
		defaultProto = p
	}
	protocol := flag.String("protocol", defaultProto, "claude|codex-exec|cursor|opencode|agy")
	// Env, not a flag, because the driver builds the argv — a test can only
	// influence the subprocess through the environment.
	defaultScenario := os.Getenv("SWRM_FAKE_SCENARIO")
	if defaultScenario == "" {
		defaultScenario = "ok"
	}
	scenario := flag.String("scenario", defaultScenario, "ok|silent|crash|flood|partial|slow|garbage")

	// The drivers pass their own flags (-p, --output-format, …); ignore
	// anything unrecognised rather than exiting 2 on it.
	flag.CommandLine.Init(os.Args[0], flag.ContinueOnError)
	flag.CommandLine.SetOutput(io.Discard)
	_ = flag.CommandLine.Parse(os.Args[1:])

	switch *protocol {
	case "claude":
		claudeStreamJSON(*scenario)
	case "codex-exec":
		codexExec(*scenario)
	case "cursor":
		cursorStream(*scenario)
	case "opencode":
		opencodeRun(*scenario)
	case "agy":
		agyStream(*scenario)
	default:
		fmt.Fprintf(os.Stderr, "unknown protocol %q\n", *protocol)
		os.Exit(2)
	}
}

// emit writes one NDJSON line, flushing so the reader sees it immediately —
// buffering here would hide streaming bugs.
func emit(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(data))
	_ = os.Stdout.Sync()
}

type obj = map[string]any

// applyScenario handles the failure modes that are protocol-independent.
// Returns false when the scenario has already ended the process's useful
// life and the caller should stop.
func applyScenario(scenario string) bool {
	switch scenario {
	case "silent":
		// Exits cleanly having produced nothing, as agy does.
		os.Exit(0)
	case "crash":
		fmt.Fprintln(os.Stderr, "fatal: backend exploded")
		os.Exit(1)
	case "garbage":
		fmt.Println("not json at all")
		fmt.Println("{ unterminated")
		return false
	case "partial":
		// A line that stops mid-JSON, as a killed process leaves behind.
		fmt.Print(`{"type":"assistant","message":{"content":[{"type":"text","tex`)
		os.Exit(1)
	}
	return true
}

// claudeStreamJSON speaks Claude Code's bidirectional stream-json: it reads
// user turns from stdin and answers each one.
func claudeStreamJSON(scenario string) {
	emit(obj{"type": "system", "subtype": "init", "session_id": "fake-session-1"})
	if !applyScenario(scenario) {
		return
	}

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var in obj
		if json.Unmarshal(sc.Bytes(), &in) != nil {
			continue
		}
		if scenario == "flood" {
			// More events than the stream's buffer holds, to prove a
			// consumer that walks away doesn't wedge the producer.
			for i := range 500 {
				emit(obj{"type": "stream_event", "event": obj{
					"type":  "content_block_delta",
					"delta": obj{"type": "text_delta", "text": fmt.Sprintf("chunk%d ", i)},
				}})
			}
		}
		if scenario == "slow" {
			time.Sleep(250 * time.Millisecond)
		}
		emit(obj{"type": "assistant", "message": obj{
			"role": "assistant", "model": "fake-model",
			"content": []obj{{"type": "text", "text": "ok"}},
			"usage":   obj{"input_tokens": 10, "output_tokens": 2},
		}})
		emit(obj{"type": "result", "subtype": "success",
			"session_id": "fake-session-1", "total_cost_usd": 0.0123})
	}
}

func codexExec(scenario string) {
	emit(obj{"type": "thread.started", "thread_id": "fake-thread-1"})
	if !applyScenario(scenario) {
		return
	}
	emit(obj{"type": "turn.started"})
	// The driver looks for item.type "agent_message", not "assistant_message".
	emit(obj{"type": "item.completed", "item": obj{
		"type": "agent_message", "text": "ok",
	}})
	emit(obj{"type": "turn.completed", "usage": obj{
		"input_tokens": 10, "output_tokens": 2,
	}})
}

func cursorStream(scenario string) {
	emit(obj{"type": "system", "subtype": "init", "chat_id": "fake-chat-1"})
	if !applyScenario(scenario) {
		return
	}
	emit(obj{"type": "assistant", "message": obj{
		"content": []obj{{"type": "text", "text": "ok"}},
	}})
	emit(obj{"type": "result", "total_cost_usd": 0.002, "chat_id": "fake-chat-1"})
}

func opencodeRun(scenario string) {
	if !applyScenario(scenario) {
		return
	}
	// OpenCode streams one "part" per event, not a whole message.
	emit(obj{"type": "text", "sessionID": "fake-ses-1",
		"part": obj{"type": "text", "text": "ok"}})
	emit(obj{"type": "step-finish", "sessionID": "fake-ses-1",
		"part": obj{"type": "step-finish", "cost": 0.001,
			"tokens": obj{"input": 10, "output": 2,
				"cache": obj{"read": 0, "write": 0}}}})
}

func agyStream(scenario string) {
	if !applyScenario(scenario) {
		return
	}
	// agy wraps everything in step_update events.
	emit(obj{"event": "init", "conversation_id": "fake-conv-1"})
	emit(obj{"event": "step", "step_update": obj{
		"conversation_id": "fake-conv-1", "state": "ACTIVE",
		"step_type": "agent_response", "text_delta": "ok",
	}})
	emit(obj{"event": "step", "step_update": obj{
		"conversation_id": "fake-conv-1", "state": "DONE",
		"step_type": "STEP_TYPE_MODEL_RESPONSE",
		"usage":     obj{"input_tokens": 10, "output_tokens": 2},
	}})
}
