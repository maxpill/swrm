// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

// Package redact finds the credentials an MCP server carries inline (a secret
// flag's value in args, a secret query value or userinfo password in a url).
// Both the config bundle and sync's printed diffs use it, so what one hides
// the other hides.
package redact

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// PlaceholderPrefix marks a value redaction removed.
const PlaceholderPrefix = "REDACTED["

var refValueRe = regexp.MustCompile(`^(?:\$\{[A-Za-z_][A-Za-z0-9_]*\}|\$[A-Z_][A-Z0-9_]*|\{env:[A-Za-z_][A-Za-z0-9_]*\})$`)

// envRefRe is a pure reference to the shell's variable — a name, not a secret.
var envRefRe = regexp.MustCompile(`^(?:\$\{(?:env:)?[A-Za-z_][A-Za-z0-9_]*\}|\{env:[A-Za-z_][A-Za-z0-9_]*\})$`)

// secretFlag is an argument naming the credential in the next one (`--api-key X`).
var secretFlag = regexp.MustCompile(`(?i)^--?(?:[a-z0-9]+[_-])*(?:api[_-]?key|apikey|key|token|secret|password|passwd)$`)

// secretParam is a URL query parameter carrying a credential (`?key=…`,
// `?tavilyApiKey=…`); keynameRe misses a bare `key` and camelCase names.
var secretParam = regexp.MustCompile(`(?i)(?:api[_-]?key|apikey|token|secret|password|passwd|signature)$|(?:^|[_.-])(?:key|auth|sig)$`)

