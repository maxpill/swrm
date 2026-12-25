// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// write stores the chat the way its CLI does.
func (c chat) write(home string) {
	switch c.cli {
	case "claude":
		c.writeClaude(home)
	case "codex":
		c.writeCodex(home)
	case "opencode":
		c.writeOpenCode(home)
	case "antigravity":
		c.writeAntigravity(home)
	}
}

// at is when step n happened.
func (c chat) at(n int) time.Time {
	return c.start.Add(time.Duration(n) * 20 * time.Second)
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func (c chat) writeClaude(home string) {
	var out []object
	parent := any(nil)
	add := func(kind string, message object) {
		uuid := fmt.Sprintf("%s-%d", c.id[:8], len(out))
		out = append(out, object{
			"type": kind, "uuid": uuid, "parentUuid": parent, "sessionId": c.id, "cwd": c.cwd, "gitBranch": c.branch,
			"timestamp": stamp(c.at(len(out))), "version": "2.1.353", "userType": "external", "entrypoint": "cli",
			"isSidechain": false, "message": message, "requestId": "req-" + uuid,
		})
		parent = uuid
	}
	agent := func(block object) {
		add("assistant", object{
			"role": "assistant", "type": "message", "id": fmt.Sprintf("msg-%s-%d", c.id[:8], len(out)), "model": c.model,
			"content": []object{block}, "usage": object{"input_tokens": c.tokens, "output_tokens": c.tokens / 40},
		})
	}
	tool := func(i int, name, output string, failed bool, input object) {
		call := fmt.Sprintf("toolu_%s%d", c.id[:8], i)
		agent(object{"type": "tool_use", "id": call, "name": name, "input": input})
		add("user", object{"role": "user", "content": []object{{"type": "tool_result", "tool_use_id": call, "content": output, "is_error": failed}}})
	}
	for i, s := range c.steps {
		switch {
		case s.user != "":
			add("user", object{"role": "user", "content": s.user})
		case s.agent != "":
			agent(object{"type": "text", "text": s.agent})
		case s.read != "":
			tool(i, "Read", "", false, object{"file_path": filepath.Join(c.cwd, s.read)})
		case s.run != "":
			tool(i, "Bash", s.output, s.failed, object{"command": s.run, "description": s.why})
		case s.before == "":
			tool(i, "Write", "", false, object{"file_path": filepath.Join(c.cwd, s.edit), "content": s.after})
		default:
			tool(i, "Edit", "", false, object{"file_path": filepath.Join(c.cwd, s.edit), "old_string": s.before, "new_string": s.after})
		}
	}
	dir := strings.NewReplacer("/", "-", ".", "-").Replace(c.cwd)
	writeLines(filepath.Join(home, ".claude", "projects", dir, c.id+".jsonl"), c.at(len(out)), out)
}

func (c chat) writeCodex(home string) {
	var out []object
	add := func(kind string, payload object) {
		out = append(out, object{"timestamp": stamp(c.at(len(out))), "type": kind, "payload": payload})
	}
	add("session_meta", object{
		"id": c.id, "cwd": c.cwd, "originator": "codex_cli", "cli_version": "0.179.0", "model_provider": "openai", "git": object{"branch": c.branch},
	})
	add("turn_context", object{"model": c.model, "cwd": c.cwd})
	message := func(role, kind, text string) {
		add("response_item", object{"type": "message", "role": role, "content": []object{{"type": kind, "text": text}}})
	}
	for i, s := range c.steps {
		call := fmt.Sprintf("call_%d", i)
		shell := func(cmd string) {
			args, err := json.Marshal(object{"command": []string{"bash", "-lc", cmd}})
			must(err)
			add("response_item", object{"type": "function_call", "name": "shell", "arguments": string(args), "call_id": call})
			add("response_item", object{"type": "function_call_output", "call_id": call, "output": s.output})
		}
		switch {
		case s.user != "":
			message("user", "input_text", s.user)
		case s.agent != "":
			message("assistant", "output_text", s.agent)
		case s.read != "":
			shell("cat " + s.read)
		case s.run != "":
			shell(s.run)
		default:
			patch := "*** Begin Patch\n*** Update File: " + filepath.Join(c.cwd, s.edit) + "\n@@\n" + prefixed("-", s.before) + prefixed("+", s.after) + "*** End Patch"
			add("response_item", object{"type": "custom_tool_call", "name": "apply_patch", "call_id": call, "input": patch})
		}
	}
	usage := object{"input_tokens": c.tokens, "output_tokens": c.tokens / 40, "total_tokens": c.tokens + c.tokens/40}
	add("event_msg", object{"type": "token_count", "info": object{"total_token_usage": usage, "last_token_usage": usage}})
	name := "rollout-" + c.start.Format("2006-01-02T15-04-05") + "-" + c.id + ".jsonl"
	writeLines(filepath.Join(home, ".codex", "sessions", c.start.Format("2006/01/02"), name), c.at(len(out)), out)
}

func prefixed(mark, text string) string {
	if text == "" {
		return ""
	}
	return mark + strings.ReplaceAll(strings.TrimSuffix(text, "\n"), "\n", "\n"+mark) + "\n"
}

func (c chat) writeOpenCode(home string) {
	storage := filepath.Join(home, ".local", "share", "opencode", "storage")
	ses := "ses_" + c.id[:8]
	last := c.at(len(c.steps)).UnixMilli()
	writeJSON(filepath.Join(storage, "session", "global", ses+".json"), object{
		"id": ses, "directory": c.cwd, "title": c.title(), "time": object{"created": c.start.UnixMilli(), "updated": last},
	})
	for i, s := range c.steps {
		msg := fmt.Sprintf("msg_%s%02d", c.id[:8], i)
		m := object{"id": msg, "role": "assistant", "modelID": c.model, "time": object{"created": c.at(i).UnixMilli()},
			"tokens": object{"input": c.tokens, "output": c.tokens / 40}}
		part := object{"type": "tool"}
		tool := func(name string, input object) {
			part["tool"], part["state"] = name, object{"status": "completed", "input": input, "output": s.output}
		}
		switch {
		case s.user != "":
			m = object{"id": msg, "role": "user", "time": m["time"]}
			part = object{"type": "text", "text": s.user}
		case s.agent != "":
			part = object{"type": "text", "text": s.agent}
		case s.read != "":
			tool("read", object{"filePath": filepath.Join(c.cwd, s.read)})
		case s.run != "":
			tool("bash", object{"command": s.run, "description": s.why})
		default:
			tool("edit", object{"filePath": filepath.Join(c.cwd, s.edit), "oldString": s.before, "newString": s.after})
		}
		writeJSON(filepath.Join(storage, "message", ses, msg+".json"), m)
		writeJSON(filepath.Join(storage, "part", msg, "prt_1.json"), part)
	}
}

// writeAntigravity builds agy's database of protobuf steps, field by field as
// internal/adapter/antigravity reads them.
func (c chat) writeAntigravity(home string) {
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	path := filepath.Join(root, "conversations", c.id+".db")
	must(os.MkdirAll(filepath.Dir(path), 0o755))
	db, err := sql.Open("sqlite", path)
	must(err)
	exec := func(query string, args ...any) {
		_, err := db.Exec(query, args...)
		must(err)
	}
	exec("create table steps (idx integer primary key, step_type integer not null default 0, step_payload blob)")
	exec("create table gen_metadata (idx integer primary key, data blob, size integer)")
	exec("create table trajectory_metadata_blob (id text default 'main' primary key, data blob)")
	exec("insert into trajectory_metadata_blob (data) values (?)", pbBytes(1, pbString(4, c.branch)))
	for i, s := range c.steps {
		meta := pbBytes(1, pbInt(1, int(c.at(i).Unix())))
		typ, body := 132, []byte(nil)
		tool := func(name string, args object) {
			data, err := json.Marshal(args)
			must(err)
			meta = append(meta, pbBytes(4, append(append(pbString(1, "call"), pbString(2, name)...), pbBytes(3, data)...))...)
			body = pbBytes(140, pbBytes(2, pbString(1, s.output)))
		}
		switch {
		case s.user != "":
			typ, body = 14, pbBytes(19, pbString(2, s.user))
		case s.agent != "":
			typ, body = 15, pbBytes(20, append(pbString(1, s.agent), pbString(8, s.agent)...))
		case s.read != "":
			tool("view_file", object{"AbsolutePath": filepath.Join(c.cwd, s.read)})
		case s.run != "":
			tool("run_command", object{"CommandLine": s.run, "Cwd": c.cwd})
		default:
			tool("edit_file", object{"Path": filepath.Join(c.cwd, s.edit), "Target": s.before, "Replacement": s.after})
		}
		exec("insert into steps values (?, ?, ?)", i, typ, append(append(pbInt(1, typ), pbBytes(5, meta)...), body...))
	}
	usage := append(append(pbInt(2, c.tokens), pbInt(3, c.tokens/40)...), pbString(7, c.id)...)
	gen := append(pbBytes(1, append(pbBytes(4, usage), pbString(19, c.model)...)), pbBytes(3, pbString(28, c.model))...)
	exec("insert into gen_metadata values (0, ?, ?)", gen, len(gen))
	must(db.Close())
	last := c.at(len(c.steps))
	must(os.Chtimes(path, last, last))

	history := filepath.Join(root, "history.jsonl")
	old, _ := os.ReadFile(history)
	line, err := json.Marshal(object{"display": c.title(), "timestamp": last.UnixMilli(), "workspace": c.cwd, "conversationId": c.id})
	must(err)
	writeText(history, string(old)+string(line)+"\n")
}

func pbInt(field, v int) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(nil, uint64(field)<<3), uint64(v))
}

func pbBytes(field int, b []byte) []byte {
	out := binary.AppendUvarint(binary.AppendUvarint(nil, uint64(field)<<3|2), uint64(len(b)))
	return append(out, b...)
}

func pbString(field int, s string) []byte { return pbBytes(field, []byte(s)) }
