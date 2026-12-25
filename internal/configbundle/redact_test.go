// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package configbundle

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRedactCatchesProviderSecrets(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		kind  string
		leaks string // the substring that must be gone
	}{
		{"anthropic", `key = "sk-ant-api03-AAAAAAAAAAAAAAAAAAAAAAAA"`, "anthropic", "sk-ant-api03-AAAAAAAAAAAAAAAAAAAAAAAA"},
		{"openai", `OPENAI="sk-proj-BBBBBBBBBBBBBBBBBBBBBBBBBB"`, "openai", "sk-proj-BBBBBBBBBBBBBBBBBBBBBBBBBB"},
		{"github classic", "ghp_" + strings.Repeat("C", 36), "github", "ghp_" + strings.Repeat("C", 36)},
		{"github fine-grained", "github_pat_" + strings.Repeat("D", 30), "github", "github_pat_" + strings.Repeat("D", 30)},
		{"gitlab", "glpat-" + strings.Repeat("E", 20), "gitlab", "glpat-" + strings.Repeat("E", 20)},
		{"slack", "xoxb-1234567890-abcdefghij", "slack", "xoxb-1234567890-abcdefghij"},
		{"aws", "AKIAIOSFODNN7EXAMPLE", "aws", "AKIAIOSFODNN7EXAMPLE"},
		{"google", "AIza" + strings.Repeat("F", 35), "google", "AIza" + strings.Repeat("F", 35)},
		{
			"jwt",
			"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dBjftJeZ4CVPmB92K27uhbUJU1p1r",
			"jwt",
			"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0",
		},
		{
			"pem",
			"-----BEGIN RSA PRIVATE KEY-----\nMIIBOgIBAAJBAK\n-----END RSA PRIVATE KEY-----",
			"pem",
			"MIIBOgIBAAJBAK",
		},
		{"keyname generic", `auth_token = "9f8e7d6c5b4a3f2e1d"`, "keyname", "9f8e7d6c5b4a3f2e1d"},
		{"keyname json", `"apiKey": "9f8e7d6c5b4a3f2e1d0c"`, "keyname", "9f8e7d6c5b4a3f2e1d0c"},
		{"keyname env", `MY_API_KEY=9f8e7d6c5b4a3f2e1d0c`, "keyname", "9f8e7d6c5b4a3f2e1d0c"},
		{"keyname containing doc words", `api_key = "k9f8e7d6todo5b4a3token2e1d"`, "keyname", "k9f8e7d6todo5b4a3token2e1d"},
		{"bearer literal", `"Authorization": "Bearer 9f8e7d6c5b4a3f2e1d0c"`, "bearer", "9f8e7d6c5b4a3f2e1d0c"},
		{"bearer header", "Authorization: Bearer 9f8e7d6c5b4a3f2e1d0c", "bearer", "9f8e7d6c5b4a3f2e1d0c"},
		{"url userinfo", "postgres://admin:s3cr3tP4ss@db.example.com:5432/app", "userinfo", "s3cr3tP4ss"},
		{"slack app", "xapp-1-A0123456789-1234567890123-abcdef", "slack", "xapp-1-A0123456789-1234567890123-abcdef"},
		{"slack refresh", "xoxe-1-My0xLTEyMzQ1Njc4OTAtYWJj", "slack", "xoxe-1-My0xLTEyMzQ1Njc4OTAtYWJj"},
		{"slack legacy", "xoxa-2-1234567890-abcdefghij", "slack", "xoxa-2-1234567890-abcdefghij"},
		{"slack user refresh", "xoxr-1234567890-abcdefghij", "slack", "xoxr-1234567890-abcdefghij"},
		{"slack webhook", "https://hooks.slack.com/services/T00000000/B00000000/XXXXXXXXXXXXXXXXXXXXXXXX", "slack-webhook", "T00000000/B00000000/XXXXXXXXXXXXXXXXXXXXXXXX"},
		{"stripe", "sk_live_" + strings.Repeat("G", 24), "stripe", "sk_live_" + strings.Repeat("G", 24)},
		{"sentry", "sntrys_eyJpYXQiOjE3MDAwMDAwMDB9_" + strings.Repeat("H", 32), "sentry", strings.Repeat("H", 32)},
		{"tavily", "tvly-" + strings.Repeat("J", 32), "tavily", "tvly-" + strings.Repeat("J", 32)},
		{"hugging face", "hf_" + strings.Repeat("K", 34), "huggingface", "hf_" + strings.Repeat("K", 34)},
		{"aws session", "ASIAIOSFODNN7EXAMPLE", "aws", "ASIAIOSFODNN7EXAMPLE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, found := Redact(c.in)
			if strings.Contains(out, c.leaks) {
				t.Fatalf("secret survived redaction:\n%s", out)
			}
			if !strings.Contains(out, PlaceholderPrefix) {
				t.Fatalf("no placeholder written: %q", out)
			}
			if len(found) == 0 {
				t.Fatal("no findings reported")
			}
			var kinds []string
			for _, f := range found {
				kinds = append(kinds, f.Kind)
			}
			if !contains(kinds, c.kind) {
				t.Fatalf("kind %q not reported, got %v", c.kind, kinds)
			}
		})
	}
}

