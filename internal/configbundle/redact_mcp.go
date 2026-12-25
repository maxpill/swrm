// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package configbundle

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/redact"
	"github.com/maxpill/swrm/internal/variant"
)

// secretObjects are the MCP config tables whose string values are credentials
// or sit next to them: a literal-value target (Cursor, Antigravity) writes the
// real secret under an env name no key pattern would recognise.
var secretObjects = map[string]bool{"env": true, "environment": true, "headers": true, "http_headers": true}

func isVendorMCP(f File) bool {
	return strings.HasPrefix(f.Path, prefixVendor) && strings.HasSuffix(f.Path, "/mcp")
}

// storeMCPPath is the store's server list: env names only by design, but args
// and urls are free text a credential can sit in.
const storeMCPPath = prefixSwrm + "store/mcp/servers.toml"

// redactMCPValues replaces every literal string under an env, environment or
// headers object of a vendor MCP snapshot, found by walking the parsed
// document rather than matching text. JSON is always re-encoded, because a key
// given twice is walked only once; TOML refuses duplicates, so an untouched
// TOML file keeps its formatting.
func redactMCPValues(f File) (File, int) {
	vendor := isVendorMCP(f)
	if !vendor && f.Path != storeMCPPath || f.Text == "" {
		return f, 0
	}
	n := 0
	walk := func(doc map[string]any) {
		if vendor {
			walkSecrets(doc, false, &n)
		}
		redact.WalkLiterals(doc, &n)
	}
	var doc map[string]any
	dec := json.NewDecoder(strings.NewReader(f.Text))
	dec.UseNumber()
	err := dec.Decode(&doc)
	if err == nil {
		// A second value would ship unwalked, so the text is JSON only if nothing follows.
		if _, tail := dec.Token(); tail != io.EOF {
			err = errors.New("content after the JSON value")
		}
	}
	if err == nil {
		walk(doc)
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if enc.Encode(doc) != nil {
			return f, 0
		}
		f.Text = buf.String()
		return f, n
	}
	doc = nil
	if _, err := toml.Decode(f.Text, &doc); err != nil {
		if !vendor {
			return f, 0
		}
		// Unparsable (opencode.json with comments): its secrets can't be found, so none of it ships.
		f.Text = redact.Placeholder("mcp-value", 0) + "\n"
		return f, 1
	}
	walk(doc)
	if n == 0 {
		return f, 0
	}
	var buf bytes.Buffer
	if toml.NewEncoder(&buf).Encode(doc) != nil {
		return f, 0
	}
	f.Text = buf.String()
	return f, n
}

func walkSecrets(v any, secret bool, n *int) any {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			t[k] = walkSecrets(t[k], secret || secretObjects[strings.ToLower(k)], n)
		}
	case []any:
		for i := range t {
			t[i] = walkSecrets(t[i], secret, n)
		}
	case []map[string]any: // TOML's [[…]]
		for _, m := range t {
			walkSecrets(m, secret, n)
		}
	case string:
		if secret && !redact.IsEnvRef(t) {
			p := redact.Placeholder("mcp-value", *n)
			*n++
			return p
		}
	}
	return v
}

// shellRefRe is a variants.toml env value that only names the shell's variable.
var shellRefRe = regexp.MustCompile(`^\$(?:[A-Za-z_][A-Za-z0-9_]*|\{[A-Za-z_][A-Za-z0-9_]*\})$`)

// redactVariantEnv replaces every variants.toml env value not known to be
// harmless: a variant stores provider keys under any name (GLM_KEY=...), so no
// key pattern holds, but a preset's URL, model and flags must survive import.
func redactVariantEnv(f File) (File, int) {
	if f.Path != prefixSwrm+"variants.toml" || f.Text == "" {
		return f, 0
	}
	var s variant.Store
	if _, err := toml.Decode(f.Text, &s); err != nil {
		return f, 0
	}
	n := 0
	for i := range s.Variants {
		for j, kv := range s.Variants[i].Env {
			name, value, ok := strings.Cut(kv, "=")
			if !ok || nonSecretEnv(name, value) || strings.HasPrefix(value, PlaceholderPrefix) {
				continue
			}
			s.Variants[i].Env[j] = name + "=" + redact.Placeholder("variant-env", n)
			n++
		}
	}
	if n == 0 {
		return f, 0
	}
	var buf bytes.Buffer
	if toml.NewEncoder(&buf).Encode(s) != nil {
		return f, 0
	}
	f.Text = buf.String()
	return f, n
}

// MaskEnv prints NAME=value with every value not known to be harmless hidden.
func MaskEnv(kv string) string {
	name, value, _ := strings.Cut(kv, "=")
	if strings.HasPrefix(value, "$") || nonSecretEnv(name, value) {
		return kv
	}
	return name + "=<redacted>"
}

func nonSecretEnv(name, value string) bool {
	switch {
	case shellRefRe.MatchString(value):
		return true
	case value == "true" || value == "false":
		return true
	case strings.HasPrefix(name, "DISABLE_") || strings.HasPrefix(name, "CLAUDE_CODE_DISABLE_"):
		return true
	case strings.HasSuffix(name, "_MODEL") || strings.HasSuffix(name, "_MODELS") || strings.HasSuffix(name, "_REGION"):
		return true
	case strings.HasSuffix(name, "_URL") || strings.HasSuffix(name, "_ENDPOINT"):
		u, err := url.Parse(value)
		return err == nil && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
	}
	_, err := strconv.ParseFloat(value, 64)
	return err == nil
}
