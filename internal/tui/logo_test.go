package tui

import (
	"strings"
	"testing"
)

func TestLogoRendersAllRows(t *testing.T) {
	logo := Logo()
	if strings.TrimSpace(logo) == "" {
		t.Fatal("Logo returned empty string")
	}
	lines := strings.Split(logo, "\n")
	if len(lines) != 4 {
		t.Fatalf("Logo returned %d lines, want 4", len(lines))
	}
}
