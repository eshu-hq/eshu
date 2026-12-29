// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"testing"
	"time"

	incidentv1 "github.com/eshu-hq/eshu-sdk/factschema/incident/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func onCall(userID, name string, level int, start, end string) incidentv1.OnCallEntry {
	return incidentv1.OnCallEntry{
		UserID: ptr(userID), DisplayName: ptr(name),
		EscalationLevel: ptr(level), EscalationPolicyID: ptr("PPOL1"),
		Start: ptr(start), End: ptr(end),
	}
}

func currentOnCalls(t *testing.T, summary map[string]any) []incidentv1.OnCallEntry {
	t.Helper()
	v, ok := summary["current_on_calls"]
	if !ok {
		return nil
	}
	entries, ok := v.([]incidentv1.OnCallEntry)
	if !ok {
		t.Fatalf("current_on_calls type = %T, want []OnCallEntry", v)
	}
	return entries
}

func TestBuildObservedScheduleDedupesAndDropsExpiredOnCalls(t *testing.T) {
	t.Parallel()
	ref := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	env := facts.Envelope{FencingToken: 9, ObservedAt: ref}
	active := onCall("PU1", "Alice", 1, "2026-12-01T08:00:00Z", "2026-12-01T16:00:00Z")
	dup := active
	expired := onCall("PU2", "Bob", 1, "2026-11-30T08:00:00Z", "2026-12-01T09:59:59Z")
	boundary := onCall("PU3", "Carol", 2, "2026-12-01T08:00:00Z", "2026-12-01T10:00:00Z")
	openEnded := incidentv1.OnCallEntry{UserID: ptr("PU4"), DisplayName: ptr("Dan"), EscalationLevel: ptr(1), Start: ptr("2026-12-01T08:00:00Z")}
	unparseable := onCall("PU5", "Eve", 3, "2026-12-01T08:00:00Z", "not-a-time")

	entity, _ := buildObservedSchedule(env, incidentv1.ObservedPagerDutySchedule{
		Provider: "pagerduty", ScheduleID: "PSCH1",
		CurrentOnCalls: []incidentv1.OnCallEntry{active, dup, expired, boundary, openEnded, unparseable},
	})
	got := currentOnCalls(t, entity.MetadataSummary)
	if len(got) != 4 {
		t.Fatalf("current_on_calls len = %d (%+v), want 4 (dup collapsed, expired dropped)", len(got), got)
	}
	wantUsers := []string{"PU1", "PU3", "PU4", "PU5"}
	for i, want := range wantUsers {
		if got[i].UserID == nil || *got[i].UserID != want {
			t.Fatalf("entry %d user = %v, want %s (deterministic first-occurrence order)", i, got[i].UserID, want)
		}
	}
}

func TestBuildObservedScheduleAllExpiredOmitsCurrentOnCalls(t *testing.T) {
	t.Parallel()
	ref := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	env := facts.Envelope{FencingToken: 9, ObservedAt: ref}
	entity, _ := buildObservedSchedule(env, incidentv1.ObservedPagerDutySchedule{
		Provider: "pagerduty", ScheduleID: "PSCH2",
		CurrentOnCalls: []incidentv1.OnCallEntry{
			onCall("PU1", "Alice", 1, "2026-11-30T08:00:00Z", "2026-12-01T00:00:00Z"),
		},
	})
	if _, ok := entity.MetadataSummary["current_on_calls"]; ok {
		t.Fatalf("current_on_calls present with only expired shifts: %+v", entity.MetadataSummary)
	}
}

func TestBuildObservedSchedulePreservesDistinctOnCalls(t *testing.T) {
	t.Parallel()
	ref := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	env := facts.Envelope{FencingToken: 9, ObservedAt: ref}
	entity, _ := buildObservedSchedule(env, incidentv1.ObservedPagerDutySchedule{
		Provider: "pagerduty", ScheduleID: "PSCH3",
		CurrentOnCalls: []incidentv1.OnCallEntry{
			onCall("PU1", "Alice", 1, "2026-12-01T08:00:00Z", "2026-12-01T16:00:00Z"),
			onCall("PU1", "Alice", 2, "2026-12-01T08:00:00Z", "2026-12-01T16:00:00Z"),
			onCall("PU1", "Alice", 1, "2026-12-01T16:00:00Z", "2026-12-02T00:00:00Z"),
			onCall("PU2", "Bob", 1, "2026-12-01T08:00:00Z", "2026-12-01T16:00:00Z"),
		},
	})
	if got := currentOnCalls(t, entity.MetadataSummary); len(got) != 4 {
		t.Fatalf("distinct entries len = %d, want 4 preserved", len(got))
	}
}
