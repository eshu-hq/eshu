// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"strings"
	"testing"
)

func TestCollectorGitServiceWiresGoTypesEnabledFromEnv(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("service.go")
	if err != nil {
		t.Fatalf("read service.go: %v", err)
	}
	if !strings.Contains(string(raw), "GoTypesEnabled:   githost.LoadGoTypesEnabledFromEnv(getenv)") {
		t.Fatalf("collector-git service.go must wire GoTypesEnabled via githost.LoadGoTypesEnabledFromEnv")
	}
}
