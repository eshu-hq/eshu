// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"fmt"
	"os"
	"testing"
)

// TestMain runs the package tests, then removes the temporary component home
// the component extensions no-store probes install (componentHome), so no
// test run leaves a directory behind. Keep a single TestMain in this package:
// a lane that needs per-process setup or cleanup adds a call here.
func TestMain(m *testing.M) {
	code := m.Run()
	if err := removeComponentHome(); err != nil {
		fmt.Fprintf(os.Stderr, "remove probe component home: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}
