package configbundle

import (
	"os"
	"testing"

	"github.com/maxpill/swrm/internal/testenv"
)

func TestMain(m *testing.M) {
	os.Exit(testenv.Run(m))
}
