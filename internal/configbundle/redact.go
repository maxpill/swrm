// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package configbundle

import (
	"regexp"
	"sort"
	"strings"

	"github.com/maxpill/swrm/internal/redact"
)

// PlaceholderPrefix marks a value redaction removed. Apply refuses to write a
// file containing it over anything on disk: a placeholder was never a value
// anyone meant to have, and writing one over a working credential is the same
// mistake as writing "" over an env var the CLI would otherwise inherit.
const PlaceholderPrefix = redact.PlaceholderPrefix

// Finding counts matches of one pattern in one piece of content.
type Finding struct {
	Kind  string
	Count int
}

// keynameRe matches a secret-named key and its separator in config syntax
// (TOML, JSON, YAML, shell env). The keyword must end the name or be followed
// by a _/./- suffix, so "tokenizer" and "max_tokens" are not secret names. The
// assignment shape keeps prose out: "the api key is required" has no ':' or
// '=' directly after the key name.
var keynameRe = regexp.MustCompile(
	`(?i)[A-Za-z0-9_.-]*(?:api[_-]?key|secret|password|passwd|token)(?:[_.-][A-Za-z0-9_.-]*)?["']?\s*[:=]\s*`)

var (
	unquotedValueRe = regexp.MustCompile(`^[^\s"',}\]#]{8,}`)
	identPathRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)+$`)
	digitsRe        = regexp.MustCompile(`^[0-9_.]+$`)
)

// typeNames are bare type annotations a schema or code sample puts after a
// secret-named key.
var typeNames = map[string]bool{
	"string": true, "optional": true, "boolean": true, "integer": true,
	"number": true, "object": true, "secretstr": true, "sensitive": true,
}

// codeValue reports whether a value is shell or CI code that produces the
// secret at run time: `$(…)`, a backtick, or a GitHub Actions `${{ … }}`.
func codeValue(v string) bool {
	return strings.HasPrefix(v, "$(") || strings.HasPrefix(v, "`") || strings.HasPrefix(v, "${{")
}

// keynameValue returns the value at the start of s without its quotes, and the
// quote char, or ok=false when nothing there is a credential candidate.
func keynameValue(s string) (value string, quote byte, ok bool) {
	if s == "" || codeValue(s) {
		return "", 0, false
	}
	if s[0] == '"' || s[0] == '\'' {
		q := s[0]
		for i := 1; i < len(s); i++ {
			switch s[i] {
			case '\\':
				i++
			case '\n':
				return "", 0, false
			case q:
				if i-1 < 8 || codeValue(s[1:i]) {
					return "", 0, false
				}
				return s[1:i], q, true
			}
		}
		return "", 0, false
	}
	if strings.HasPrefix(s, "${") || strings.HasPrefix(s, "{env:") {
		if end := strings.IndexByte(s, '}'); end >= 0 {
			return s[:end+1], 0, true
		}
	}
	v := unquotedValueRe.FindString(s)
	if v == "" || strings.ContainsAny(v, "[()") || identPathRe.MatchString(v) ||
		digitsRe.MatchString(v) || typeNames[strings.ToLower(v)] {
		return "", 0, false
	}
	return v, 0, true
}

// bearerRe matches an Authorization header carrying a literal token.
var bearerRe = regexp.MustCompile(`(?i)(authorization["']?\s*[:=]\s*["']?bearer\s+)(\$\{[^}\s]*\}|\{env:[^}\s]*\}|[^\s"',}]{8,})`)

// Redact replaces every secret-shaped substring with a stable placeholder and
// reports what it substituted. It is idempotent: the placeholder matches none
// of the patterns, so redacting twice changes nothing.
func Redact(content string) (string, []Finding) {
	counts := map[string]int{}
	out := content

	for _, p := range redact.Patterns {
		out = p.Re.ReplaceAllStringFunc(out, func(match string) string {
			n := counts[p.Kind]
			counts[p.Kind]++
			return redact.Placeholder(p.Kind, n)
		})
	}

	n := counts["userinfo"]
	if out = redact.RedactUserinfo(out, "userinfo", &n); n > 0 {
		counts["userinfo"] = n
	}

	out = bearerRe.ReplaceAllStringFunc(out, func(match string) string {
		groups := bearerRe.FindStringSubmatch(match)
		if groups == nil || redact.IsPlaceholderValue(groups[2]) {
			return match
		}
		n := counts["bearer"]
		counts["bearer"]++
		return groups[1] + redact.Placeholder("bearer", n)
	})

	var sb strings.Builder
	last := 0
	for _, loc := range keynameRe.FindAllStringIndex(out, -1) {
		if loc[0] < last {
			continue
		}
		value, quote, ok := keynameValue(out[loc[1]:])
		if !ok || redact.IsPlaceholderValue(value) {
			continue
		}
		start := loc[1]
		if quote != 0 {
			start++
		}
		n := counts["keyname"]
		counts["keyname"]++
		sb.WriteString(out[last:start])
		sb.WriteString(redact.Placeholder("keyname", n))
		last = start + len(value)
	}
	if last > 0 {
		sb.WriteString(out[last:])
		out = sb.String()
	}

	return out, findings(counts)
}

func findings(counts map[string]int) []Finding {
	if len(counts) == 0 {
		return nil
	}
	out := make([]Finding, 0, len(counts))
	for kind, n := range counts {
		out = append(out, Finding{Kind: kind, Count: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}

// HasPlaceholder reports whether content carries a redaction placeholder.
func HasPlaceholder(content string) bool {
	return strings.Contains(content, PlaceholderPrefix)
}
