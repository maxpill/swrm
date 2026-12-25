// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package session

import (
	"errors"
	"fmt"
	"os"

	"github.com/maxpill/swrm/internal/account"
	"github.com/maxpill/swrm/internal/adapter"
	"github.com/maxpill/swrm/internal/process"
)

// ErrDirGone means the folder a session ran in is no longer there.
var ErrDirGone = errors.New("no longer exists")

// Resume is everything needed to reopen s: the adapter's command, a
// directory that still exists, and the environment pointing the CLI at the
// home the session was found in.
func Resume(a adapter.Adapter, s adapter.Session) (process.Spec, []string, error) {
	spec, err := a.ResumeCommand(s)
	if err != nil {
		return spec, nil, err
	}
	if spec.Dir != "" {
		if st, err := os.Stat(spec.Dir); err != nil || !st.IsDir() {
			return spec, nil, fmt.Errorf("cannot resume: %s %w", spec.Dir, ErrDirGone)
		}
	}
	env, err := account.SessionEnv(s)
	return spec, env, err
}
