// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"encoding/binary"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/maxpill/swrm/internal/adapter"
)

// Antigravity stores each step as a protobuf blob whose schema ships with the
// CLI, not with swrm. Rather than vendor a generated type that a CLI update
// would silently invalidate, these helpers walk the wire format and pull out
// the strings — the only part of a step swrm needs.

// minTextLen is the shortest run treated as prose. Shorter length-delimited
// fields are overwhelmingly ids, enum names and file extensions.
const minTextLen = 12

// allText returns every prose string in a blob, in wire order, deduplicated.
// A step repeats the same text across fields (rendered and raw forms of one
// message), and an index does not want it three times.
func allText(payload []byte) []string {
	var out []string
	seen := map[string]bool{}
	walkStrings(payload, 0, func(s string) {
		if isProse(s) && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	})
	return out
}

// userPromptField and userPromptSub locate the typed prompt inside a user
// step: field 19, nested field 2. Verified on 635 of 650 real user steps.
const (
	userPromptField = 19
	userPromptSub   = 2
)

// userPrompt returns the prompt a user step carries at (19,2), or "" when the
// field is absent so callers can fall back to the prose heuristic.
func userPrompt(payload []byte) string {
	inner, ok := lenField(payload, userPromptField)
	if !ok {
		return ""
	}
	text, ok := lenField(inner, userPromptSub)
	if !ok || !utf8.Valid(text) {
		return ""
	}
	return strings.TrimSpace(string(text))
}

// lenField returns the first length-delimited field with the given number at
// the top level of a protobuf message.
func lenField(buf []byte, num uint64) ([]byte, bool) {
	for len(buf) > 0 {
		tag, n := binary.Uvarint(buf)
		if n <= 0 {
			return nil, false
		}
		buf = buf[n:]
		switch tag & 7 {
		case 0:
			_, n := binary.Uvarint(buf)
			if n <= 0 {
				return nil, false
			}
			buf = buf[n:]
		case 1:
			if len(buf) < 8 {
				return nil, false
			}
			buf = buf[8:]
		case 2:
			size, n := binary.Uvarint(buf)
			if n <= 0 || size > uint64(len(buf[n:])) {
				return nil, false
			}
			field := buf[n : n+int(size)]
			buf = buf[n+int(size):]
			if tag>>3 == num {
				return field, true
			}
		case 5:
			if len(buf) < 4 {
				return nil, false
			}
			buf = buf[4:]
		default:
			return nil, false
		}
	}
	return nil, false
}

// varintField returns the first varint field with the given number at the top
// level of a protobuf message.
func varintField(buf []byte, num uint64) (uint64, bool) {
	for len(buf) > 0 {
		tag, n := binary.Uvarint(buf)
		if n <= 0 {
			return 0, false
		}
		buf = buf[n:]
		switch tag & 7 {
		case 0:
			v, n := binary.Uvarint(buf)
			if n <= 0 {
				return 0, false
			}
			if tag>>3 == num {
				return v, true
			}
			buf = buf[n:]
		case 1:
			if len(buf) < 8 {
				return 0, false
			}
			buf = buf[8:]
		case 2:
			size, n := binary.Uvarint(buf)
			if n <= 0 || size > uint64(len(buf[n:])) {
				return 0, false
			}
			buf = buf[n+int(size):]
		case 5:
			if len(buf) < 4 {
				return 0, false
			}
			buf = buf[4:]
		default:
			return 0, false
		}
	}
	return 0, false
}

// lenPath follows nested length-delimited fields: lenPath(b, 5, 1) is field 1
// inside field 5.
func lenPath(buf []byte, path ...uint64) ([]byte, bool) {
	for _, num := range path {
		var ok bool
		if buf, ok = lenField(buf, num); !ok {
			return nil, false
		}
	}
	return buf, true
}

