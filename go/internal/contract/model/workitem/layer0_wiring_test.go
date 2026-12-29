// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"testing"
)

func TestLayer0WorkitemContract(t *testing.T) {
	if FamilyWorkItem != "work_item_graph" {
		t.Fatalf("FamilyWorkItem = %q, want %q", FamilyWorkItem, "work_item_graph")
	}
	if EvidenceSourceWorkItem != "reducer/work-item-graph" {
		t.Fatalf("EvidenceSourceWorkItem = %q, want %q", EvidenceSourceWorkItem, "reducer/work-item-graph")
	}
	if FamilyIncidentTracking != "incident_work_item_tracking" {
		t.Fatalf("FamilyIncidentTracking = %q, want %q", FamilyIncidentTracking, "incident_work_item_tracking")
	}
	if EvidenceSourceTracking != "reducer/incident-work-item-tracking" {
		t.Fatalf("EvidenceSourceTracking = %q, want %q", EvidenceSourceTracking, "reducer/incident-work-item-tracking")
	}
	if LabelWorkItem != "WorkItem" {
		t.Fatalf("LabelWorkItem = %q, want %q", LabelWorkItem, "WorkItem")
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
