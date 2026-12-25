// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAllTextSkipsIdsAndFindsTheProse(t *testing.T) {
	later := strings.TrimSpace(strings.Repeat("later and much longer ", 5))
	for _, tc := range []struct {
		name    string
		payload []byte
		want    []string
	}{
		{
			"prose behind ids",
			userPayload("Refactor the adapter layer and run the tests"),
			[]string{"Refactor the adapter layer and run the tests"},
		},
		{
			"wire order, each text once",
			slices.Concat(protoString(2, "the short one here"), protoString(3, later), protoString(4, "the short one here")),
			[]string{"the short one here", later},
		},
		{"uuids are not prose", protoString(2, phantomID), nil},
		{"paths are not prose", protoString(2, "/Users/test/some/long/path/file.go"), nil},
		{"single tokens are not prose", protoString(2, "generate_image_tool"), nil},
		{
			// Tool arguments share a blob with the prose and read as text:
			// mostly letters, plenty of spaces.
			"serialized tool arguments are not prose",
			protoString(2, `{"AbsolutePath": "/home/user/notes.md", "toolAction": "Viewing the file"}`),
			nil,
		},
		{"empty", nil, nil},
		{"not protobuf at all", []byte("\xff\xff\xff\xff\xff"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := allText(tc.payload); !slices.Equal(got, tc.want) {
				t.Errorf("allText() = %q, want %q", got, tc.want)
			}
		})
	}
}

// A sentence's bytes can themselves scan as a valid protobuf message. When
// that happens the walk must not descend and return a shredded fragment.
func TestAllTextDoesNotShredProse(t *testing.T) {
	text := "Use the built-in generate image tool to draw a map of the coast"
	if got := allText(protoBytes(9, protoString(2, text))); !slices.Equal(got, []string{text}) {
		t.Errorf("allText() = %q, want the whole sentence %q", got, text)
	}
}

func TestIsUUID(t *testing.T) {
	if !isUUID(phantomID) {
		t.Errorf("%q not recognised", phantomID)
	}
	for _, bad := range []string{"", "not-a-uuid", strings.Repeat("g", 36),
		"99999999-0000-1111-2222-33333333333", "99999999_0000_1111_2222_333333333333"} {
		if isUUID(bad) {
			t.Errorf("%q accepted as a uuid", bad)
		}
	}
}

// The payloads come from a CLI whose protobuf schema swrm does not control,
// so the decoders have to survive anything that lands in the column.
func FuzzStepDecoders(f *testing.F) {
	f.Add(userPayload("Refactor the adapter layer and run the tests"))
	f.Add(typedPayload("proceed"))
	f.Add(plannerStep("Done.", "thinking it over", toolCallMsg("run_command", `{"CommandLine":"ls"}`)))
	f.Add(toolStep132("edit_file", `{"Path":"/work/notes.md","Target":"a","Replacement":"b"}`, "The edit was applied."))
	f.Add(append(toolStep132("run_command", `{"CommandLine":["ls"]}`, ""), protoBytes(31, protoString(2, "exit status 1"))...))
	f.Add(protoString(2, phantomID))
	f.Add([]byte("plain text, no protobuf framing at all"))
	f.Add([]byte{})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	f.Fuzz(func(t *testing.T, payload []byte) {
		for _, typ := range []int{userStepType, assistantStepType} {
			for _, text := range stepTexts(typ, payload) {
				if strings.TrimSpace(text) == "" || !utf8.ValidString(text) {
					t.Errorf("type %d: a turn of %q", typ, text)
				}
			}
		}
		tc, ok := toolStepCall(payload)
		if ok != (tc.Name != "") || !utf8.ValidString(tc.Name+tc.Summary+tc.Output+tc.Error+tc.Diff) {
			t.Errorf("ok %v, call %#v", ok, tc)
		}
	})
}
