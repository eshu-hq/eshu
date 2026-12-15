// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"slices"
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

// TestMatchExactPrecedenceAndDedup verifies ARN beats ID, exact beats derived,
// blank UIDs and duplicate UIDs are skipped, and multiple exact matches sort
// deterministically by FindingUID.
func TestMatchExactPrecedenceAndDedup(t *testing.T) {
	t.Parallel()
	inc := testIncident()
	inc.Summary = "id 0123456789abcdef0123456789abcdef Trojan:EC2/DNSDataExfiltration"
	f1 := testFinding()
	f2 := testFinding()
	f2.FindingUID = "cloud-security-finding:f0"
	f2.FindingARN = "" // matches via FindingID in summary
	derivedOnly := testFinding()
	derivedOnly.FindingUID = "cloud-security-finding:f9"
	derivedOnly.FindingARN = "arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/other"
	derivedOnly.FindingID = "ffffffffffffffffffffffffffffffff"
	blank := FindingCandidate{FindingARN: f1.FindingARN}

	edges, ambiguous := Match(inc, []FindingCandidate{blank, f1, f1, f2, derivedOnly})
	if ambiguous || len(edges) != 2 {
		t.Fatalf("Match = %+v ambiguous=%v, want 2 exact edges (derived ignored)", edges, ambiguous)
	}
	if edges[0].FindingUID != "cloud-security-finding:f0" || edges[0].ResolutionMethod != ResolutionFindingIDExact {
		t.Fatalf("edges[0] = %+v, want f0 via finding_id_exact", edges[0])
	}
	if edges[1].FindingUID != "cloud-security-finding:f1" || edges[1].ResolutionMethod != ResolutionFindingARNExact {
		t.Fatalf("edges[1] = %+v, want f1 via finding_arn_exact (ARN over ID)", edges[1])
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

// TestMatchDerivedSingleCandidateAndDedup proves the bounded derived tier
// links the sole same-account, same-type finding inside the window, skips
// cross-account / blank candidates, and deduplicates repeated FindingUIDs so
// duplicates do not falsely trigger ambiguity.
func TestMatchDerivedSingleCandidateAndDedup(t *testing.T) {
	t.Parallel()
	inc := testIncident()
	inc.AlertKey = "Trojan:EC2/DNSDataExfiltration in account 123456789012"
	f := testFinding()
	crossAccount := testFinding()
	crossAccount.FindingUID = "cloud-security-finding:other-acct"
	crossAccount.AccountID = "999999999999"
	noType := testFinding()
	noType.FindingUID = "cloud-security-finding:no-type"
	noType.FindingType = ""

	edges, ambiguous := Match(inc, []FindingCandidate{f, f, crossAccount, noType, {}})
	if ambiguous || len(edges) != 1 || edges[0].ResolutionMethod != ResolutionAccountTypeTimeWindow || edges[0].SourceConfidence != ConfidenceDerived {
		t.Fatalf("Match = %+v ambiguous=%v, want one derived edge", edges, ambiguous)
	}
}

// TestMatchDerivedAmbiguousWritesNothing proves two distinct derived
// candidates produce zero edges and the ambiguous signal.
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

// TestMatchUnrelatedAndZeroCreatedAt proves an incident with no finding
// evidence or zero CreatedAt never fabricates a derived edge.
func TestMatchUnrelatedAndZeroCreatedAt(t *testing.T) {
	t.Parallel()
	inc := testIncident()
	inc.AlertKey = "checkout-5xx"
	inc.Title = "Checkout high 5xx rate"
	if edges, ambiguous := Match(inc, []FindingCandidate{testFinding()}); ambiguous || len(edges) != 0 {
		t.Fatalf("unrelated Match = %v ambiguous=%v, want no edges", edges, ambiguous)
	}

	incZero := testIncident()
	incZero.AlertKey = "Trojan:EC2/DNSDataExfiltration in account 123456789012"
	incZero.CreatedAt = time.Time{}
	if edges, ambiguous := Match(incZero, []FindingCandidate{testFinding()}); ambiguous || len(edges) != 0 {
		t.Fatalf("zero CreatedAt Match = %v ambiguous=%v, want no edges", edges, ambiguous)
	}
}

// TestWithinWindowBoundariesAndSingleTimestamps pins exact ±15m boundaries,
// single-timestamp candidates (FirstSeenAt or LastSeenAt zero), and zero-time
// rejection.
func TestWithinWindowBoundariesAndSingleTimestamps(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 8, 16, 0, 0, 0, time.UTC)

	if withinWindow(base, FindingCandidate{}) {
		t.Fatal("candidate with both timestamps zero must not qualify")
	}
	onlyFirst := FindingCandidate{FirstSeenAt: base}
	if !withinWindow(base.Add(-DerivedWindow), onlyFirst) || !withinWindow(base.Add(DerivedWindow), onlyFirst) {
		t.Fatal("exact ±DerivedWindow boundaries must be inclusive for FirstSeenAt-only candidate")
	}
	if withinWindow(base.Add(-DerivedWindow-time.Second), onlyFirst) || withinWindow(base.Add(DerivedWindow+time.Second), onlyFirst) {
		t.Fatal("1s outside ±DerivedWindow must be rejected for FirstSeenAt-only candidate")
	}
	onlyLast := FindingCandidate{LastSeenAt: base}
	if !withinWindow(base.Add(-DerivedWindow), onlyLast) || !withinWindow(base.Add(DerivedWindow), onlyLast) {
		t.Fatal("exact ±DerivedWindow boundaries must be inclusive for LastSeenAt-only candidate")
	}
	if withinWindow(base.Add(-DerivedWindow-time.Second), onlyLast) || withinWindow(base.Add(DerivedWindow+time.Second), onlyLast) {
		t.Fatal("1s outside ±DerivedWindow must be rejected for LastSeenAt-only candidate")
	}
}

// TestExtractKeysTrailingPunctuationAndFindingKeys verifies prose delimiters
// around ARNs are excluded, trailing dots are stripped, extractAccount prefers
// ARN account over bare 12-digit fallback, and FindingKeys emits all 3 keys.
func TestExtractKeysTrailingPunctuationAndFindingKeys(t *testing.T) {
	t.Parallel()
	arn := "arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/abc"
	inc := IncidentEvidence{
		Title:   "Alert for (" + arn + "). See also <" + arn + ">; and {" + arn + "}.",
		Summary: "Trojan:EC2/DNSDataExfiltration id 0123456789abcdef0123456789abcdef",
	}
	keys := ExtractKeys(inc)
	want := []string{
		"0123456789abcdef0123456789abcdef",
		DerivedKey("123456789012", "Trojan:EC2/DNSDataExfiltration"),
		arn,
	}
	if !slices.Equal(keys, want) {
		t.Fatalf("ExtractKeys = %v, want %v", keys, want)
	}

	// Bare 12-digit account fallback when no ARN is present.
	incBare := IncidentEvidence{Summary: "account 222233334444 Trojan:EC2/DNSDataExfiltration"}
	if got := extractAccount(incBare); got != "222233334444" {
		t.Fatalf("extractAccount bare = %q, want 222233334444", got)
	}
	// ARN account takes precedence over an earlier bare 12-digit token.
	incBoth := IncidentEvidence{
		AlertKey: "ticket 999988887777",
		Title:    "finding " + arn,
	}
	if got := extractAccount(incBoth); got != "123456789012" {
		t.Fatalf("extractAccount ARN precedence = %q, want 123456789012", got)
	}
	if got := extractAccount(IncidentEvidence{Title: "no account"}); got != "" {
		t.Fatalf("extractAccount none = %q, want empty", got)
	}

	fKeys := FindingKeys(testFinding())
	wantFKeys := []string{
		testFinding().FindingARN,
		testFinding().FindingID,
		DerivedKey("123456789012", "Trojan:EC2/DNSDataExfiltration"),
	}
	if !slices.Equal(fKeys, wantFKeys) {
		t.Fatalf("FindingKeys = %v, want %v", fKeys, wantFKeys)
	}
	if got := FindingKeys(FindingCandidate{}); len(got) != 0 {
		t.Fatalf("FindingKeys(empty) = %v, want empty", got)
	}
	if got := FindingKeys(FindingCandidate{AccountID: "123456789012"}); len(got) != 0 {
		t.Fatalf("FindingKeys(account only) = %v, want empty", got)
	}
	if got := FindingKeys(FindingCandidate{FindingType: "Trojan:EC2/DNSDataExfiltration"}); len(got) != 0 {
		t.Fatalf("FindingKeys(type only) = %v, want empty", got)
	}
}

// TestMatchDerivedBoundaryGuards pins both sides of the derived-tier
// preconditions: empty account vs zero CreatedAt, and missing finding type vs
// out-of-window timestamps.
func TestMatchDerivedBoundaryGuards(t *testing.T) {
	t.Parallel()
	// Non-empty account + zero CreatedAt must not match even if a finding's
	// timestamp falls within ±DerivedWindow of the zero instant.
	incZeroTime := IncidentEvidence{
		IncidentUID: "incident:pagerduty:P-zero",
		AlertKey:    "Trojan:EC2/DNSDataExfiltration in account 123456789012",
	}
	epochFinding := testFinding()
	epochFinding.FindingARN = ""
	epochFinding.FindingID = ""
	epochFinding.FirstSeenAt = time.Time{}.Add(time.Minute)
	epochFinding.LastSeenAt = time.Time{}.Add(2 * time.Minute)
	if edges, ambiguous := Match(incZeroTime, []FindingCandidate{epochFinding}); ambiguous || len(edges) != 0 {
		t.Fatalf("zero CreatedAt Match = %+v ambiguous=%v, want nil, false", edges, ambiguous)
	}

	// Empty account + non-zero CreatedAt must not match even if a candidate
	// also has an empty AccountID and matching type inside the window.
	incNoAcct := IncidentEvidence{
		IncidentUID: "incident:pagerduty:P-noacct",
		AlertKey:    "Trojan:EC2/DNSDataExfiltration",
		CreatedAt:   time.Date(2026, 12, 8, 16, 5, 0, 0, time.UTC),
	}
	noAcctFinding := testFinding()
	noAcctFinding.FindingARN = ""
	noAcctFinding.FindingID = ""
	noAcctFinding.AccountID = ""
	if edges, ambiguous := Match(incNoAcct, []FindingCandidate{noAcctFinding}); ambiguous || len(edges) != 0 {
		t.Fatalf("empty account Match = %+v ambiguous=%v, want nil, false", edges, ambiguous)
	}

	// Matching type (ok == true) outside ±15m (withinWindow == false) must not link.
	incTypeMatch := IncidentEvidence{
		IncidentUID: "incident:pagerduty:P-stale",
		AlertKey:    "Trojan:EC2/DNSDataExfiltration in account 123456789012",
		CreatedAt:   time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC),
	}
	staleFinding := testFinding()
	staleFinding.FindingARN = ""
	staleFinding.FindingID = ""
	if edges, ambiguous := Match(incTypeMatch, []FindingCandidate{staleFinding}); ambiguous || len(edges) != 0 {
		t.Fatalf("out-of-window Match = %+v ambiguous=%v, want nil, false", edges, ambiguous)
	}

	// Non-matching type (ok == false) inside ±15m (withinWindow == true) must not link.
	incNoTypeMatch := IncidentEvidence{
		IncidentUID: "incident:pagerduty:P-notype",
		AlertKey:    "Unrelated alert in account 123456789012",
		CreatedAt:   time.Date(2026, 12, 8, 16, 5, 0, 0, time.UTC),
	}
	inWindowFinding := testFinding()
	inWindowFinding.FindingARN = ""
	inWindowFinding.FindingID = ""
	if edges, ambiguous := Match(incNoTypeMatch, []FindingCandidate{inWindowFinding}); ambiguous || len(edges) != 0 {
		t.Fatalf("missing finding type Match = %+v ambiguous=%v, want nil, false", edges, ambiguous)
	}
}
