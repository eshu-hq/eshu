// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"math"
	"testing"
	"time"

	incidentv1 "github.com/eshu-hq/eshu-sdk/factschema/incident/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func ptr[T any](v T) *T { return &v }

// TestBuildObservedEscalationPolicySummaryBranches pins every conditional
// summary key and first-service selection so a flipped condition changes
// the built entity (mutation coverage for the summary map).
func TestBuildObservedEscalationPolicySummaryBranches(t *testing.T) {
	t.Parallel()
	env := facts.Envelope{FencingToken: 3, ObservedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}

	full, teams := buildObservedEscalationPolicy(env, incidentv1.ObservedPagerDutyEscalationPolicy{
		Provider: "pagerduty", PolicyID: " PPOL1 ", Name: ptr("Primary"),
		NumLoops: ptr(2), ServiceIDs: []string{" PSVC1 ", "PSVC2"}, ServiceNames: []string{" Checkout "},
		Rules:   []incidentv1.EscalationRule{{EscalationDelayInMinutes: ptr(5)}},
		TeamIDs: []string{"PTEAM1", "  ", "PTEAM2"}, TeamNames: []string{" Core ", "", "Edge"},
	})
	if full.ServiceID != "PSVC1" || full.ServiceName != "Checkout" {
		t.Fatalf("service selection = %q/%q, want PSVC1/Checkout", full.ServiceID, full.ServiceName)
	}
	for _, key := range []string{"num_loops", "service_ids", "service_names", "rules"} {
		if _, ok := full.MetadataSummary[key]; !ok {
			t.Fatalf("summary missing %q: %+v", key, full.MetadataSummary)
		}
	}
	if len(teams) != 2 || teams[0].Name != "Core" || teams[1].EntityID != "PTEAM2" || teams[1].Name != "Edge" {
		t.Fatalf("teams = %+v, want Core + PTEAM2/Edge (blank id skipped)", teams)
	}

	bare, bareTeams := buildObservedEscalationPolicy(env, incidentv1.ObservedPagerDutyEscalationPolicy{
		Provider: "pagerduty", PolicyID: "PPOL2",
	})
	if len(bare.MetadataSummary) != 0 {
		t.Fatalf("bare summary = %+v, want empty", bare.MetadataSummary)
	}
	if bare.ServiceID != "" || bare.ServiceName != "" || bareTeams != nil {
		t.Fatalf("bare entity = %+v teams=%+v", bare, bareTeams)
	}
	if bare.Name != "PPOL2" {
		t.Fatalf("bare name fallback = %q, want PPOL2", bare.Name)
	}
}

func TestBuildObservedScheduleSummaryBranches(t *testing.T) {
	t.Parallel()
	env := facts.Envelope{FencingToken: 4, ObservedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}

	full, _ := buildObservedSchedule(env, incidentv1.ObservedPagerDutySchedule{
		Provider: "pagerduty", ScheduleID: " PSCH1 ", TimeZone: ptr("UTC"),
		EscalationPolicyIDs: []string{" PPOL9 "}, CurrentOnCalls: []incidentv1.OnCallEntry{{UserID: ptr("PU1")}},
	})
	if full.EscalationPolicyID != "PPOL9" {
		t.Fatalf("escID = %q, want PPOL9", full.EscalationPolicyID)
	}
	for _, key := range []string{"time_zone", "escalation_policy_ids", "current_on_calls"} {
		if _, ok := full.MetadataSummary[key]; !ok {
			t.Fatalf("summary missing %q: %+v", key, full.MetadataSummary)
		}
	}

	bare, _ := buildObservedSchedule(env, incidentv1.ObservedPagerDutySchedule{Provider: "pagerduty", ScheduleID: "PSCH2"})
	if len(bare.MetadataSummary) != 0 || bare.EscalationPolicyID != "" {
		t.Fatalf("bare schedule = %+v", bare)
	}
	if bare.Name != "PSCH2" {
		t.Fatalf("bare name fallback = %q, want PSCH2", bare.Name)
	}
}

