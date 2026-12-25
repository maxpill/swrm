// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/maxpill/swrm/internal/redact"
)

// mcpDiff is dryRunDiff with secrets hidden by position; two different ones still show as a change.
func mcpDiff(path, before, after string, env ...string) string {
	h := &secretHider{names: map[string]string{}, marks: map[string]string{}}
	for _, name := range env {
		if v := os.Getenv(name); v != "" {
			h.names[v] = name
		}
	}
	was, okBefore := parseLiterals(before)
	will, okAfter := parseLiterals(after)
	h.hide(was)
	h.hide(will)
	h.hideCopies(was)
	h.hideCopies(will)
	diff := dryRunDiff(path, spliceLiterals(before, was), spliceLiterals(after, will))
	diff = hiddenMark.ReplaceAllStringFunc(diff, func(m string) string {
		i, _ := strconv.Atoi(hiddenMark.FindStringSubmatch(m)[1])
		return h.labels[i]
	})
	if !okBefore || !okAfter {
		return redactMCPDiff(diff)
	}
	return diff
}

// literal is one string value: its keys ("[]" in an array), its array (0 for none) and its bytes.
type literal struct {
	path       []string
	array      int
	value      string
	shown      string
	start, end int
	toml       bool
}

// key is the nearest named key above the literal.
func (l literal) key() string {
	for _, k := range slices.Backward(l.path) {
		if k != "[]" {
			return k
		}
	}
	return ""
}

// secretTables hold credentials under names no key pattern recognises.
var secretTables = map[string]bool{"env": true, "environment": true, "headers": true, "http_headers": true}

var (
	hiddenMark = regexp.MustCompile("\uE000(\\d+)\uE001")
	headerArg  = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9-]*):\s*(.+)$`)
	// ruleSecret is a credential typed into a command that a permission rule holds.
	ruleSecret = regexp.MustCompile(`(--?)?([A-Za-z_][A-Za-z0-9_-]*)(\s*[=:]\s*|\s+)((?i:bearer |basic )?)["']?([^\s"'&)]{6,})`)
	plainWords = regexp.MustCompile(`^[A-Za-z _-]+$`)
)

type secretHider struct {
	names  map[string]string // shell value → variable name
	marks  map[string]string // secret → its mark
	labels []string
}

func (h *secretHider) mark(secret string) string {
	if m, ok := h.marks[secret]; ok {
		return m
	}
	label := "REDACTED"
	if name := h.names[secret]; name != "" {
		label = "${" + name + "}"
	}
	m := fmt.Sprintf("\uE000%d\uE001", len(h.labels))
	h.labels = append(h.labels, label)
	h.marks[secret] = m
	return m
}

// whole hides a value, but not an auth scheme in front of it.
func (h *secretHider) whole(v string) string {
	scheme, token, ok := strings.Cut(v, " ")
	if ok && (strings.EqualFold(scheme, "bearer") || strings.EqualFold(scheme, "basic")) {
		if token == "" || isRefValue(token) {
			return v
		}
		return scheme + " " + h.mark(token)
	}
	return h.mark(v)
}

func (h *secretHider) hide(lits []literal) {
	args := map[int][]string{}
	for _, l := range lits {
		if k := strings.ToLower(l.key()); l.array > 0 && (k == "args" || k == "command") {
			args[l.array] = append(args[l.array], l.value)
		}
	}
	flagged := map[int][]string{}
	for array, values := range args {
		flagged[array] = inlineSecrets("args", values)
	}
	for i := range lits {
		l := &lits[i]
		inTable := slices.ContainsFunc(l.path[:len(l.path)-1], func(k string) bool { return secretTables[strings.ToLower(k)] })
		switch {
		case l.value == "" || isRefValue(l.value):
			continue
		case inTable && (l.array == 0 || strings.Contains(l.value, "=")), // `env = ["NAME"]` lists names
			l.path[0] == "providers", maskDiffValue(l.key(), l.value):
			l.shown = h.whole(l.value)
			continue
		}
		if l.path[0] == "permissions" {
			l.shown = h.rule(l.value)
			continue
		}
		for _, s := range flagged[l.array] {
			if l.value == s {
				l.shown = h.mark(s)
			} else if flag, ok := strings.CutSuffix(l.shown, "="+s); ok {
				l.shown = flag + "=" + h.mark(s)
			}
		}
		if m := headerArg.FindStringSubmatch(l.value); args[l.array] != nil && m != nil && secretKey(m[1]) && !isRefValue(m[2]) {
			l.shown = strings.TrimSuffix(l.value, m[2]) + h.whole(m[2])
		}
		if strings.Contains(l.value, "://") {
			for _, s := range inlineSecrets("url", l.value) {
				l.shown = strings.ReplaceAll(l.shown, s, h.mark(s))
			}
		}
	}
}

