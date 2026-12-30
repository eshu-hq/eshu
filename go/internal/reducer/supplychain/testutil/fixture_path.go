// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"path/filepath"
	"runtime"
)

// coreTestdataPath resolves a fixture under supplychain/core/testdata from
// this source file's location, so a fixture loader here works no matter
// which sibling test package (each with its own working directory) calls it.
// The frozen corpora stay in core until their owning suites all relocate.
func coreTestdataPath(elem ...string) string {
	_, file, _, _ := runtime.Caller(0)
	parts := append([]string{filepath.Dir(file), "..", "core", "testdata"}, elem...)
	return filepath.Join(parts...)
}