func TestBuildAppliedResourceIdentityBranches(t *testing.T) {
	t.Parallel()
	env := facts.Envelope{FencingToken: 5, ObservedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}

	if _, ok := buildAppliedPagerDutyResource(env, incidentv1.AppliedPagerDutyResource{TerraformStateAddress: "  "}); ok {
		t.Fatal("blank identity built ok, want not ok")
	}
	byAddr, ok := buildAppliedPagerDutyResource(env, incidentv1.AppliedPagerDutyResource{
		TerraformStateAddress: "pagerduty_service.checkout", ResourceClass: "service",
	})
	if !ok || byAddr.EntityID != "pagerduty_service.checkout" || byAddr.EntityKind != "applied_service" {
		t.Fatalf("byAddr = %+v ok=%v", byAddr, ok)
	}
	byOID, ok := buildAppliedPagerDutyResource(env, incidentv1.AppliedPagerDutyResource{
		ProviderObjectID: ptr(" PSVC9 "), TerraformStateAddress: "pagerduty_service.other",
	})
	if !ok || byOID.EntityID != "PSVC9" || byOID.EntityKind != "applied_resource" {
		t.Fatalf("byOID = %+v ok=%v", byOID, ok)
	}
}

func TestBuildIncidentRecordFallbackBranches(t *testing.T) {
	t.Parallel()
	env := facts.Envelope{FencingToken: 6, ObservedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}

	full := buildIncidentRecord(env, incidentv1.IncidentRecord{
		Provider: "pagerduty", ProviderIncidentID: " PINC1 ",
		Service:          &incidentv1.ServiceReference{ID: ptr("PSVC1"), Summary: ptr("Checkout")},
		EscalationPolicy: &incidentv1.ServiceReference{ID: ptr("PPOL1"), Summary: ptr("Primary")},
		Teams:            []incidentv1.ServiceReference{{ID: ptr("PTEAM1"), Summary: ptr("Core")}},
		Priority:         &incidentv1.ServiceReference{Summary: ptr("P1")},
		IncidentNumber:   ptr(int64(42)),
		AlertCount:       ptr(7),
		CreatedAt:        ptr("2026-12-01T09:00:00Z"),
		UpdatedAt:        ptr("bad-time"),
	})
	if full.ServiceID != "PSVC1" || full.ServiceName != "Checkout" || full.EscalationPolicyID != "PPOL1" {
		t.Fatalf("pointer fallbacks = %+v", full)
	}
	if len(full.TeamIDs) != 1 || full.TeamIDs[0] != "PTEAM1" || full.Severity != "P1" || full.IncidentNumber != "42" {
		t.Fatalf("teams/severity/number = %+v", full)
	}
	if full.AlertCount != 7 || full.CreatedAt == nil || full.IncidentUpdatedAt != nil {
		t.Fatalf("count/times = %+v", full)
	}
	if full.IncidentID != "PINC1" {
		t.Fatalf("incident id = %q, want PINC1", full.IncidentID)
	}

	bare := buildIncidentRecord(env, incidentv1.IncidentRecord{
		Provider: "pagerduty", ProviderIncidentID: "PINC2",
		ServiceID: ptr(" PSVC2 "), EscalationPolicyID: ptr("PPOL2"),
		TeamIDs: []string{"PTEAM9"}, AlertCount: ptr(-3), Urgency: ptr("high"),
	})
	if bare.ServiceID != "PSVC2" || bare.EscalationPolicyID != "PPOL2" || len(bare.TeamIDs) != 1 || bare.TeamIDs[0] != "PTEAM9" {
		t.Fatalf("scalar fallbacks = %+v", bare)
	}
	if bare.AlertCount != 0 || bare.Severity != "high" || bare.CreatedAt != nil {
		t.Fatalf("bare count/severity/times = %+v", bare)
	}
}

