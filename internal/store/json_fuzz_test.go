// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package store

import (
	"bytes"
	"reflect"
	"slices"
	"testing"
)

func sameKeyOrder(a, b *keyOrder) bool {
	if a == nil || b == nil {
		return a == b
	}
	if !slices.Equal(a.keys, b.keys) || len(a.elems) != len(b.elems) {
		return false
	}
	for _, k := range a.keys {
		if !sameKeyOrder(a.sub[k], b.sub[k]) {
			return false
		}
	}
	for i := range a.elems {
		if !sameKeyOrder(a.elems[i], b.elems[i]) {
			return false
		}
	}
	return true
}

// A vendor document written back says what it said, in its own key order, and settles in one write.
func FuzzEncodeJSONLike(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `[]`, `"s"`, `null`,
		`{"z":1,"permission":{"bash":{"*":"deny","git *":"allow","*--force*":"deny"}},"a":[{"y":1,"b":2}]}`,
		`{"x": 1e400, "permission": {"bash": {"curl localhost*": "allow", "curl *": "deny"}}}`,
		`{"b":"x && y <b>","a":[10000000000000000001,{"d":1,"c":null}],"e":-0.0e-0}`,
		`{"dup":{"x":1},"dup":{"y":2},"k":"\u00e9\ud83d\ude00"}`,
		"{\n  \"mcp\": {},\n  \"$schema\": \"https://opencode.ai/config.json\"\n}\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, orig []byte) {
		var doc any
		if decodeJSON(orig, &doc) != nil {
			t.Skip()
		}
		out, err := encodeJSONLike(orig, doc)
		if err != nil {
			t.Fatalf("encode %q: %v", orig, err)
		}
		var back any
		if err := decodeJSON(out, &back); err != nil || !reflect.DeepEqual(doc, back) {
			t.Fatalf("round trip changed the document (%v)\nin:  %q\nout: %q", err, orig, out)
		}
		if len(bytes.TrimSpace(orig)) > 0 {
			want, _ := keyOrderOf(orig)
			got, err := keyOrderOf(out)
			if err != nil || !sameKeyOrder(want, got) {
				t.Fatalf("key order changed (%v)\nin:  %q\nout: %q", err, orig, out)
			}
		}
		if again, err := encodeJSONLike(out, back); err != nil || !bytes.Equal(again, out) {
			t.Fatalf("second write differs (%v)\nfirst:  %q\nsecond: %q", err, out, again)
		}
	})
}
