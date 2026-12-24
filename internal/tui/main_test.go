package tui

import (
	"os"
	"testing"
	"time"

	"github.com/maxpill/swrm/internal/testenv"
)

func TestMain(m *testing.M) {
	// The reader shows turn times in local time; goldens must not depend on the machine's zone.
	time.Local = time.UTC
	// Every test stubs openTab; one about a terminal without tabs says so.
	tabsSupported = func() bool { return true }
	os.Exit(testenv.Run(m))
}
