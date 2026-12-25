// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

// TaskCommand runs one turn headless. The read-only sandbox alone does not
// hold: an auto-reviewed approval, an allow rule in rules/ and every MCP server
// or app run outside it, so reading ignores the user's config and rules.
func (a *Adapter) TaskCommand(o adapter.TaskOptions) (process.Spec, error) {
	bin, _ := a.binary()
	args := []string{"exec", "--json", "--skip-git-repo-check"}
	switch o.Access {
	case adapter.Full:
		args = append(args, "--dangerously-bypass-approvals-and-sandbox")
	case adapter.Write:
		args = append(args, "-c", `approval_policy="never"`, "--sandbox", "workspace-write")
	default:
		model, err := a.taskModel(o.Env)
		if err != nil {
			return process.Spec{}, err
		}
		args = append(args, "-c", `approval_policy="never"`, "--sandbox", "read-only", "--ignore-user-config", "--ignore-rules", "--disable", "plugins", "--disable", "apps")
		args = append(args, model...)
	}
	if o.SessionID != "" {
		args = append(args, "resume", o.SessionID)
	}
	return process.Spec{Cmd: bin, Args: append(args, "-"), Dir: o.Dir}, nil
}

// taskModel carries the model choice over the config a read-only task ignores.
func (a *Adapter) taskModel(env []string) ([]string, error) {
	home := a.Home
	if h, ok := adapter.EnvValue(env, "CODEX_HOME"); ok && h != "" {
		home = h
	}
	var c struct {
		Model    string `toml:"model"`
		Effort   string `toml:"model_reasoning_effort"`
		Provider string `toml:"model_provider"`
	}
	path := filepath.Join(home, "config.toml")
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := toml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.Provider != "" && c.Provider != "openai" {
		return nil, fmt.Errorf("codex uses the provider %q from %s, which a read-only task cannot load; it runs only with --write", c.Provider, path)
	}
	var out []string
	for _, kv := range [][2]string{{"model", c.Model}, {"model_reasoning_effort", c.Effort}} {
		if kv[1] != "" {
			out = append(out, "-c", kv[0]+"="+strconv.Quote(kv[1]))
		}
	}
	return out, nil
}

func (a *Adapter) ParseTaskEvent(line []byte) adapter.TaskEvent {
	var l struct {
		Type     string `json:"type"`
		ThreadID string `json:"thread_id"`
		Message  string `json:"message"`
		Error    struct {
			Message string `json:"message"`
		} `json:"error"`
		Item struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Command string `json:"command"`
			Server  string `json:"server"`
			Tool    string `json:"tool"`
			Query   string `json:"query"`
			Changes []struct {
				Path string `json:"path"`
			} `json:"changes"`
		} `json:"item"`
	}
	if json.Unmarshal(line, &l) != nil {
		return adapter.TaskEvent{}
	}
	ev := adapter.TaskEvent{SessionID: l.ThreadID}
	switch l.Type {
	case "item.started":
		// Told as it starts: a command can run for minutes.
		if l.Item.Type == "command_execution" {
			script := shellScript(l.Item.Command)
			ev.Tool = &adapter.ToolCall{Name: "shell", Summary: script, Command: script}
		}
	case "item.completed":
		switch it := l.Item; it.Type {
		case "agent_message":
			ev.Text = it.Text
		case "mcp_tool_call":
			ev.Tool = &adapter.ToolCall{Name: it.Server + "/" + it.Tool}
		case "web_search":
			ev.Tool = &adapter.ToolCall{Name: "web_search", Summary: it.Query}
		case "file_change":
			tc := adapter.ToolCall{Name: "edit"}
			for _, c := range it.Changes {
				tc.Files = append(tc.Files, c.Path)
			}
			if len(tc.Files) > 0 {
				tc.Summary = tc.Files[0]
			}
			ev.Tool = &tc
		}
	case "turn.completed":
		ev.Done = true
	case "turn.failed":
		if ev.Done, ev.Err = true, l.Error.Message; ev.Err == "" {
			ev.Err = "the turn failed"
		}
	}
	return ev
}

// shellScript is what the user would type: the command without the shell codex
// wraps around it.
func shellScript(command string) string {
	m := shellWrap.FindStringSubmatch(command)
	if m == nil {
		return command
	}
	script := m[1]
	switch n := len(script); {
	case n > 1 && script[0] == '"' && script[n-1] == '"':
		return shellEscapes.Replace(script[1 : n-1])
	case n > 1 && script[0] == '\'' && script[n-1] == '\'':
		return strings.ReplaceAll(script[1:n-1], `'\''`, "'")
	}
	return script
}

var (
	shellWrap    = regexp.MustCompile(`(?s)^(?:\S*/)?(?:ba|z|da)?sh -l?c (.+)$`)
	shellEscapes = strings.NewReplacer(`\"`, `"`, `\\`, `\`, `\$`, `$`, "\\`", "`")
)

var _ adapter.TaskRunner = (*Adapter)(nil)
