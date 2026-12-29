// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/runtime"
)

func TestBootstrapPostgresOpenerAvailable(t *testing.T) {
	t.Parallel()

	var opener runtime.BootstrapPostgresOpener
	_ = opener
}
