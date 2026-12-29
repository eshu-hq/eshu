// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"strings"
	"testing"

	contractcanonical "github.com/eshu-hq/eshu/go/internal/contract/canonical"
)

func TestContractCanonicalIndexKeyParity(t *testing.T) {
	t.Parallel()

	if contractcanonical.MaxIndexedKeyBytes != MaxIndexKeyBytes {
		t.Fatalf("contractcanonical.MaxIndexedKeyBytes = %d, graph.MaxIndexKeyBytes = %d, want equal 8000", contractcanonical.MaxIndexedKeyBytes, MaxIndexKeyBytes)
	}
	if MaxIndexKeyBytes != 8000 {
		t.Fatalf("MaxIndexKeyBytes = %d, want 8000", MaxIndexKeyBytes)
	}
	if contractcanonical.IndexValuePrefixBytes != IndexValuePrefixBytes {
		t.Fatalf("contractcanonical.IndexValuePrefixBytes = %d, graph.IndexValuePrefixBytes = %d, want equal 64", contractcanonical.IndexValuePrefixBytes, IndexValuePrefixBytes)
	}
	if IndexValuePrefixBytes != 64 {
		t.Fatalf("IndexValuePrefixBytes = %d, want 64", IndexValuePrefixBytes)
	}

	cases := []string{
		"short",
		strings.Repeat("a", 10),
		strings.Repeat("a", IndexValuePrefixBytes),
		strings.Repeat("a", IndexValuePrefixBytes+10),
		strings.Repeat("a", 80),
		strings.Repeat("a", IndexValuePrefixBytes-1) + "é" + strings.Repeat("b", 50),
		strings.Repeat("a", IndexValuePrefixBytes-2) + "é" + strings.Repeat("b", 50),
		"é" + strings.Repeat("a", 100),
		strings.Repeat("€", 30),
	}
	for _, s := range cases {
		gotContract := contractcanonical.IndexValuePrefix(s)
		gotGraph := IndexValuePrefix(s)
		if gotContract != gotGraph {
			t.Fatalf("IndexValuePrefix mismatch for %q: contract %q vs graph %q", s, gotContract, gotGraph)
		}
		if len(gotGraph) > IndexValuePrefixBytes {
			t.Fatalf("IndexValuePrefix len = %d > %d for %q", len(gotGraph), IndexValuePrefixBytes, s)
		}
	}
}