// stepTime is when a step ran: the seconds at (5,1,1), zero when absent.
func stepTime(payload []byte) time.Time {
	meta, ok := lenPath(payload, 5, 1)
	if !ok {
		return time.Time{}
	}
	sec, ok := varintField(meta, 1)
	if !ok || sec == 0 || sec > 1<<40 {
		return time.Time{}
	}
	return time.Unix(int64(sec), 0)
}

// modelOf is the model name in a gen_metadata row, at (3,28).
func modelOf(row []byte) string {
	m, ok := lenPath(row, 3, 28)
	if !ok || !utf8.Valid(m) {
		return ""
	}
	return strings.TrimSpace(string(m))
}

// branchOf is the branch in a trajectory_metadata_blob row, at (1,4).
func branchOf(row []byte) string {
	b, ok := lenPath(row, 1, 4)
	if !ok || !utf8.Valid(b) {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// An assistant step's response is field 20: the reply at 1 (repeated at 8),
// the reasoning summary at 3, announced tool calls at 7.
const (
	responseField = 20
	replySub      = 1
)

// stepTexts is what a step of the given type contributes as turn text. An
// assistant step with a response holds no turn unless it holds a reply.
func stepTexts(typ int, payload []byte) []string {
	switch typ {
	case userStepType:
		if p := userPrompt(payload); p != "" {
			return []string{p}
		}
	case assistantStepType:
		if resp, ok := lenField(payload, responseField); ok {
			reply, _ := lenField(resp, replySub)
			if t := strings.TrimSpace(string(reply)); t != "" && utf8.ValidString(t) {
				return []string{t}
			}
			return nil
		}
	}
	return allText(payload)
}

// A tool step holds the call at (5,4) — {1: id, 2: name, 3: JSON args} — and
// why it failed at (31,2). Type 132 keeps what the tool returned at (140,2,1).
const (
	toolMetaField   = 5
	toolCallSub     = 4
	toolNameSub     = 2
	toolArgsSub     = 3
	toolResultField = 140
	toolOutputSub   = 2
	toolErrorField  = 31
	toolErrorSub    = 2
)

// toolStepCall decodes a tool step; false when it names no tool.
func toolStepCall(payload []byte) (adapter.ToolCall, bool) {
	meta, _ := lenField(payload, toolMetaField)
	call, _ := lenField(meta, toolCallSub)
	name, _ := lenField(call, toolNameSub)
	if len(name) == 0 || !utf8.Valid(name) {
		return adapter.ToolCall{}, false
	}
	args, _ := lenField(call, toolArgsSub)
	tc := adapter.NewToolCall(string(name), args)
	result, _ := lenField(payload, toolResultField)
	out, _ := lenField(result, toolOutputSub)
	if text, ok := lenField(out, 1); ok && utf8.Valid(text) {
		tc.Output = adapter.ClipOutput(string(text))
	}
	if failure, ok := lenField(payload, toolErrorField); ok {
		tc.Failed = true
		if reason, _ := lenField(failure, toolErrorSub); utf8.Valid(reason) {
			tc.Error = adapter.ClipOutput(string(reason))
		}
	}
	return tc, true
}

// errorStepType is a step recording why a run stopped; the message is at
// (24,3,1), else the raw error at (24,3,2).
const errorStepType = 17

func errorText(payload []byte) string {
	e, ok := lenPath(payload, 24, 3)
	if !ok {
		return ""
	}
	for _, sub := range []uint64{1, 2} {
		if m, ok := lenField(e, sub); ok && utf8.Valid(m) {
			if t := adapter.Truncate(strings.Join(strings.Fields(adapter.StripControls(string(m))), " "), 160); t != "" {
				return t
			}
		}
	}
	return ""
}

// maxDepth bounds recursion: a hostile or corrupt blob can otherwise nest
// length-delimited fields until the stack gives out.
const maxDepth = 8

// walkStrings visits every length-delimited field that decodes as UTF-8 text,
// in wire order, descending first so nested prose is found before the parent
// bytes that contain it.
func walkStrings(buf []byte, depth int, fn func(string)) {
	if depth > maxDepth {
		return
	}
	for len(buf) > 0 {
		tag, n := binary.Uvarint(buf)
		if n <= 0 {
			return // not protobuf after all — stop, don't guess
		}
		buf = buf[n:]
		switch tag & 7 {
		case 0: // varint
			_, n := binary.Uvarint(buf)
			if n <= 0 {
				return
			}
			buf = buf[n:]
		case 1: // 64-bit
			if len(buf) < 8 {
				return
			}
			buf = buf[8:]
		case 2: // length-delimited: bytes, string, or a nested message
			size, n := binary.Uvarint(buf)
			if n <= 0 || size > uint64(len(buf[n:])) {
				return
			}
			end := n + int(size)
			field := buf[n:end]
			buf = buf[end:]
			// Nested messages first: the text is usually inside one, and a
			// submessage's raw bytes can themselves scan as valid UTF-8.
			if looksLikeMessage(field) {
				walkStrings(field, depth+1, fn)
				continue
			}
			if utf8.Valid(field) {
				fn(string(field))
			}
		case 5: // 32-bit
			if len(buf) < 4 {
				return
			}
			buf = buf[4:]
		default: // groups (3, 4) are deprecated and never appear here
			return
		}
	}
}

// looksLikeMessage reports whether bytes parse cleanly as a protobuf message
// all the way to their end. Prose almost never does, so this is what keeps
// the walk from descending into a sentence and shredding it.
func looksLikeMessage(buf []byte) bool {
	if len(buf) == 0 {
		return false
	}
	for len(buf) > 0 {
		tag, n := binary.Uvarint(buf)
		if n <= 0 || tag>>3 == 0 {
			return false // field number 0 is illegal
		}
		buf = buf[n:]
		switch tag & 7 {
		case 0:
			_, n := binary.Uvarint(buf)
			if n <= 0 {
				return false
			}
			buf = buf[n:]
		case 1:
			if len(buf) < 8 {
				return false
			}
			buf = buf[8:]
		case 2:
			size, n := binary.Uvarint(buf)
			if n <= 0 || size > uint64(len(buf[n:])) {
				return false
			}
			buf = buf[n+int(size):]
		case 5:
			if len(buf) < 4 {
				return false
			}
			buf = buf[4:]
		default:
			return false
		}
	}
	return true
}

// isProse filters the strings a step blob carries alongside its text: uuids,
// enum names, mime types, paths.
func isProse(s string) bool {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) < minTextLen || isUUID(s) {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "file://") {
		return false
	}
	// Serialized tool arguments ride along in the same blobs as the prose and
	// pass every other test here — they are mostly letters and have spaces.
	if (strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")) && strings.Contains(s, `":`) {
		return false
	}
	letters, printable := 0, 0
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			printable++
		case r < 0x20 || r == 0x7f:
			return false // control bytes mean this was never text
		default:
			printable++
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r > 0x7f {
				letters++
			}
		}
	}
	// Mostly letters, and enough words to be a sentence rather than a token.
	return printable > 0 && letters*2 > printable && strings.Contains(s, " ")
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}

// eachField calls fn for every top-level field of a protobuf message; b is the
// payload of a length-delimited field and v the value of a varint one.
func eachField(buf []byte, fn func(num uint64, v uint64, b []byte)) {
	for len(buf) > 0 {
		tag, n := binary.Uvarint(buf)
		if n <= 0 {
			return
		}
		buf = buf[n:]
		num := tag >> 3
		switch tag & 7 {
		case 0:
			v, n := binary.Uvarint(buf)
			if n <= 0 {
				return
			}
			buf = buf[n:]
			fn(num, v, nil)
		case 1:
			if len(buf) < 8 {
				return
			}
			buf = buf[8:]
		case 2:
			size, n := binary.Uvarint(buf)
			if n <= 0 || size > uint64(len(buf[n:])) {
				return
			}
			fn(num, 0, buf[n:n+int(size)])
			buf = buf[n+int(size):]
		case 5:
			if len(buf) < 4 {
				return
			}
			buf = buf[4:]
		default:
			return
		}
	}
}
