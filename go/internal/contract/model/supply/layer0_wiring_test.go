// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"testing"
)

func TestLayer0SupplyContract(t *testing.T) {
	n := Node{ID: "n1"}
	if n.ID == "" {
		t.Fatalf("Node must carry ID")
	}
	e := Edge{Type: "CONTAINS", TargetKey: "b"}
	if e.Type == "" || e.TargetKey == "" {
		t.Fatalf("Edge must carry type and target")
	}
	w := Write{ScopeID: "s", GenerationID: "g", Family: "supply"}
	if w.EvidenceSource() == "" {
		t.Fatalf("Write.EvidenceSource must not be empty")
	}
	f := Fence{GenerationID: "g1"}
	g := Fence{GenerationID: "g1"}
	if !f.Equal(g) {
		t.Fatalf("equal fences must report Equal")
	}
}