// TestBuildIncidentRecordTeamFallbackLogic pins the team fallback
// conjunction: scalar TeamIDs win when both shapes are present, a team
// reference with a blank summary contributes its ID but no name, and
// team entities fall back to the ID as name when names run short.
func TestBuildIncidentRecordTeamFallbackLogic(t *testing.T) {
	t.Parallel()
	env := facts.Envelope{FencingToken: 7, ObservedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}

	both := buildIncidentRecord(env, incidentv1.IncidentRecord{
		Provider: "pagerduty", ProviderIncidentID: "PINC3",
		TeamIDs: []string{"PTEAM1"}, TeamNames: []string{"Core"},
		Teams: []incidentv1.ServiceReference{{ID: ptr("PTEAMX"), Summary: ptr("Other")}},
	})
	if len(both.TeamIDs) != 1 || both.TeamIDs[0] != "PTEAM1" || len(both.TeamNames) != 1 || both.TeamNames[0] != "Core" {
		t.Fatalf("both-shapes teams = %v/%v, want scalar TeamIDs to win", both.TeamIDs, both.TeamNames)
	}

	blankSummary := buildIncidentRecord(env, incidentv1.IncidentRecord{
		Provider: "pagerduty", ProviderIncidentID: "PINC4",
		Teams: []incidentv1.ServiceReference{
			{ID: ptr("PTEAM1"), Summary: ptr("  ")},
			{ID: ptr(" "), Summary: ptr("Ghost")},
		},
	})
	if len(blankSummary.TeamIDs) != 1 || blankSummary.TeamIDs[0] != "PTEAM1" {
		t.Fatalf("blank-summary team ids = %v, want [PTEAM1]", blankSummary.TeamIDs)
	}
	if len(blankSummary.TeamNames) != 1 || blankSummary.TeamNames[0] != "Ghost" {
		t.Fatalf("blank-summary team names = %v, want [Ghost] only", blankSummary.TeamNames)
	}

	entities := buildTeamEntities(env, "pagerduty", []string{"PTEAM1", "PTEAM2"}, []string{"Core"})
	if len(entities) != 2 || entities[0].Name != "Core" || entities[1].Name != "PTEAM2" {
		t.Fatalf("short-names teams = %+v, want second name to fall back to ID", entities)
	}
}

func TestClampInt32Bounds(t *testing.T) {
	t.Parallel()
	cases := map[int64]int32{-1: 0, 0: 0, 7: 7, math.MaxInt32: math.MaxInt32, math.MaxInt32 + 1: math.MaxInt32, math.MaxInt64: math.MaxInt32}
	for in, want := range cases {
		if got := clampInt32(in); got != want {
			t.Fatalf("clampInt32(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestParseRFC3339Branches(t *testing.T) {
	t.Parallel()
	if parseRFC3339("  ") != nil || parseRFC3339("bad") != nil {
		t.Fatal("blank/bad timestamps must parse to nil")
	}
	parsed := parseRFC3339(" 2026-12-01T10:00:00+02:00 ")
	if parsed == nil || parsed.Location() != time.UTC || parsed.Hour() != 8 {
		t.Fatalf("parsed = %v, want 08:00 UTC", parsed)
	}
}

func TestFirstNonBlankAndSetIfNonEmpty(t *testing.T) {
	t.Parallel()
	if got := firstNonBlank(" ", " x ", "y"); got != "x" {
		t.Fatalf("firstNonBlank = %q, want x", got)
	}
	if got := firstNonBlank(" ", ""); got != "" {
		t.Fatalf("firstNonBlank(all blank) = %q, want empty", got)
	}
	dst := map[string]any{}
	setIfNonEmpty(dst, "a", "  ")
	setIfNonEmpty(dst, "b", " v ")
	if _, ok := dst["a"]; ok || dst["b"] != "v" {
		t.Fatalf("setIfNonEmpty = %+v", dst)
	}
}
