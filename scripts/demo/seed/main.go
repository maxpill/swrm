// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Command seed fills a temporary home with made-up sessions, config and stub
// CLIs, so the recordings in docs/assets show no real conversation.
//
//	seed <home>                 write everything
//	seed live <home> <pid>...   mark the first sessions as open in these processes
//	seed agent <home> <cli>     play one agent of a race in the current folder
//	seed settle <home>          let the race look nine minutes old
//	seed loop <home>            write two loops and keep one running
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type object = map[string]any

func main() {
	args := os.Args[1:]
	switch {
	case len(args) == 1:
		seed(args[0])
	case len(args) > 2 && args[0] == "live":
		live(args[1], args[2:])
	case len(args) == 3 && args[0] == "agent":
		runAgent(args[1], args[2])
	case len(args) == 2 && args[0] == "settle":
		settle(args[1])
	case len(args) == 2 && args[0] == "loop":
		loops(args[1])
	default:
		log.Fatal("usage: seed <home> | live <home> <pid>... | agent <home> <cli> | settle <home> | loop <home>")
	}
}

func seed(home string) {
	for i, c := range allChats() {
		c.id = fmt.Sprintf("%08d-aaaa-4bbb-8ccc-dddddddddddd", i+1)
		c.cwd = filepath.Join(home, "code", c.project)
		c.start = time.Now().Add(-c.ago)
		must(os.MkdirAll(c.cwd, 0o755))
		c.write(home)
	}
	writeStubs(home)
	writeConfig(home)
	writeSlugRepo(filepath.Join(home, "code", "slug"))
}

// live writes the record Claude Code keeps while a session runs.
func live(home string, pids []string) {
	states := []object{
		{"status": "waiting", "waitingFor": "permission prompt"},
		{"status": "busy"},
		{"status": "idle"},
	}
	open := 0
	for i, c := range allChats() {
		if c.cli != "claude" || open == len(pids) || open == len(states) {
			continue
		}
		pid, err := strconv.Atoi(pids[open])
		must(err)
		rec := states[open]
		open++
		now := time.Now()
		rec["pid"], rec["sessionId"], rec["cwd"] = pid, fmt.Sprintf("%08d-aaaa-4bbb-8ccc-dddddddddddd", i+1), filepath.Join(home, "code", c.project)
		rec["startedAt"], rec["statusUpdatedAt"] = now.UnixMilli(), now.Add(-time.Duration(open)*70*time.Second).UnixMilli()
		writeJSON(filepath.Join(home, ".claude", "sessions", pids[open-1]+".json"), rec)
	}
}

func writeStubs(home string) {
	bin := filepath.Join(home, "bin")
	must(os.MkdirAll(bin, 0o755))
	stub := func(name, body string) {
		must(os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755))
	}
	reset := time.Now().Add(3 * time.Hour).Format("3pm")
	week := time.Now().AddDate(0, 0, 4).Format("Jan 2 at 3pm")
	// A CLI answers what swrm asks it; started in a race's worktree it plays the agent.
	cli := func(name, version, answers string) {
		stub(name, "case \"$*\" in\n*--version*) echo '"+version+"' ;;\n"+answers+
			"*) case \"$PWD\" in */race/*) exec '"+home+"/lib/seed' agent '"+home+"' "+name+" ;; esac ;;\nesac\n")
	}
	cli("claude", "2.1.353 (Claude Code)", `'auth status --json')
  who=sam@example.com plan=max; case "$CLAUDE_CONFIG_DIR" in */work) who=sam@acme.example plan=team ;; esac
  echo "{\"loggedIn\":true,\"authMethod\":\"claude.ai\",\"email\":\"$who\",\"orgId\":\"$who\",\"subscriptionType\":\"$plan\"}" ;;
*/usage*)
  s=38 w=61; case "$CLAUDE_CONFIG_DIR" in */work) s=12 w=27 ;; esac
  echo "Current session: $s% used · resets `+reset+`"; echo "Current week (all models): $w% used · resets `+week+`" ;;
`)
	cli("codex", "codex-cli 0.179.0", "'login status') echo 'Logged in using ChatGPT' >&2 ;;\n")
	cli("agy", "1.6.0", "'login --status') echo 'Signed in as sam@example.com (Google OAuth).' >&2 ;;\n")
	cli("opencode", "2.5.1", "'auth list'*) echo '[{\"id\":\"zai\",\"name\":\"Z.ai\",\"connections\":[{\"type\":\"credential\"}]}]' ;;\n*stats*) exit 1 ;;\n")
	cli("cursor-agent", "2026.10.01", "")
	// The real osascript would open tabs in the terminal of whoever records.
	stub("osascript", "launcher=$(grep -o \"/[^ '\\\"]*swrm-tab-[^ '\\\"]*\\.sh\" | head -1)\n"+
		"[ -z \"$launcher\" ] || /bin/sh \"$launcher\" >/dev/null 2>&1 &\n")
}