// Over-redaction silently corrupts an imported skill, so the things that must
// NOT be touched matter as much as the things that must.
func TestRedactLeavesDocumentationAlone(t *testing.T) {
	cases := []struct {
		name string
		in   string
	}{
		{"prose", "You will need an API key for this. The api key is required."},
		{"placeholder value", `api_key = "your-key-here"`},
		{"changeme", `password: "changeme"`},
		{"env reference", `env = ["ANTHROPIC_API_KEY"]`},
		{"interpolation", `"apiKey": "${ANTHROPIC_API_KEY}"`},
		{"opencode interpolation", `"environment": {"TOKEN": "{env:GITHUB_TOKEN}"}`},
		{"short value", `password: 1234`},
		{"git sha", "fixed in 3f9a1c2b4e5d6f7a8b9c0d1e2f3a4b5c6d7e8f90"},
		{"uuid", "id: 6c44e648-40cc-49ec-b276-8d08fdf21b94"},
		{"bare jwt header", "the header eyJhbGciOiJIUzI1NiJ9 is base64"},
		{"long identifier", "func VeryLongExportedIdentifierNameThatKeepsGoingAndGoing() {}"},
		{"short sk", "the sk- prefix marks an OpenAI key"},
		{"kebab task-", "see task-management-orchestrator-workflow-notes for details"},
		{"bearer env", `"Authorization": "Bearer ${GITHUB_TOKEN}"`},
		{"bearer opencode env", `"Authorization": "Bearer {env:GITHUB_TOKEN}"`},
		{"env var name", `bearer_token_env_var = "GITHUB_PERSONAL_ACCESS_TOKEN"`},
		{"keychain reference", `token_ref = "keychain:swrm-claude-work"`},
		{"markdown link", "see [docs](https://example.com/a/very/long/path/to/some/page)"},
		{"command substitution", `TOKEN="$(cat ~/.devin-gateway/token)"`},
		{"backtick substitution", "TOKEN=\"`cat ~/.devin-gateway/token`\""},
		{"typed parameter", "function normalizeToken(token: string): string {"},
		{"actions expression", "GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}"},
		{"quoted actions expression", `token: "${{ secrets.GITHUB_TOKEN }}"`},
		{"url without password", "postgres://user@localhost:5432/db and https://host:8080/a@b"},
		{"url password reference", "postgres://user:${DB_PASSWORD}@localhost/db"},
		{"url documentation password", "postgres://postgres:postgres@localhost:5432/db or redis://user:pass@localhost"},
		{"hf identifier", "from hf_hub import hf_hub_download"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, found := Redact(c.in)
			if out != c.in {
				t.Fatalf("content was modified:\n got  %q\n want %q", out, c.in)
			}
			if len(found) != 0 {
				t.Fatalf("reported findings on clean content: %v", found)
			}
		})
	}
}