// Patterns are token shapes no other text has. The set is deliberately conservative. A missed secret is still
// caught by reading the bundle before sharing it; an over-eager match silently
// corrupts a skill and surfaces at some unpredictable later time. Provider
// prefixes are matched because they are unambiguous — anything relying on
// entropy alone (long identifiers, git SHAs, minified code, base64 assets) is
// not matched at all.
//
// Deliberately NOT detected: shapeless secrets in prose ("the password is
// hunter2"), secrets concatenated at runtime, short tokens with no recognizable
// prefix, anything inside binary content, and env var references like
// ${ANTHROPIC_API_KEY} — a name is not a secret, and the store holds only names
// by design.
var Patterns = []struct {
	Kind string
	Re   *regexp.Regexp
}{
	{"pem", regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)},
	{"anthropic", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`)},
	{"openai", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`)},
	{"github", regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}|gh[pousr]_[A-Za-z0-9]{36,}`)},
	{"gitlab", regexp.MustCompile(`glpat-[A-Za-z0-9_-]{20,}`)},
	{"slack", regexp.MustCompile(`xox[abepr]-[A-Za-z0-9-]{10,}|\bxapp-[A-Za-z0-9-]{10,}`)},
	{"slack-webhook", regexp.MustCompile(`\bhooks\.slack\.com/services/[A-Za-z0-9_/-]{10,}`)},
	{"stripe", regexp.MustCompile(`\b[rs]k_live_[A-Za-z0-9]{20,}`)},
	{"sentry", regexp.MustCompile(`\bsntry[su]_[A-Za-z0-9+/=_-]{20,}`)},
	{"tavily", regexp.MustCompile(`\btvly-[A-Za-z0-9_-]{20,}`)},
	{"huggingface", regexp.MustCompile(`\bhf_[A-Za-z0-9]{34}\b`)},
	{"aws", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{"google", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	// Firecrawl's hosted MCP url carries the key as a path segment.
	{"firecrawl", regexp.MustCompile(`\bfc-[0-9a-f]{32}\b`)},
	// Three base64url segments, not a bare eyJ header — a JSON fragment that
	// happens to start with eyJ is not a token.
	{"jwt", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
}

// walkLiterals redacts the credentials a server's args and url carry inline:
// a secret-named flag's value and secret-named query values. OpenCode keeps
// the arguments in command.
func WalkLiterals(v any, n *int) { walk(v, n, nil) }

func walk(v any, n *int, rec func(string)) {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch val := t[k].(type) {
			case []any:
				if strings.EqualFold(k, "args") || strings.EqualFold(k, "command") {
					redactFlagValues(val, n, rec)
					for i, a := range val {
						if s, ok := a.(string); ok {
							val[i] = redactUserinfo(s, "mcp-value", n, rec)
						}
					}
				}
			case string:
				if strings.EqualFold(k, "url") {
					t[k] = redactUserinfo(redactQuery(val, n, rec), "mcp-value", n, rec)
				}
			}
			walk(t[k], n, rec)
		}
	case []any:
		for _, e := range t {
			walk(e, n, rec)
		}
	case []map[string]any: // TOML's [[…]]
		for _, e := range t {
			walk(e, n, rec)
		}
	}
}

func redactFlagValues(args []any, n *int, rec func(string)) {
	for i := 0; i < len(args); i++ {
		arg, _ := args[i].(string)
		flag, value, joined := strings.Cut(arg, "=")
		if !joined && i+1 < len(args) {
			value, _ = args[i+1].(string)
		}
		if !secretFlag.MatchString(flag) || value == "" || !joined && strings.HasPrefix(value, "-") || IsEnvRef(value) || IsPlaceholderValue(value) {
			continue
		}
		if rec != nil {
			rec(value)
		}
		hidden := Placeholder("mcp-value", *n)
		*n++
		if joined {
			args[i] = flag + "=" + hidden
			continue
		}
		i++
		args[i] = hidden
	}
}

func redactQuery(raw string, n *int, rec func(string)) string {
	base, query, ok := strings.Cut(raw, "?")
	if !ok {
		return raw
	}
	query, frag, hasFrag := strings.Cut(query, "#")
	params := strings.Split(query, "&")
	changed := false
	for i, p := range params {
		name, value, ok := strings.Cut(p, "=")
		if !ok || value == "" || !secretParam.MatchString(name) || IsEnvRef(value) || IsPlaceholderValue(value) {
			continue
		}
		if rec != nil {
			rec(value)
		}
		params[i] = name + "=" + Placeholder("mcp-value", *n)
		*n++
		changed = true
	}
	if !changed {
		return raw
	}
	out := base + "?" + strings.Join(params, "&")
	if hasFrag {
		out += "#" + frag
	}
	return out
}

// IsEnvRef also accepts a Bearer-prefixed reference, the way Authorization
// headers carry a token by name, and an earlier placeholder so redaction stays
// idempotent.
func IsEnvRef(s string) bool {
	return strings.HasPrefix(s, PlaceholderPrefix) || envRefRe.MatchString(strings.TrimPrefix(s, "Bearer "))
}

// userinfoRe matches the password of a URL's userinfo (scheme://user:pass@host).
var userinfoRe = regexp.MustCompile(`(\b[A-Za-z][A-Za-z0-9+.-]*://[^\s/?#@:"'<>]*:)([^\s/?#@"'<>]+)@`)

// RedactUserinfo replaces every literal URL password in s; n numbers the
// placeholders. Short ones and user:user are documentation (`user:pass@`,
// `postgres:postgres@`).
func RedactUserinfo(s, kind string, n *int) string { return redactUserinfo(s, kind, n, nil) }

func redactUserinfo(s, kind string, n *int, rec func(string)) string {
	return userinfoRe.ReplaceAllStringFunc(s, func(match string) string {
		groups := userinfoRe.FindStringSubmatch(match)
		user := groups[1][strings.Index(groups[1], "://")+3 : len(groups[1])-1]
		if len(groups[2]) < 8 || groups[2] == user || IsPlaceholderValue(groups[2]) || IsEnvRef(groups[2]) {
			return match
		}
		if rec != nil {
			rec(groups[2])
		}
		p := Placeholder(kind, *n)
		*n++
		return groups[1] + p + "@"
	})
}

// envNameRe is an environment variable name: a reference, not a credential.
var envNameRe = regexp.MustCompile(`^[A-Z][A-Z0-9]*_[A-Z0-9_]+$`)

// placeholderPrefixes and placeholderWords are the example values
// documentation is written with. They are matched at the start of the value
// or as the whole value, never as a substring: a real secret that merely
// contains "todo" or "token" must still be redacted.
var (
	placeholderPrefixes = []string{
		"your-", "your_", "changeme", "change-me", "example", "placeholder",
		"xxxx", "<", "redacted[",
		"keychain:", // a token_ref names a keychain item; the secret is not here
	}
	placeholderWords = []string{
		"todo", "secret", "password", "token", "hunter2", "abc123", "none", "null", "true", "false",
	}
)

func Placeholder(kind string, n int) string {
	return fmt.Sprintf("%s%s:%d]", PlaceholderPrefix, kind, n)
}

// IsPlaceholderValue reports whether a value is documentation or a variable
// reference rather than a credential.
func IsPlaceholderValue(v string) bool {
	low := strings.ToLower(v)
	for _, p := range placeholderPrefixes {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	for _, w := range placeholderWords {
		if low == w {
			return true
		}
	}
	return refValueRe.MatchString(v) || envNameRe.MatchString(v)
}

// Secrets returns the inline credentials WalkLiterals would redact in a JSON
// or TOML MCP config, as they appear in the text. Unparsable text has none.
func Secrets(text string) []string {
	var doc map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		doc = nil
		if _, err := toml.Decode(text, &doc); err != nil {
			return nil
		}
	}
	var out []string
	n := 0
	walk(doc, &n, func(v string) { out = append(out, v) })
	return out
}
