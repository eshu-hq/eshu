// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"strings"
	"testing"
)

func TestBootstrapWiringWiresGoTypesEnabledFromEnv(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("wiring.go")
	if err != nil {
		t.Fatalf("read wiring.go: %v", err)
	}
	if !strings.Contains(string(raw), "GoTypesEnabled:   githost.LoadGoTypesEnabledFromEnv(getenv)") {
		t.Fatalf("bootstrap-index wiring.go must wire GoTypesEnabled via githost.LoadGoTypesEnabledFromEnv")
	}
}
