// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/BurntSushi/toml"
)

var errTOMLScan = errors.New("cannot find the end of a top-level setting, so it is not rewritten")

// tomlLine is one top-level `key = value`, which may span lines.
type tomlLine struct {
	key        string // empty for a dotted key
	start, end int    // the whole statement with its newline
	valStart   int
	valEnd     int
}

// setTopLevelTOML sets key to a string before the first table, or removes it
// when value is empty. Every other byte stays, and a result that differs from
// the original in anything but key is refused.
func setTopLevelTOML(text, key, value string) (string, error) {
	var before map[string]any
	if err := toml.Unmarshal([]byte(text), &before); err != nil {
		return "", err
	}
	if cur, ok := before[key].(string); ok && cur == value && value != "" {
		return text, nil
	}
	lines, err := topLevelTOML(text)
	if err != nil {
		return "", err
	}
	var out string
	at := -1
	for i, l := range lines {
		if l.key == key {
			at = i
		}
	}
	nl := "\n"
	if i := strings.IndexByte(text, '\n'); i > 0 && text[i-1] == '\r' {
		nl = "\r\n"
	}
	switch {
	case at >= 0 && value == "":
		out = text[:lines[at].start] + text[lines[at].end:]
	case at >= 0:
		out = text[:lines[at].valStart] + tomlString(value) + text[lines[at].valEnd:]
	case value == "":
		return text, nil
	default:
		pos, lead := 0, ""
		if strings.HasPrefix(text, "\ufeff") {
			pos = len("\ufeff")
		}
		if n := len(lines); n > 0 {
			pos = lines[n-1].end
			if !strings.HasSuffix(text[:pos], "\n") {
				lead = nl
			}
		}
		out = text[:pos] + lead + key + " = " + tomlString(value) + nl + text[pos:]
	}

	var after map[string]any
	if err := toml.Unmarshal([]byte(out), &after); err != nil {
		return "", fmt.Errorf("the edit would break the file: %w", err)
	}
	got, _ := after[key].(string)
	delete(before, key)
	delete(after, key)
	if got != value || len(before)+len(after) > 0 && !reflect.DeepEqual(before, after) {
		return "", fmt.Errorf("setting %s would change something else, so it is not rewritten", key)
	}
	return out, nil
}

// topLevelTOML lists the settings before the first table header of a document
// that already parsed.
func topLevelTOML(text string) ([]tomlLine, error) {
	var out []tomlLine
	i := 0
	if strings.HasPrefix(text, "\ufeff") {
		i = len("\ufeff")
	}
	for i < len(text) {
		start := i
		i = skipBlanks(text, i)
		if i == len(text) || text[i] == '[' {
			return out, nil
		}
		if text[i] == '#' || text[i] == '\n' || text[i] == '\r' {
			i = nextLine(text, i)
			continue
		}
		l := tomlLine{start: start}
		var ok bool
		if l.key, i, ok = tomlKey(text, i); !ok {
			return nil, errTOMLScan
		}
		l.valStart = skipBlanks(text, i)
		if l.valEnd, ok = tomlValueEnd(text, l.valStart); !ok {
			return nil, errTOMLScan
		}
		i = nextLine(text, l.valEnd)
		l.end = i
		out = append(out, l)
	}
	return out, nil
}

func skipBlanks(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

func nextLine(s string, i int) int {
	if n := strings.IndexByte(s[i:], '\n'); n >= 0 {
		return i + n + 1
	}
	return len(s)
}

// tomlKey reads a key up to and including its =.
func tomlKey(s string, i int) (key string, next int, ok bool) {
	start, dotted := i, false
	for i < len(s) {
		switch s[i] {
		case '"', '\'':
			end, ok := tomlStringEnd(s, i)
			if !ok {
				return "", 0, false
			}
			i = end
			continue
		case '.':
			dotted = true
		case '=':
			if dotted {
				return "", i + 1, true
			}
			key = strings.TrimSpace(s[start:i])
			if key != "" && (key[0] == '"' || key[0] == '\'') {
				var v struct{ K string }
				if toml.Unmarshal([]byte("K = "+key), &v) != nil {
					return "", 0, false
				}
				key = v.K
			}
			return key, i + 1, true
		case '\n':
			return "", 0, false
		}
		i++
	}
	return "", 0, false
}

// tomlValueEnd is where the value at i ends, without trailing blanks or a comment.
func tomlValueEnd(s string, i int) (int, bool) {
	depth, end := 0, i
	for i < len(s) {
		switch c := s[i]; c {
		case '"', '\'':
			e, ok := tomlStringEnd(s, i)
			if !ok {
				return 0, false
			}
			i, end = e, e
			continue
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		case '#':
			if depth == 0 {
				return end, true
			}
			if i = nextLine(s, i); i == len(s) {
				return 0, false
			}
			continue
		case '\n':
			if depth == 0 {
				return end, true
			}
		case ' ', '\t', '\r':
			i++
			continue
		}
		i++
		end = i
	}
	return end, depth == 0
}

// tomlStringEnd is just past the string that opens at i, one of TOML's four kinds.
func tomlStringEnd(s string, i int) (int, bool) {
	q := s[i]
	if triple := strings.Repeat(string(q), 3); strings.HasPrefix(s[i:], triple) {
		for j := i + 3; j < len(s); j++ {
			if q == '"' && s[j] == '\\' {
				j++
				continue
			}
			if strings.HasPrefix(s[j:], triple) {
				j += 3
				// Up to two more quotes belong to the string.
				for n := 0; n < 2 && j < len(s) && s[j] == q; n++ {
					j++
				}
				return j, true
			}
		}
		return 0, false
	}
	for j := i + 1; j < len(s); j++ {
		switch {
		case q == '"' && s[j] == '\\':
			j++
		case s[j] == q:
			return j + 1, true
		case s[j] == '\n':
			return 0, false
		}
	}
	return 0, false
}