// A placeholder must match none of the patterns, or a second export of an
// already-redacted file would redact the placeholders themselves.
func TestRedactIsIdempotent(t *testing.T) {
	in := `token = "ghp_` + strings.Repeat("A", 36) + `"
key = "sk-ant-api03-` + strings.Repeat("B", 24) + `"
password = "9f8e7d6c5b4a"`
	once, first := Redact(in)
	if len(first) == 0 {
		t.Fatal("expected findings")
	}
	twice, second := Redact(once)
	if twice != once {
		t.Fatalf("second pass changed content:\n%s\n---\n%s", once, twice)
	}
	if len(second) != 0 {
		t.Fatalf("second pass found something to redact: %v", second)
	}
}

func TestRedactAggregatesCountsPerKind(t *testing.T) {
	in := "ghp_" + strings.Repeat("A", 36) + " and ghp_" + strings.Repeat("B", 36)
	_, found := Redact(in)
	if len(found) != 1 {
		t.Fatalf("want one finding, got %v", found)
	}
	if found[0].Kind != "github" || found[0].Count != 2 {
		t.Fatalf("want github:2, got %v", found[0])
	}
}

func FuzzRedact(f *testing.F) {
	f.Add("sk-ant-api03-" + strings.Repeat("A", 24))
	f.Add(`api_key = "your-key-here"`)
	f.Add("-----BEGIN PRIVATE KEY-----\nx\n-----END PRIVATE KEY-----")
	f.Add("token=")
	f.Add("")
	f.Add("password: \xff\xfe")
	f.Fuzz(func(t *testing.T, in string) {
		out, _ := Redact(in)
		if utf8.ValidString(in) && !utf8.ValidString(out) {
			t.Fatalf("valid UTF-8 in, invalid out: %q", out)
		}
		again, found := Redact(out)
		if again != out {
			t.Fatalf("not idempotent:\n%q\n%q", out, again)
		}
		if len(found) != 0 {
			t.Fatalf("second pass found %v in %q", found, out)
		}
	})
}

func contains(hay []string, needle string) bool {
	for _, h := range hay {
		if h == needle {
			return true
		}
	}
	return false
}

// opencode.json may carry comments, which neither parser accepts; shipping it
// as is would ship every literal secret under its mcp env and headers.
func TestUnparsableVendorMCPSnapshotShipsNothing(t *testing.T) {
	f := File{Path: prefixVendor + "opencode/mcp", Text: "{\n  // mine\n  \"mcp\": {\"x\": {\"environment\": {\"K\": \"hunter2hunter2\"}}},\n}\n"}
	got, n := redactMCPValues(f)
	if n == 0 || strings.Contains(got.Text, "hunter2") {
		t.Fatalf("unparsable snapshot shipped: n=%d %q", n, got.Text)
	}
}

// Every JSON value in a file must be walked, not only the first, or a later one ships unredacted.
func TestVendorMCPSnapshotWithTrailingJSONShipsNothing(t *testing.T) {
	f := File{Path: prefixVendor + "claude/mcp", Text: "{\"mcpServers\":{}}\n{\"x\":{\"env\":{\"BRAVE\":\"BSAabcdef1234567890\"}}}\n"}
	got, n := redactMCPValues(f)
	if n == 0 || strings.Contains(got.Text, "BSA") {
		t.Fatalf("trailing value shipped: n=%d %q", n, got.Text)
	}
}

// TOML's [[…]] decodes to []map[string]any, so the walkers must descend into it.
func TestMCPRedactionWalksTOMLArraysOfTables(t *testing.T) {
	text := "[[mcp_servers]]\nname = \"x\"\nargs = [\"--token\", \"argsecret1234\"]\nurl = \"https://h/mcp?key=urlsecret1234\"\n\n[[mcp_servers.env]]\nK = \"envsecret1234\"\n"
	for _, path := range []string{prefixVendor + "codex/mcp", storeMCPPath} {
		got, _ := redactMCPValues(File{Path: path, Text: text})
		for _, secret := range []string{"argsecret1234", "urlsecret1234", "envsecret1234"} {
			if path == storeMCPPath && secret == "envsecret1234" {
				continue // the store's env holds names by design
			}
			if strings.Contains(got.Text, secret) {
				t.Errorf("%s: %s survived:\n%s", path, secret, got.Text)
			}
		}
	}
}

