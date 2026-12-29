// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package doc

import (
	"testing"
)

func TestLayer0DocContract(t *testing.T) {
	if FamilyDocument == "" {
		t.Fatalf("FamilyDocument must not be empty")
	}
	if TargetKindRepositoryRemoteURL == "" {
		t.Fatalf("TargetKindRepositoryRemoteURL must not be empty")
	}
	f := Fence{GenerationID: "g1"}
	if f.After(f) {
		t.Fatalf("fence must not be After itself")
	}
	w := Write{ScopeID: "s", GenerationID: "g"}
	_ = w
}
