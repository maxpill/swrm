// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/maxpill/swrm/internal/adapter"
)

var codexFuzzSeeds = []string{
	"",
	"model = \"o3\"\n\n[tui]\ntheme = \"dark\"\n\n" + TOMLMarkers.Start + "\n[mcp_servers.\"a\"]\ncommand = \"acmd\"\nargs = [\"x\"]\n" + TOMLMarkers.End + "\n",
	"model = \"o3\"\n\n" + TOMLMarkers.Start + "\n[mcp_servers.\"a\"]\ncommand = \"acmd\"\nargs = [\"x\"]\n\n[hooks.state.\"/Users/x/.codex/hooks.json:pre_tool_use:0:0\"]\ntrusted_hash = \"sha256:abc\"\n" + TOMLMarkers.End + "\n",
	TOMLMarkers.Start + "\n[mcp_servers.\"a\"]\ncommand = \"acmd\"\nargs = [\"x\"]\nstartup_timeout_sec = 30\n\n[mcp_servers.\"a\".env]\nFOO = \"bar\"\n" + TOMLMarkers.End + "\n\n[tui]\ntheme = \"dark\"\n",
	"[tui]\ntheme = \"dark\"\n\n[mcp_servers.\"a\"]\ncommand = \"acmd\"\nargs = [\"x\"]\n\n[mcp_servers.\"old\"]\ncommand = \"oldcmd\"\n" + TOMLMarkers.End + "\n",
	"[tui]\ntheme = \"dark\"\n\n" + TOMLMarkers.Start + "\n[mcp_servers.\"a\"]\ncommand = \"acmd\"\nargs = [\"x\"]\n\n[mcp_servers.\"old\"]\ncommand = \"oldcmd\"\n\n[projects.\"/tmp/x\"]\ntrust_level = \"trusted\"\n",
	"[mcp_servers.user]\ncommand = \"usercmd\"\nstartup_timeout_sec = 20\n\n[mcp_servers.a]\ncommand = \"acmd\"\nargs = [\"x\"]\n\n" + TOMLMarkers.Start + "\n[mcp_servers.\"b\"]\nurl = \"https://b/mcp\"\nbearer_token_env_var = \"B_TOKEN\"\n" + TOMLMarkers.End + "\n",
	"model = \"o3\"\r\n\r\n[tui]\r\ntheme = \"dark\"\r\n\r\n" + TOMLMarkers.Start + "\r\n[mcp_servers.\"a\"]\r\ncommand = \"acmd\"\r\nargs = [\"x\"]\r\n" + TOMLMarkers.End + "\r\n",
	"[[profiles]]\nname = \"p\"\n\n" + TOMLMarkers.Start + "\n[mcp_servers.\"a\"]\ncommand = \"acmd\"\n\n[[skills.config]]\npath = \"/x\"\nenabled = false\n" + TOMLMarkers.End + "\n",
	"model = \"o3\"\n" + TOMLMarkers.Start + "\n[mcp_servers.\"a\"]\ncommand = \"acmd\"\n\n[hooks.state.\"h\"]\ntrusted_hash = \"1\"\n\n[ mcp_servers . \"b\" ] # theirs\nurl = \"https://b/mcp\"\n" + TOMLMarkers.End + "\n",
	"mcp_servers.user.command = \"u\"\n\n[mcp_servers.\"a.b\"]\ncommand = \"ab\"\n\n" + TOMLMarkers.Start + "\n[mcp_servers.\"a\"]\ncommand = \"acmd\"\n" + TOMLMarkers.End + "\n",
	"[mcp_servers.a.env]\nX = \"1\"\n\n" + TOMLMarkers.Start + "\n[mcp_servers.\"a\"]\ncommand = \"acmd\"\n\n[mcp_servers.\"old\"]\ncommand = \"o\"\n\n[mcp_servers.added]\nurl = \"https://n\"\n[mcp_servers.added.env]\nY = \"2\"\n" + TOMLMarkers.End + "\n[mcp_servers.old.tools.t]\nz = 1\n",
}

var codexFuzzServers = map[string]MCPDef{
	"a": {Command: "acmd", Args: []string{"x"}},
	"b": {URL: "https://b/mcp", Env: []string{"B_TOKEN"}},
}

// codexRewrite runs the Codex MCP write on path and returns the file after it.
func codexRewrite(t *testing.T, l Layout, spec adapter.MCPConfigSpec) (string, error) {
	t.Helper()
	_, _, _, err := l.syncMCPCodexTOML(spec, codexFuzzServers, knownServer(&MCPDefs{Servers: codexFuzzServers}, map[string]LockItem{"old": {}}), false)
	data, rerr := os.ReadFile(spec.Path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	return string(data), err
}

// keysAcrossMarkers: a key typed right after a marker belongs to the table across it, a hand edit the block does not model.
func keysAcrossMarkers(in string) bool {
	loose := false
	for _, line := range strings.Split(in, "\n") {
		t := strings.TrimSpace(line)
		switch {
		case t == TOMLMarkers.Start || t == TOMLMarkers.End:
			loose = true
		case strings.HasPrefix(t, "["):
			loose = false
		case loose && t != "" && !strings.HasPrefix(t, "#"):
			return true
		}
	}
	return false
}

// The Codex rewrite never breaks the file, never changes a value outside mcp_servers, and settles in one run.
func FuzzCodexTOMLRewrite(f *testing.F) {
	for _, s := range codexFuzzSeeds {
		f.Add(s)
	}
	// One store for all inputs: a fresh store per input makes fsync dominate the run.
	root := f.TempDir()
	l := Layout{Root: filepath.Join(root, "store")}
	spec := adapter.MCPConfigSpec{Path: filepath.Join(root, "config.toml"), Format: adapter.MCPTOMLTable, ServersKey: "mcp_servers"}
	lock := &Lock{}
	lock.SetBaseline("codex", "mcp", spec.Path, map[string]LockItem{"a": {}, "old": {}})
	if err := lock.Save(l.LockPath()); err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, in string) {
		var before map[string]any
		if toml.Unmarshal([]byte(in), &before) != nil || keysAcrossMarkers(in) {
			t.Skip()
		}
		if err := os.RemoveAll(l.BackupsDir()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(spec.Path, []byte(in), 0o644); err != nil {
			t.Fatal(err)
		}

		out, err := codexRewrite(t, l, spec)
		if err != nil {
			if out != in {
				t.Fatalf("a failed rewrite changed the file: %v\nin:\n%s\nout:\n%s", err, in, out)
			}
			return
		}
		var after map[string]any
		if err := toml.Unmarshal([]byte(out), &after); err != nil {
			t.Fatalf("output does not parse: %v\nin:\n%q\nout:\n%q", err, in, out)
		}
		delete(before, "mcp_servers")
		delete(after, "mcp_servers")
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("values outside mcp_servers changed\nin:\n%q\nout:\n%q\nbefore %v\nafter  %v", in, out, before, after)
		}
		again, err := codexRewrite(t, l, spec)
		if err != nil || again != out {
			t.Fatalf("second run is not a no-op: %v\nfirst:\n%q\nsecond:\n%q", err, out, again)
		}
		if _, sc := findMarker(out, TOMLMarkers.Start); sc > 1 {
			t.Fatalf("more than one block:\n%q", out)
		}
		if _, ec := findMarker(out, TOMLMarkers.End); ec > 1 {
			t.Fatalf("more than one block:\n%q", out)
		}
	})
}