// A credential inline in a server's url or args must not ship in a redacted export or gist.
func TestMCPRedactionCoversURLsAndArgs(t *testing.T) {
	const fc = "fc-1234567890abcdef1234567890abcdef"
	vendor := File{Path: prefixVendor + "claude/mcp", Text: `{"mcpServers":{
		"fire":{"type":"http","url":"https://mcp.firecrawl.dev/` + fc + `/v2/mcp"},
		"q":{"type":"http","url":"https://x.example.com/mcp?transport=sse&key=abcdef1234567890&tavilyApiKey=zzzz9999zzzz#frag"},
		"ref":{"type":"http","url":"https://x.example.com/mcp?api_key=${API_KEY}"},
		"cli":{"command":"npx","args":["-y","some-mcp","--token","s3cr3tvalue12345","--api-key","$KEY","--port","8080"]},
		"pg":{"command":"pg-mcp","args":["postgresql://me:argpass5432@db/x"]},
		"auth":{"type":"http","url":"https://me:dbpass9876@x.example.com/mcp"}}}`}
	store := File{Path: storeMCPPath, Text: "[servers.cli]\ncommand = \"npx\"\nargs = [\"--api-key\", \"abcdef1234567890\"]\nenv = [\"OTHER_KEY\"]\n"}

	b := Bundle{Files: []File{store}, Vendor: []File{vendor}}
	for _, group := range [][]File{b.Files, b.Vendor} {
		for i, f := range group {
			f, _ = redactMCPValues(f)
			f.Text, _ = Redact(f.Text)
			group[i] = f
		}
	}
	out := b.Vendor[0].Text + b.Files[0].Text
	for _, secret := range []string{fc, "abcdef1234567890", "zzzz9999zzzz", "s3cr3tvalue12345", "dbpass9876", "argpass5432"} {
		if strings.Contains(out, secret) {
			t.Errorf("%s survived redaction:\n%s", secret, out)
		}
	}
	for _, kept := range []string{"transport=sse", "#frag", "${API_KEY}", `"$KEY"`, `"8080"`, "OTHER_KEY", "https://mcp.firecrawl.dev/"} {
		if !strings.Contains(out, kept) {
			t.Errorf("%s was redacted or lost:\n%s", kept, out)
		}
	}
}

func TestRedactKeynameValueShapes(t *testing.T) {
	keep := []string{
		`api_key = os.environ["OPENAI_API_KEY"]`,
		`token: Optional[str]`,
		`{"max_tokens": 100000000}`,
		`tokenizer: sentencepiece-base`,
		`secret: process.env.JWT_SECRET,`,
		`token = ${MY_TOKEN_VALUE}`,
		`"api_key": "{env:MY_API_KEY}"`,
	}
	for _, in := range keep {
		if out, _ := Redact(in); out != in {
			t.Errorf("false positive: %q -> %q", in, out)
		}
	}
	redact := []struct{ in, leak string }{
		{`export FOO_TOKEN='abcd1234efghijkl'`, "abcd1234efghijkl"},
		{`token = 'abcd1234efghijkl'`, "abcd1234efghijkl"},
		{`password = "$ecretPass1234"`, "$ecretPass1234"},
		{`password = "my long passphrase here"`, "passphrase"},
		{`ANTHROPIC_AUTH_TOKEN=sk-cp-abcdefgh12345678`, "abcdefgh12345678"},
		{`"apiKey": "abcd1234efgh5678"`, "abcd1234efgh5678"},
		{`password: hunter2hunter2xyz`, "hunter2hunter2xyz"},
	}
	for _, c := range redact {
		out, _ := Redact(c.in)
		if strings.Contains(out, c.leak) || !strings.Contains(out, PlaceholderPrefix) {
			t.Errorf("missed: %q -> %q", c.in, out)
		}
		if again, _ := Redact(out); again != out {
			t.Errorf("not idempotent: %q -> %q", out, again)
		}
	}
}
