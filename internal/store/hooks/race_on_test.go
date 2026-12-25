// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

//go:build race

package hooks

// The race detector makes the matcher about 20 times slower, and CI runners are slower still.
const raceSlowdown = 10