func writeConfig(home string) {
	text := func(path, body string) { writeText(filepath.Join(home, path), body) }
	text(".claude/CLAUDE.md", "# House rules\n\n- Run the tests before you say it is done.\n- Small commits, one topic each.\n")
	for name, about := range map[string]string{
		"code-review": "Review a diff for bugs before it is merged", "release-notes": "Write release notes from the git log",
		"sql-migrations": "Write migrations that are safe to run twice",
	} {
		text(".claude/skills/"+name+"/SKILL.md", "---\nname: "+name+"\ndescription: "+about+"\n---\n\n"+about+".\n")
	}
	text(".claude/commands/ship.md", "---\ndescription: Test, commit and push\n---\n\nRun the tests, then commit and push.\n")
	text(".claude/agents/reviewer.md", "---\nname: reviewer\ndescription: Reads a diff and looks for bugs\n---\n\nYou review code.\n")
	text(".claude.json", `{"hasCompletedOnboarding":true,"oauthAccount":{"emailAddress":"sam@example.com"},"mcpServers":{"docs":{"type":"http","url":"https://mcp.example.com/docs"}}}`)
	text(".codex/config.toml", "model = \"gpt-6.2-sol\"\n\n[mcp_servers.search]\ncommand = \"npx\"\nargs = [\"-y\", \"example-search-mcp\"]\n")
	claims, err := json.Marshal(object{"email": "sam@example.com", "https://api.openai.com/auth": object{"chatgpt_plan_type": "pro", "chatgpt_account_id": "demo"}})
	must(err)
	writeJSON(filepath.Join(home, ".codex/auth.json"), object{"tokens": object{"id_token": "e30." + base64.RawURLEncoding.EncodeToString(claims) + ".e30"}})
	text(".gemini/antigravity-cli/settings.json", `{"model":"Gemini 4 Argon"}`)
	// Rates per token from the public LiteLLM table.
	rate := func(in, out, read float64) object {
		return object{"input_cost_per_token": in, "output_cost_per_token": out, "cache_read_input_token_cost": read}
	}
	writeJSON(filepath.Join(home, ".config/swrm/cache/litellm-prices.json"), object{
		"claude-opus-5-5": rate(4e-6, 2e-5, 2e-7), "claude-sonnet-5-5": rate(2e-6, 1e-5, 1e-7), "gpt-6.2-sol": rate(2e-6, 1e-5, 1e-7),
		"glm-5.3": rate(1.4e-6, 4.4e-6, 2.6e-7), "gemini-4-argon": rate(4e-6, 2e-5, 2e-7),
	})
}

func writeText(path, body string) {
	must(os.MkdirAll(filepath.Dir(path), 0o755))
	must(os.WriteFile(path, []byte(body), 0o644))
}

func writeJSON(path string, v any) {
	data, err := json.Marshal(v)
	must(err)
	writeText(path, string(data))
}

func writeLines(path string, at time.Time, lines []object) {
	var b strings.Builder
	for _, l := range lines {
		data, err := json.Marshal(l)
		must(err)
		b.Write(data)
		b.WriteByte('\n')
	}
	writeText(path, b.String())
	must(os.Chtimes(path, at, at))
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
