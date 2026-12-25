// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/adapter"
)

// UntrustedHooks lists the events of swrm-written hooks that the CLI will
// skip. Codex runs a hook only while [hooks.state."<file>:<event>:<group>:<hook>"]
// holds the hash of that hook's identity, so a changed or moved entry stops
// running with no error — for the guard, silently unguarded.
func (l Layout) UntrustedHooks(spec adapter.HooksSpec) ([]string, error) {
	if spec.TrustConfig == "" || spec.ConfigPath == "" {
		return nil, nil
	}
	data, err := os.ReadFile(spec.ConfigPath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc struct {
		Hooks map[string][]struct {
			Matcher *string          `json:"matcher"`
			Hooks   []map[string]any `json:"hooks"`
		} `json:"hooks"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if len(bytes.TrimSpace(data)) > 0 {
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("parse %s: %w", spec.ConfigPath, err)
		}
	}
	var cfg struct {
		Hooks struct {
			State map[string]struct {
				TrustedHash string `toml:"trusted_hash"`
			} `toml:"state"`
		} `toml:"hooks"`
	}
	if _, err := toml.DecodeFile(spec.TrustConfig, &cfg); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("parse %s: %w", spec.TrustConfig, err)
	}
	var out []string
	for event, groups := range doc.Hooks {
		label := snakeCase(event)
		for gi, g := range groups {
			for hi, h := range g.Hooks {
				cmd, _ := h["command"].(string)
				if !ownedHookEntry(cmd) && !l.pluginHookOwned(cmd) {
					continue
				}
				key := fmt.Sprintf("%s:%s:%d:%d", spec.ConfigPath, label, gi, hi)
				st, ok := cfg.Hooks.State[key]
				if !ok {
					st, ok = cfg.Hooks.State["file:"+key]
				}
				if !ok || st.TrustedHash != codexHookHash(label, g.Matcher, h) {
					out = append(out, event)
				}
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// codexHookHash is Codex's hook identity hash (codex-rs hooks discovery,
// verified byte-for-byte against records codex 0.174 wrote): sha256 over the
// key-sorted compact JSON of {event_name, matcher?, hooks: [handler]}, the
// handler normalized with its effective timeout (default 600 s).
func codexHookHash(event string, matcher *string, h map[string]any) string {
	handler := map[string]any{"type": "command", "command": h["command"], "async": h["async"] == true}
	if t, ok := h["timeout"]; ok {
		handler["timeout"] = t
	} else {
		handler["timeout"] = 600
	}
	for _, k := range []string{"statusMessage", "additionalContextLimit"} {
		if v, ok := h[k]; ok {
			handler[k] = v
		}
	}
	identity := map[string]any{"event_name": event, "hooks": []any{handler}}
	if matcher != nil {
		identity["matcher"] = *matcher
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(identity)
	sum := sha256.Sum256(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func snakeCase(s string) string {
	var b strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}