// rule hides the credentials in a permission rule's command.
func (h *secretHider) rule(v string) string {
	var secrets []string
	for _, p := range redact.Patterns {
		secrets = append(secrets, p.Re.FindAllString(v, -1)...)
	}
	n := 0
	for at := 0; at < len(v); {
		m := ruleSecret.FindStringSubmatchIndex(v[at:])
		if m == nil {
			break
		}
		name, value := v[at+m[4]:at+m[5]], v[at+m[10]:at+m[11]]
		flag, spaced := m[2] >= 0, strings.TrimSpace(v[at+m[6]:at+m[7]]) == ""
		if secretKey(name) && (flag || !spaced) && !isRefValue(value) {
			secrets = append(secrets, value)
		}
		at += m[5] // the value may itself be a name
	}
	if s := redact.RedactUserinfo(v, "url", &n); n > 0 {
		v = s
	}
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	for _, s := range secrets {
		v = strings.ReplaceAll(v, s, h.mark(s))
	}
	return v
}

// hideCopies hides what hide found wherever else it stands, except short values and plain words.
func (h *secretHider) hideCopies(lits []literal) {
	var secrets []string
	for s := range h.marks {
		if len(s) >= 8 && !plainWords.MatchString(s) {
			secrets = append(secrets, s)
		}
	}
	for s := range h.names {
		if len(s) >= 8 && h.marks[s] == "" {
			secrets = append(secrets, s)
		}
	}
	slices.SortFunc(secrets, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	for i := range lits {
		for _, s := range secrets {
			if strings.Contains(lits[i].shown, s) {
				lits[i].shown = strings.ReplaceAll(lits[i].shown, s, h.mark(s))
			}
		}
	}
}

// inlineSecrets asks package redact, which the config bundle uses too.
func inlineSecrets(key string, v any) []string {
	text, err := json.Marshal(map[string]any{key: v})
	if err != nil {
		return nil
	}
	return redact.Secrets(string(text))
}

// spliceLiterals writes the hidden literals back and keeps every other byte.
func spliceLiterals(text string, lits []literal) string {
	var b strings.Builder
	at := 0
	for _, l := range lits {
		if l.shown == l.value {
			continue
		}
		b.WriteString(text[at:l.start])
		if l.toml {
			b.WriteString(tomlString(l.shown))
		} else {
			b.WriteString(`"` + jsonInner(l.shown) + `"`)
		}
		at = l.end
	}
	return b.String() + text[at:]
}

func jsonInner(v string) string {
	enc, err := encodeJSON(v)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(enc))
	return s[1 : len(s)-1]
}

// parseLiterals lists a document's string values in order; ok is false when it does not parse.
func parseLiterals(text string) (lits []literal, ok bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, true
	}
	if trimmed[0] == '{' || trimmed == "null" {
		s := &jsonLiterals{text: text, dec: json.NewDecoder(strings.NewReader(text))}
		s.dec.UseNumber()
		if err := s.value(nil, 0); err != nil {
			return s.lits, false
		}
		_, err := s.dec.Token()
		return s.lits, err == io.EOF
	}
	s := &tomlLiterals{text: text}
	for _, bom := range []string{"\ufeff", "\xff\xfe", "\xfe\xff"} { // the TOML decoder passes them too
		if strings.HasPrefix(text, bom) {
			s.at = len(bom)
		}
	}
	err := s.document()
	return s.lits, err == nil
}

type jsonLiterals struct {
	text   string
	dec    *json.Decoder
	arrays int
	lits   []literal
}

