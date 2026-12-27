// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package apicontract

import "testing"

func TestParseGraphBackendRejectsRetiredNornicDB(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"", "neo4j"} {
		got, err := ParseGraphBackend(raw)
		if err != nil {
			t.Fatalf("ParseGraphBackend(%q) unexpected error: %v", raw, err)
		}
		if got != GraphBackendNeo4j {
			t.Fatalf("ParseGraphBackend(%q) = %q, want %q", raw, got, GraphBackendNeo4j)
		}
	}

	for _, raw := range []string{"nornicdb", "NornicDB", "nornic"} {
		if _, err := ParseGraphBackend(raw); err == nil {
			t.Fatalf("ParseGraphBackend(%q) error = nil, want error for retired backend", raw)
		}
	}
}
