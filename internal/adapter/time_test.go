// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import (
	"encoding/json"
	"testing"
	"time"
)

func TestSaneTimeZeroesWhatJSONCannotHold(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   time.Time
		keep bool
	}{
		{"seconds", time.Unix(1790000000, 0), true},
		{"milliseconds read as seconds", time.Unix(1790000000000, 0), false},
		{"uint64 seconds wrapped negative", time.Unix(-1<<62, 0), false},
		{"1970 west of Greenwich", time.Unix(100, 0).In(time.FixedZone("w", -8*3600)), true},
		{"before 1970", time.Date(1969, 12, 31, 0, 0, 0, 0, time.UTC), false},
		{"zero", time.Time{}, false},
		{"last year JSON holds", time.Date(9999, 6, 1, 0, 0, 0, 0, time.UTC), true},
		{"year 10000 in its own zone", time.Date(9999, 12, 31, 23, 0, 0, 0, time.UTC).In(time.FixedZone("x", 2*3600)), false},
	} {
		got := SaneTime(tc.in)
		if tc.keep != !got.IsZero() {
			t.Errorf("%s: SaneTime(%v) = %v, keep = %v", tc.name, tc.in, got, tc.keep)
		}
		if _, err := json.Marshal(got); err != nil {
			t.Errorf("%s: %v does not marshal: %v", tc.name, got, err)
		}
	}
}