func (s *jsonLiterals) value(path []string, array int) error {
	from := int(s.dec.InputOffset())
	tok, err := s.dec.Token()
	if err != nil {
		return err
	}
	switch tok := tok.(type) {
	case json.Delim:
		if tok == '[' {
			s.arrays++
			array = s.arrays
		}
		for s.dec.More() {
			key := "[]"
			if tok == '{' {
				k, err := s.dec.Token()
				if err != nil {
					return err
				}
				key, _ = k.(string)
				array = 0
			}
			if err := s.value(append(slices.Clip(path), key), array); err != nil {
				return err
			}
		}
		_, err = s.dec.Token()
		return err
	case string:
		start := from + strings.IndexByte(s.text[from:], '"')
		s.lits = append(s.lits, literal{path: path, array: array, value: tok, shown: tok, start: start, end: int(s.dec.InputOffset())})
	}
	return nil
}

var errTOMLShape = errors.New("not the TOML this reads")

// tomlLiterals walks TOML by position, which the decoder does not give.
type tomlLiterals struct {
	text   string
	at     int
	arrays int
	lits   []literal
}

func (s *tomlLiterals) document() error {
	var table []string
	for {
		s.skip(true)
		if s.at == len(s.text) {
			return nil
		}
		if s.text[s.at] == '[' {
			s.at += len(s.text[s.at:]) - len(strings.TrimLeft(s.text[s.at:], "["))
			key, err := s.key()
			if err != nil {
				return err
			}
			table = key
			for s.peek() == ']' {
				s.at++
			}
			continue
		}
		if err := s.pair(table); err != nil {
			return err
		}
	}
}

func (s *tomlLiterals) peek() byte {
	if s.at < len(s.text) {
		return s.text[s.at]
	}
	return 0
}

// skip passes blanks, and with lines also line ends and comments.
func (s *tomlLiterals) skip(lines bool) {
	for s.at < len(s.text) {
		switch c := s.text[s.at]; {
		case c == ' ' || c == '\t' || c == '\r' || lines && c == '\n':
			s.at++
		case lines && c == '#':
			end := strings.IndexByte(s.text[s.at:], '\n')
			if end < 0 {
				end = len(s.text) - s.at
			}
			s.at += end
		default:
			return
		}
	}
}

func (s *tomlLiterals) key() ([]string, error) {
	var parts []string
	for {
		s.skip(false)
		if c := s.peek(); c == '"' || c == '\'' {
			part, err := s.str()
			if err != nil {
				return nil, err
			}
			parts = append(parts, part)
		} else {
			end := s.at
			for end < len(s.text) && !strings.ContainsRune(" \t\r\n.=]#,{}[\"'", rune(s.text[end])) {
				end++
			}
			if end == s.at {
				return nil, errTOMLShape
			}
			parts = append(parts, s.text[s.at:end])
			s.at = end
		}
		s.skip(false)
		if s.peek() != '.' {
			return parts, nil
		}
		s.at++
	}
}

func (s *tomlLiterals) pair(path []string) error {
	key, err := s.key()
	if err != nil {
		return err
	}
	if s.peek() != '=' {
		return errTOMLShape
	}
	s.at++
	return s.value(slices.Concat(path, key), 0)
}

func (s *tomlLiterals) value(path []string, array int) error {
	s.skip(false)
	switch c := s.peek(); c {
	case '"', '\'':
		start := s.at
		v, err := s.str()
		if err != nil {
			return err
		}
		s.lits = append(s.lits, literal{path: path, array: array, value: v, shown: v, start: start, end: s.at, toml: true})
		return nil
	case '[', '{':
		s.at++
		end := byte('}')
		if c == '[' {
			end = ']'
			s.arrays++
			array = s.arrays
		}
		for {
			s.skip(true)
			var err error
			switch {
			case s.peek() == end:
				s.at++
				return nil
			case s.peek() == ',':
				s.at++
			case s.at == len(s.text):
				err = errTOMLShape
			case c == '[':
				err = s.value(append(slices.Clip(path), "[]"), array)
			default:
				err = s.pair(path)
			}
			if err != nil {
				return err
			}
		}
	}
	end := strings.IndexAny(s.text[s.at:], ",]}\n#")
	if end < 0 {
		end = len(s.text) - s.at
	}
	if end == 0 {
		return errTOMLShape
	}
	s.at += end
	return nil
}

