// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"testing"
)

func TestLayer0WorkitemContract(t *testing.T) {
	if FamilyWorkItem == "" || EvidenceSourceWorkItem == "" {
		t.Fatalf("family and evidence source must not be empty")
	}
	uid := NodeUID("scope", "provider", "wid-1")
	if uid == "" {
		t.Fatalf("NodeUID must not be empty")
	}
	if got := IncidentUID("inc-1"); got == "" {
		t.Fatalf("IncidentUID must not be empty")
	}
	e := Edge{Type: "TRACKS", TargetKey: "k"}
	if got := EdgeKey(e); got == "" {
		t.Fatalf("EdgeKey must not be empty")
	}
	f := Fence{GenerationID: "g1"}
	if f.After(f) {
		t.Fatalf("fence must not be After itself")
	}
}
