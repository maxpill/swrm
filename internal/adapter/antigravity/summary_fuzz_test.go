// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"encoding/json"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

// The summary's times are applied to every scanned conversation, cached ones
// included, so one JSON cannot hold would stop every cache save.
func FuzzSummaryTimes(f *testing.F) {
	f.Add(createdSummary(1790000000), "2026-09-25 14:17:20.028925+00:00")
	f.Add(createdSummary(1<<40), "0001-01-01 00:00:00+00:00")
	f.Add(protoBytes(summaryCreatedField, append(protoVarint(1, 1790000000), protoVarint(2, 1<<62)...)), "9999-12-31 23:59:59-23:59")
	f.Add([]byte{0x3a, 0xff}, "")
	f.Fuzz(func(t *testing.T, raw []byte, modified string) {
		var sess adapter.Session
		summary{created: rawSummaryCreated(raw), lastActive: parseSummaryTime(modified)}.apply(&sess)
		if _, err := json.Marshal(sess); err != nil {
			t.Errorf("summary times %v / %v do not marshal: %v", sess.CreatedAt, sess.LastActiveAt, err)
		}
	})
}
