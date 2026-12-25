// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package configbundle

import (
	"strings"
	"testing"

	"github.com/maxpill/swrm/internal/store"
)

// OpenCode keeps a server's arguments in command, so keys there must be redacted too.
func TestMCPRedactionCoversCommandArrays(t *testing.T) {
	f := File{Path: prefixVendor + "opencode/mcp", Text: `{"mcp":{
		"pair":{"type":"local","command":["npx","x","--api-key","k1-hidden","--port","8080"]},
		"joined":{"type":"local","command":["npx","x","--api-key=k2-hidden","--token=k3!","--mode=fast"]},
		"dsn":{"type":"local","command":["pg-mcp","postgresql://me:k4-hidden99@db/x"]},
		"ref":{"type":"local","command":["npx","--api-key={env:MY_KEY}","--token","{env:MY_TOKEN}","--key="]}},
		"mcpServers":{"args":{"command":"npx","args":["x","--password=k5!"]}}}`}
	got, n := redactMCPValues(f)
	if n != 5 {
		t.Errorf("redacted %d values, want 5:\n%s", n, got.Text)
	}
	for _, secret := range []string{"k1-", "k2-", "k3!", "k4-", "k5!"} {
		if strings.Contains(got.Text, secret) {
			t.Errorf("%s survived:\n%s", secret, got.Text)
		}
	}
	for _, kept := range []string{`"--port"`, `"8080"`, "--mode=fast", "--api-key=REDACTED[", "--api-key={env:MY_KEY}", `"{env:MY_TOKEN}"`, `"--key="`} {
		if !strings.Contains(got.Text, kept) {
			t.Errorf("%s was redacted or lost:\n%s", kept, got.Text)
		}
	}
	if again, n := redactMCPValues(got); n != 0 || again.Text != got.Text {
		t.Errorf("a second pass replaced %d more:\n%s", n, again.Text)
	}
}

// A file the store refuses to load must not get there through an import: a
// broken policy denies every command, a broken manifest stops sync.
func TestImportRefusesWhatTheStoreWouldNotLoad(t *testing.T) {
	l := store.Layout{Root: t.TempDir()}
	for _, tc := range []struct{ path, body, want string }{
		{l.HookPolicyPath(), "[[rules]]\nid = \"a\"\n", "unknown key rules"},
		{l.HookPolicyPath(), "[[rule]]\nid = \"a\"\ndecision = \"deny\"\nmatch = [\"x *\"]\nmatch_typ = \"regex\"\n", "match_typ"},
		{l.HookPolicyPath(), "[[rule]]\nid = \"a\"\ndecision = \"nope\"\nmatch = [\"x *\"]\n", "not a valid policy"},
		{l.ManifestPath(), "version = 1\n[sync]\none_wya = true\n", "one_wya"},
	} {
		if _, err := validateContent(l, tc.path, []byte(tc.body)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: err = %v, want %q", tc.body, err, tc.want)
		}
	}
	for path, body := range map[string]string{
		l.HookPolicyPath(): "[[rule]]\ndecision = \"deny\"\nmatch = [\"x *\"]\n",
		l.ManifestPath():   "version = 1\n[sync]\none_way = true\n",
	} {
		if _, err := validateContent(l, path, []byte(body)); err != nil {
			t.Errorf("%q: %v", body, err)
		}
	}
}
