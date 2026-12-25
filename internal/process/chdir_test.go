// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package process

import (
	"path/filepath"
	"testing"
)

func TestExecFailsWhenChdirFails(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	// A broken cwd must stop the launch; running the CLI in the wrong
	// directory is worse than not running it. (If this regresses the test
	// would exec /usr/bin/true and replace the test process.)
	if err := Exec(Spec{Cmd: "/usr/bin/true", Dir: missing}); err == nil {
		t.Fatal("Exec continued after a failed chdir")
	}
}
