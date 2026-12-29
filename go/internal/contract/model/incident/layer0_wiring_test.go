// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"testing"
)

func TestLayer0IncidentContract(t *testing.T) {
	if Family != "incident_security_finding" {
		t.Fatalf("Family = %q, want %q", Family, "incident_security_finding")
	}
	if EvidenceSource != "reducer/incident-security-finding" {
		t.Fatalf("EvidenceSource = %q, want %q", EvidenceSource, "reducer/incident-security-finding")
	}
	if DerivedWindow != 15*60*1e9 {
		t.Fatalf("DerivedWindow = %v, want 15m", DerivedWindow)
	}
	if ResolutionFindingIDExact != "finding_id_exact" {
		t.Fatalf("ResolutionFindingIDExact = %q, want %q", ResolutionFindingIDExact, "finding_id_exact")
	}
	if ResolutionFindingARNExact != "finding_arn_exact" {
		t.Fatalf("ResolutionFindingARNExact = %q, want %q", ResolutionFindingARNExact, "finding_arn_exact")
	}
	if ResolutionAccountTypeTimeWindow != "account_type_time_window" {
		t.Fatalf("ResolutionAccountTypeTimeWindow = %q, want %q", ResolutionAccountTypeTimeWindow, "account_type_time_window")
	}
	if ConfidenceExact != "exact" {
		t.Fatalf("ConfidenceExact = %q, want %q", ConfidenceExact, "exact")
	}
	if ConfidenceDerived != "derived" {
		t.Fatalf("ConfidenceDerived = %q, want %q", ConfidenceDerived, "derived")
	}
	if MatchedFieldTitle != "title" {
		t.Fatalf("MatchedFieldTitle = %q, want %q", MatchedFieldTitle, "title")
	}
	if MatchedFieldAlertKey != "alert_key" {
		t.Fatalf("MatchedFieldAlertKey = %q, want %q", MatchedFieldAlertKey, "alert_key")
	}
	if MatchedFieldSummary != "summary" {
		t.Fatalf("MatchedFieldSummary = %q, want %q", MatchedFieldSummary, "summary")
	}
	e := IncidentEvidence{IncidentUID: "i", Title: "title"}
	if e.IncidentUID == "" {
		t.Fatalf("IncidentEvidence must carry fields")
	}
}