func (s *tomlLiterals) str() (string, error) {
	rest := s.text[s.at:]
	quote := rest[:1]
	if strings.HasPrefix(rest, strings.Repeat(quote, 3)) {
		quote = rest[:3]
	}
	end := len(quote)
	for end < len(rest) && !strings.HasPrefix(rest[end:], quote) {
		if rest[end] == '\\' && quote[0] == '"' {
			end++
		}
		end++
	}
	// A multi-line string may end in quotes of its own: """a""""
	for len(quote) == 3 && end+3 < len(rest) && rest[end+3] == quote[0] {
		end++
	}
	end += len(quote)
	if end > len(rest) {
		return "", errTOMLShape
	}
	var doc struct{ V string }
	if err := toml.Unmarshal([]byte("V = "+rest[:end]), &doc); err != nil {
		return "", err
	}
	s.at += end
	return doc.V, nil
}

var (
	diffKV          = regexp.MustCompile(`^([+\- ]\s*)("?)([A-Za-z0-9_.\-]+)("?)(\s*[:=]\s*)(?:"([^"]*)"|'([^']*)')(,?)$`)
	diffInlineTable = regexp.MustCompile(`^([+\- ]\s*"?(?:env|headers|http_headers|env_vars)"?\s*=\s*\{)(.*)(\}\s*,?)$`)
	diffInlinePair  = regexp.MustCompile(`("?[A-Za-z0-9_.\-]+"?\s*=\s*)(?:"([^"]*)"|'([^']*)')`)
	diffEnvKey      = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	diffEnvName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	diffCamel       = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	diffShellRef    = regexp.MustCompile(`^\$[A-Z_][A-Z0-9_]*$`)
)

var diffSecretWords = map[string]bool{
	"token": true, "secret": true, "password": true, "passwd": true,
	"auth": true, "authorization": true, "key": true, "apikey": true, "credential": true, "credentials": true,
}

// diffPlainWords are values no secret has: permission actions and switches.
var diffPlainWords = map[string]bool{"allow": true, "deny": true, "ask": true, "true": true, "false": true}

func secretKey(key string) bool {
	words := strings.FieldsFunc(strings.ToLower(diffCamel.ReplaceAllString(key, "${1}_${2}")), func(r rune) bool { return r == '_' || r == '-' || r == '.' })
	for _, w := range words {
		if diffSecretWords[w] {
			return true
		}
	}
	return false
}

func maskDiffValue(key, val string) bool {
	if val == "" || val == "REDACTED" || isRefValue(val) || diffPlainWords[val] {
		return false
	}
	lk := strings.ToLower(key)
	if strings.HasSuffix(lk, "_env_var") || strings.HasSuffix(lk, "_env") || strings.HasSuffix(lk, "env_var") {
		return !diffEnvName.MatchString(val)
	}
	return diffEnvKey.MatchString(key) || secretKey(key)
}

// redactMCPDiff masks secrets line by line, for text that does not parse.
func redactMCPDiff(diff string) string {
	lines := strings.Split(diff, "\n")
	for i, line := range lines {
		if m := diffInlineTable.FindStringSubmatch(line); m != nil {
			inner := diffInlinePair.ReplaceAllStringFunc(m[2], func(p string) string {
				pm := diffInlinePair.FindStringSubmatch(p)
				val := pm[2] + pm[3]
				if val == "" || val == "REDACTED" || isRefValue(val) {
					return p
				}
				return pm[1] + `"REDACTED"`
			})
			lines[i] = m[1] + inner + m[3]
			continue
		}
		m := diffKV.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		key, val := m[3], m[6]+m[7]
		if strings.EqualFold(key, "authorization") && val != "" {
			if scheme, tok, ok := strings.Cut(val, " "); ok {
				if tok != "" && !isRefValue(tok) && tok != "REDACTED" {
					lines[i] = m[1] + m[2] + key + m[4] + m[5] + `"` + scheme + ` REDACTED"` + m[8]
				}
				continue
			}
		}
		if maskDiffValue(key, val) {
			lines[i] = m[1] + m[2] + key + m[4] + m[5] + `"REDACTED"` + m[8]
		}
	}
	return strings.Join(lines, "\n")
}

func isRefValue(s string) bool {
	return strings.HasPrefix(s, "${") || strings.HasPrefix(s, "{env:") || diffShellRef.MatchString(s)
}
