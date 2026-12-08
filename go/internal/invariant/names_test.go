// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariant

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// nameConstantPattern matches one typed Name constant declaration in
// names.go, capturing the label value.
var nameConstantPattern = regexp.MustCompile(`(?m)^\tName\w+ Name = "([^"]+)"`)

// TestAllNamesMatchesDeclaredConstants proves AllNames is a complete
// registry: a new Name constant that is not registered (or a stale entry)
// fails here, so the docs parity below always sees the full closed set.
func TestAllNamesMatchesDeclaredConstants(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("names.go")
	if err != nil {
		t.Fatalf("read names.go: %v", err)
	}
	declared := map[string]bool{}
	for _, m := range nameConstantPattern.FindAllStringSubmatch(string(src), -1) {
		declared[m[1]] = true
	}
	if len(declared) == 0 {
		t.Fatal("no Name constants found in names.go; the pattern matched nothing")
	}
	registered := map[string]bool{}
	for _, n := range AllNames() {
		if n == "" {
			t.Error("AllNames contains an empty name")
		}
		if registered[n.String()] {
			t.Errorf("AllNames contains duplicate %q", n)
		}
		registered[n.String()] = true
	}
	for value := range declared {
		if !registered[value] {
			t.Errorf("Name constant %q is declared in names.go but missing from AllNames", value)
		}
	}
	for value := range registered {
		if !declared[value] {
			t.Errorf("AllNames entry %q has no Name constant in names.go", value)
		}
	}
}

// TestAllNamesDocumentedInTelemetryDocs proves every registered assertion
// name is documented where operators read the label values: this package's
// README call-site list, the public metrics reference, and the telemetry
// coverage doc. A new or misspelled name without docs fails here.
func TestAllNamesDocumentedInTelemetryDocs(t *testing.T) {
	t.Parallel()
	docs := []string{
		"README.md",
		"../../../docs/public/reference/telemetry/metrics.md",
		"../../../docs/internal/observability/telemetry-coverage-runtime-surfaces.md",
	}
	for _, path := range docs {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for _, n := range AllNames() {
			if !strings.Contains(string(data), n.String()) {
				t.Errorf("invariant name %q is not documented in %s", n, path)
			}
		}
	}
}
