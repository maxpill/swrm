// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package adapter

import "time"

// SaneTime is t, or zero when it falls outside 1970..9999: a vendor epoch in
// A date outside that range is one json.Marshal refuses, which would stop the session
// cache from saving.
func SaneTime(t time.Time) time.Time {
	if y := t.UTC().Year(); y < 1970 || y > 9999 || t.Year() > 9999 {
		return time.Time{}
	}
	return t
}
