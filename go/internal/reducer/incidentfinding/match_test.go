// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"testing"
	"time"
)

// testIncident is the shared incident fixture: a GuardDuty page whose
// alert_key carries the finding ARN.
func testIncident() IncidentEvidence {
	return IncidentEvidence{
		IncidentUID:  "incident:pagerduty:P1",
		ScopeID:      "pagerduty:svc",
		GenerationID: "gen-1",
		Title:        "GuardDuty finding in 123456789012",
		AlertKey:     "arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/abc",
		CreatedAt:    time.Date(2026, 12, 8, 16, 5, 0, 0, time.UTC),
	}
}

// testFinding is the finding the incident above names exactly.
func testFinding() FindingCandidate {
	return FindingCandidate{
		FindingUID:  "cloud-security-finding:f1",
		FindingID:   "0123456789abcdef0123456789abcdef",
		FindingARN:  "arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/abc",
		AccountID:   "123456789012",
		FindingType: "Trojan:EC2/DNSDataExfiltration",
		ScopeID:     "aws:123456789012:us-east-1",
		FirstSeenAt: time.Date(2026, 12, 8, 16, 0, 0, 0, time.UTC),
		LastSeenAt:  time.Date(2026, 12, 8, 16, 10, 0, 0, time.UTC),
	}
}

// TestMatchExactARN proves the finding_arn_exact tier wins and stamps the
// exact edge properties the arbiter contract requires.
func TestMatchExactARN(t *testing.T) {
	t.Parallel()
	edges, ambiguous := Match(testIncident(), []FindingCandidate{testFinding()})
	if ambiguous || len(edges) != 1 {
		t.Fatalf("Match = %v ambiguous=%v, want one exact edge", edges, ambiguous)
	}
	e := edges[0]
	if e.ResolutionMethod != ResolutionFindingARNExact || e.SourceConfidence != ConfidenceExact ||
		e.MatchedField != MatchedFieldAlertKey || e.FindingUID != testFinding().FindingUID ||
		e.ScopeID != "pagerduty:svc" || e.FindingScopeID != testFinding().ScopeID {
		t.Fatalf("edge = %+v, want finding_arn_exact/exact on alert_key", e)
	}
}

// TestMatchExactFindingID proves a bare 32-hex GuardDuty id in the summary
// resolves as finding_id_exact.
func TestMatchExactFindingID(t *testing.T) {
	t.Parallel()
	inc := testIncident()
	inc.AlertKey = ""
	inc.Summary = "finding 0123456789abcdef0123456789abcdef fired"
	edges, _ := Match(inc, []FindingCandidate{testFinding()})
	if len(edges) != 1 || edges[0].ResolutionMethod != ResolutionFindingIDExact || edges[0].MatchedField != MatchedFieldSummary {
		t.Fatalf("Match = %v, want one finding_id_exact edge on summary", edges)
	}
}

// TestMatchDerivedSingleCandidate proves the bounded derived tier links the
// sole same-account, same-type finding inside the window.
func TestMatchDerivedSingleCandidate(t *testing.T) {
	t.Parallel()
	inc := testIncident()
	inc.AlertKey = "Trojan:EC2/DNSDataExfiltration in account 123456789012"
	edges, ambiguous := Match(inc, []FindingCandidate{testFinding()})
	if ambiguous || len(edges) != 1 || edges[0].ResolutionMethod != ResolutionAccountTypeTimeWindow || edges[0].SourceConfidence != ConfidenceDerived {
		t.Fatalf("Match = %v ambiguous=%v, want one derived edge", edges, ambiguous)
	}
}

// TestMatchDerivedAmbiguousWritesNothing proves two derived candidates
// produce zero edges and the ambiguous signal.
func TestMatchDerivedAmbiguousWritesNothing(t *testing.T) {
	t.Parallel()
	inc := testIncident()
	inc.AlertKey = "Trojan:EC2/DNSDataExfiltration in account 123456789012"
	other := testFinding()
	other.FindingUID = "cloud-security-finding:f2"
	other.FindingARN = "arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/xyz"
	edges, ambiguous := Match(inc, []FindingCandidate{testFinding(), other})
	if !ambiguous || len(edges) != 0 {
		t.Fatalf("Match = %v ambiguous=%v, want zero edges, ambiguous", edges, ambiguous)
	}
}

// TestMatchUnrelatedStaysUnlinked proves an incident with no finding
// evidence never fabricates an edge.
func TestMatchUnrelatedStaysUnlinked(t *testing.T) {
	t.Parallel()
	inc := testIncident()
	inc.AlertKey = "checkout-5xx"
	inc.Title = "Checkout high 5xx rate"
	edges, ambiguous := Match(inc, []FindingCandidate{testFinding()})
	if ambiguous || len(edges) != 0 {
		t.Fatalf("Match = %v ambiguous=%v, want no edges", edges, ambiguous)
	}
}

// TestMatchDerivedOutsideWindowStaysUnlinked proves the ±15m bound is real:
// a finding seen an hour earlier does not link.
func TestMatchDerivedOutsideWindowStaysUnlinked(t *testing.T) {
	t.Parallel()
	inc := testIncident()
	inc.AlertKey = "Trojan:EC2/DNSDataExfiltration in account 123456789012"
	stale := testFinding()
	stale.FirstSeenAt = stale.FirstSeenAt.Add(-time.Hour)
	stale.LastSeenAt = stale.LastSeenAt.Add(-time.Hour)
	edges, _ := Match(inc, []FindingCandidate{stale})
	if len(edges) != 0 {
		t.Fatalf("Match = %v, want no edges outside window", edges)
	}
}

// TestExtractKeys proves the side-table keys cover the exact ARN, the exact
// id, and the derived account/type key.
func TestExtractKeys(t *testing.T) {
	t.Parallel()
	inc := testIncident()
	inc.Summary = "Trojan:EC2/DNSDataExfiltration id 0123456789abcdef0123456789abcdef"
	keys := ExtractKeys(inc)
	want := map[string]bool{
		testFinding().FindingARN: false,
		testFinding().FindingID:  false,
		DerivedKey("123456789012", "Trojan:EC2/DNSDataExfiltration"): false,
	}
	for _, k := range keys {
		if _, ok := want[k]; ok {
			want[k] = true
		}
	}
	for k, found := range want {
		if !found {
			t.Errorf("ExtractKeys = %v, missing %q", keys, k)
		}
	}
}
