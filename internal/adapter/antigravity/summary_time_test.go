// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package antigravity

import (
	"encoding/json"
	"testing"

	"github.com/maxpill/swrm/internal/adapter"
)

func TestSummaryCreatedOutOfRangeIsZero(t *testing.T) {
	got := rawSummaryCreated(createdSummary(1 << 40))
	if !got.IsZero() {
		t.Errorf("created = %v, want zero for seconds JSON cannot hold", got)
	}
	var sess adapter.Session
	summary{created: got}.apply(&sess)
	if _, err := json.Marshal(sess); err != nil {
		t.Errorf("session does not marshal: %v", err)
	}
}
