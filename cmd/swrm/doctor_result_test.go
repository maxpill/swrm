// Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"testing"

	"github.com/maxpill/swrm/internal/doctor"
)

func TestDoctorResultFailsOnFixSyncError(t *testing.T) {
	ok := []doctor.Check{{Name: "x", Status: doctor.OK}}
	if err := doctorResult(ok, nil); err != nil {
		t.Fatalf("clean run failed: %v", err)
	}
	if err := doctorResult(ok, errors.New("sync finished with 1 error(s)")); err == nil {
		t.Fatal("a failed --fix sync exited 0")
	}
	if err := doctorResult([]doctor.Check{{Name: "x", Status: doctor.Fail}}, nil); err == nil {
		t.Fatal("a failing check exited 0")
	}
}
