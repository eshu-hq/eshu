// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

func TestVerifyRegressionMultiTargetPartialLapseUnionAndCrossService(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)
	baseDay := now.Add(-24 * time.Hour)

	accounts := []cloudposture.AccountMetadataRow{
		{AccountID: "111111111111", Alias: "acct-one"},
		{AccountID: "222222222222", Alias: "acct-two"},
		{AccountID: "333333333333", Alias: "acct-sechub"},
	}
	posture := []cloudposture.PostureRow{
		// Account 111111111111 healthy EC2 + healthy ECR repo
		activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000011", "ACTIVE", false, fresh),
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "111111111111", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:repo1", RepositoryName: "checkout-svc", ScanStatus: "ACTIVE",
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
		// Account 222222222222 has NO posture rows at all!
		// Account 333333333333 has ONLY securityhub posture (no inspector2 vulnerability scanner!)
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "securityhub",
			AccountID: "333333333333", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
			ResourceID: "i-0a00000000000033", ScanStatus: "ACTIVE",
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
	}

	items := []WorkItem{
		// Multi-account ticket: 111 healthy, 222 missing posture -> MUST be SCAN_LAPSED_UNVERIFIED!
		{WorkItemKey: "SEC-M1", Title: "Patch 111111111111,222222222222", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		// CVE ticket on account with ONLY securityhub posture -> MUST NOT be VERIFIED_DONE!
		{WorkItemKey: "SEC-M2", Title: "Patch CVE-2026-0001 in 333333333333", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		// Ticket targeting BOTH EC2 instance AND ECR repo (both clean & active) -> union match -> VERIFIED_DONE!
		{WorkItemKey: "SEC-M3", Title: "Patch i-0a00000000000011 and checkout-svc", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		// LaunchTemplate-only ticket with no account/instance -> must NOT match org-wide posture -> SCAN_LAPSED_UNVERIFIED!
		{WorkItemKey: "SEC-M4", Title: "Patch lt-0deadbeef12345678", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
	}

	corr := CorrelateWorkItems(CorrelationInput{
		WorkItems: items,
		Accounts:  accounts,
		Posture:   posture,
	})
	ver := VerifyTickets(VerificationInput{
		EvaluatedAt:         now,
		BaselineDate:        baseDay,
		ScanFreshnessWindow: 48 * time.Hour,
		WorkItems:           items,
		Correlations:        corr.Correlations,
		Accounts:            accounts,
		Posture:             posture,
	})
	byKey := map[string]TicketVerification{}
	for _, v := range ver.Verdicts {
		byKey[v.WorkItemKey] = v
	}

	if byKey["SEC-M1"].Verdict != VerdictScanLapsedUnverified {
		t.Fatalf("SEC-M1 missing target 222222222222 must be SCAN_LAPSED_UNVERIFIED, got %+v", byKey["SEC-M1"])
	}
	if byKey["SEC-M2"].Verdict != VerdictScanLapsedUnverified {
		t.Fatalf("SEC-M2 securityhub-only posture must not verify CVE ticket, got %+v", byKey["SEC-M2"])
	}
	if byKey["SEC-M3"].Verdict != VerdictVerifiedDone {
		t.Fatalf("SEC-M3 EC2+ECR union ticket must be VERIFIED_DONE, got %+v", byKey["SEC-M3"])
	}
	if byKey["SEC-M4"].Verdict != VerdictScanLapsedUnverified {
		t.Fatalf("SEC-M4 LaunchTemplate-only ticket must not match org-wide posture, got %+v", byKey["SEC-M4"])
	}
}

func TestVerifyRegressionTrustedAdvisorFreshnessStatusAndNoPostureFallback(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)
	stale := now.Add(-72 * time.Hour)
	baseDay := now.Add(-24 * time.Hour)

	posture := []cloudposture.PostureRow{
		activePosture("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000001", "ACTIVE", false, fresh),
	}
	taChecks := []cloudposture.TrustedAdvisorCheckRow{
		{AccountID: "123456789012", CheckID: "ta-not-avail", Status: "NOT_AVAILABLE", LastUpdatedAt: timePtr(fresh)},
		{AccountID: "123456789012", CheckID: "ta-stale-ok", Status: "OK", LastUpdatedAt: timePtr(stale)},
		{AccountID: "123456789012", CheckID: "ta-nil-time", Status: "OK", LastUpdatedAt: nil},
		{AccountID: "123456789012", CheckID: "ta-good-ok", Status: "OK", LastUpdatedAt: timePtr(fresh)},
	}

	items := []WorkItem{
		// Missing TA observation in healthy Inspector2 account must NOT fall back to Inspector2 posture!
		{WorkItemKey: "TA-1", Title: "Fix ta-check:ta-missing-chk in 123456789012", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		// NOT_AVAILABLE status must NOT be VERIFIED_DONE!
		{WorkItemKey: "TA-2", Title: "Fix ta-not-avail in 123456789012", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		// Stale OK check must NOT be VERIFIED_DONE!
		{WorkItemKey: "TA-3", Title: "Fix ta-stale-ok in 123456789012", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		// Nil LastUpdatedAt must NOT be VERIFIED_DONE!
		{WorkItemKey: "TA-4", Title: "Fix ta-nil-time in 123456789012", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		// Multi-check where one is OK and one is missing -> SCAN_LAPSED_UNVERIFIED!
		{WorkItemKey: "TA-5", Title: "Fix ta-good-ok and ta-check:ta-absent in 123456789012", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
	}

	corr := CorrelateWorkItems(CorrelationInput{
		WorkItems:            items,
		Posture:              posture,
		TrustedAdvisorChecks: taChecks,
	})
	ver := VerifyTickets(VerificationInput{
		EvaluatedAt:          now,
		BaselineDate:         baseDay,
		ScanFreshnessWindow:  48 * time.Hour,
		WorkItems:            items,
		Correlations:         corr.Correlations,
		Posture:              posture,
		TrustedAdvisorChecks: taChecks,
	})
	byKey := map[string]TicketVerification{}
	for _, v := range ver.Verdicts {
		byKey[v.WorkItemKey] = v
	}

	for _, key := range []string{"TA-1", "TA-2", "TA-3", "TA-4", "TA-5"} {
		if byKey[key].Verdict != VerdictScanLapsedUnverified {
			t.Fatalf("%s must be SCAN_LAPSED_UNVERIFIED, got %+v", key, byKey[key])
		}
	}
}

func TestVerifyRegressionIaCDoesNotHijackUnrelatedTicketsAndStatusCategoryStall(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)
	oldClosed := now.Add(-30 * 24 * time.Hour)

	posture := []cloudposture.PostureRow{
		activePosture("444444444444", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000009", "ACTIVE", false, fresh),
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "444444444444", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:ecr44", RepositoryName: "billing-api", ScanStatus: "ACTIVE",
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
	}
	taChecks := []cloudposture.TrustedAdvisorCheckRow{
		{AccountID: "444444444444", CheckID: "ta-mfa-check", Status: "OK", LastUpdatedAt: timePtr(fresh)},
	}
	regressions := []AMIRegressionSignal{
		{
			AccountID:        "444444444444",
			Region:           "us-east-1",
			LaunchTemplateID: "lt-0regressed1234567",
			AutoScalingGroup: "web-fleet-asg",
			ResourceID:       "i-0a00000000000099",
			RegressedAMIID:   "ami-0old1111222233334",
			ReintroducedCVEs: []string{"CVE-2026-4444"},
		},
	}

	items := []WorkItem{
		// Done TA-only ticket in regressed account must be VERIFIED_DONE, NOT REGRESSED_BY_IAC!
		{WorkItemKey: "REG-1", Title: "Fix ta-mfa-check in 444444444444", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(oldClosed)},
		// Done ECR-only ticket in regressed account must be VERIFIED_DONE, NOT REGRESSED_BY_IAC!
		{WorkItemKey: "REG-2", Title: "Patch billing-api in 444444444444", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(oldClosed)},
		// Done unrelated EC2 instance ticket in regressed account must be VERIFIED_DONE, NOT REGRESSED_BY_IAC!
		{WorkItemKey: "REG-3", Title: "Patch i-0a00000000000009", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(oldClosed)},
		// Done unrelated EC2 instance + reintroduced CVE ticket must NOT be hijacked by unrelated ASG regression!
		{WorkItemKey: "REG-5", Title: "Patch CVE-2026-4444 on i-0a00000000000009", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(oldClosed)},
		// Done account-wide CVE ticket without specific compute target MUST still match reintroduced CVE regression!
		{WorkItemKey: "REG-6", Title: "Patch CVE-2026-4444 in 444444444444", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(oldClosed)},
		// Open ticket with custom status "In Review", StatusCategory "In Progress", and stale ResolvedAt must NOT be treated as Done!
		{
			WorkItemKey: "REG-4", Title: "Review i-0a00000000000009",
			Status: "In Review", StatusCategory: "In Progress", Assignee: "bob",
			UpdatedAt: timePtr(fresh), ResolvedAt: timePtr(oldClosed),
		},
	}

	corr := CorrelateWorkItems(CorrelationInput{
		WorkItems:            items,
		Posture:              posture,
		TrustedAdvisorChecks: taChecks,
		Regressions:          regressions,
	})
	ver := VerifyTickets(VerificationInput{
		EvaluatedAt:          now,
		BaselineDate:         now.Add(-24 * time.Hour),
		ScanFreshnessWindow:  48 * time.Hour,
		StallThreshold:       14 * 24 * time.Hour,
		WorkItems:            items,
		Correlations:         corr.Correlations,
		Posture:              posture,
		TrustedAdvisorChecks: taChecks,
		Regressions:          regressions,
	})
	byKey := map[string]TicketVerification{}
	for _, v := range ver.Verdicts {
		byKey[v.WorkItemKey] = v
	}

	for _, key := range []string{"REG-1", "REG-2", "REG-3", "REG-5"} {
		if byKey[key].Verdict != VerdictVerifiedDone {
			t.Fatalf("%s must not be hijacked by REGRESSED_BY_IAC, got %+v", key, byKey[key])
		}
		if byKey[key].StalledDurationDays != 0 {
			t.Fatalf("%s Done ticket must never set StalledDurationDays, got %d", key, byKey[key].StalledDurationDays)
		}
	}
	if byKey["REG-6"].Verdict != VerdictRegressedByIaC {
		t.Fatalf("REG-6 account-wide reintroduced CVE ticket must be REGRESSED_BY_IAC, got %+v", byKey["REG-6"])
	}
	if byKey["REG-4"].Verdict != VerdictInProgressActive {
		t.Fatalf("REG-4 custom status with StatusCategory=In Progress and stale ResolvedAt must not be Done, got %+v", byKey["REG-4"])
	}
}

func TestVerifyRegressionUnticketedExposuresCoverageAndFindingsAccumulation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	accounts := []cloudposture.AccountMetadataRow{
		{AccountID: "111111111111", Alias: "acct-done"},
		{AccountID: "222222222222", Alias: "acct-ta"},
		{AccountID: "333333333333", Alias: "acct-cve"},
		{AccountID: "444444444444", Alias: "acct-ecr-other"},
	}
	posture := []cloudposture.PostureRow{
		// Account 111: only has a DONE ticket -> must be unticketed!
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "111111111111", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
			ResourceID: "i-0111111111111111", ScanStatus: "ACTIVE", CriticalCount: 1, TotalFindingsCount: 1,
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
		// Account 222: only has an open TA-only ticket -> must be unticketed!
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "222222222222", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
			ResourceID: "i-0222222222222222", ScanStatus: "ACTIVE", CriticalCount: 1, TotalFindingsCount: 1,
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
		// Account 333: only has an open single-CVE ticket -> must NOT blanket-cover unrelated CRITICAL resource!
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "333333333333", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
			ResourceID: "i-0333333333333333", ScanStatus: "ACTIVE", CriticalCount: 1, TotalFindingsCount: 1,
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
		// Account 111: multi-scope ECR repo "common-img" covered by assigned ticket U-4;
		// scope-0/scope-2 have empty RepositoryName while scope-1 carries "common-img" -> merge must preserve repoName!
		{
			ScopeID: "scope-0", Provider: "aws", SourceService: "inspector2",
			AccountID: "111111111111", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:c1", RepositoryName: "", ScanStatus: "ACTIVE",
			CriticalCount: 1, HighCount: 0, TotalFindingsCount: 1,
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "111111111111", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:c1", RepositoryName: "common-img", ScanStatus: "ACTIVE",
			CriticalCount: 2, HighCount: 1, TotalFindingsCount: 3,
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
		{
			ScopeID: "scope-2", Provider: "aws", SourceService: "inspector2",
			AccountID: "111111111111", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:c1", RepositoryName: "", ScanStatus: "ACTIVE",
			CriticalCount: 1, HighCount: 2, TotalFindingsCount: 3,
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
		// Account 444: multi-scope ECR repo "common-img" unticketed in 444 must merge max(crit)=3, max(high)=4!
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "444444444444", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:c4", RepositoryName: "common-img", ScanStatus: "ACTIVE",
			CriticalCount: 3, HighCount: 1, TotalFindingsCount: 4,
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
		{
			ScopeID: "scope-2", Provider: "aws", SourceService: "inspector2",
			AccountID: "444444444444", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:c4", RepositoryName: "", ScanStatus: "ACTIVE",
			CriticalCount: 1, HighCount: 4, TotalFindingsCount: 5,
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
	}
	// Findings-only resource in account 555 with 2 CRITICAL + 1 HIGH must accumulate ALL findings (not stop at 1)!
	findings := []cloudposture.FindingRow{
		activeFinding("555555555555", "us-east-1", "AWS_EC2_INSTANCE", "i-0555555555555555", "CVE-2026-5001", "a", "fk-1", "CRITICAL", fresh),
		activeFinding("555555555555", "us-east-1", "AWS_EC2_INSTANCE", "i-0555555555555555", "CVE-2026-5002", "b", "fk-2", "CRITICAL", fresh),
		activeFinding("555555555555", "us-east-1", "AWS_EC2_INSTANCE", "i-0555555555555555", "CVE-2026-5003", "c", "fk-3", "HIGH", fresh),
	}
	taChecks := []cloudposture.TrustedAdvisorCheckRow{
		{AccountID: "222222222222", CheckID: "ta-chk-222", Status: "ERROR", LastUpdatedAt: timePtr(fresh)},
	}

	items := []WorkItem{
		{WorkItemKey: "U-1", Title: "Patch 111111111111", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		{WorkItemKey: "U-2", Title: "Fix ta-chk-222 in 222222222222", Status: "In Progress", Assignee: "bob", UpdatedAt: timePtr(fresh)},
		{WorkItemKey: "U-3", Title: "Patch CVE-2026-9999 in 333333333333", Status: "In Progress", Assignee: "carol", UpdatedAt: timePtr(fresh)},
		{WorkItemKey: "U-4", Title: "Patch common-img in 111111111111", Status: "In Progress", Assignee: "dave", UpdatedAt: timePtr(fresh)},
	}

	corr := CorrelateWorkItems(CorrelationInput{
		WorkItems:            items,
		Accounts:             accounts,
		Posture:              posture,
		Findings:             findings,
		TrustedAdvisorChecks: taChecks,
	})
	ver := VerifyTickets(VerificationInput{
		EvaluatedAt:          now,
		BaselineDate:         now.Add(-24 * time.Hour),
		ScanFreshnessWindow:  48 * time.Hour,
		WorkItems:            items,
		Correlations:         corr.Correlations,
		Accounts:             accounts,
		Posture:              posture,
		Findings:             findings,
		TrustedAdvisorChecks: taChecks,
	})

	if len(ver.UnticketedExposures) != 5 {
		t.Fatalf("expected 5 unticketed exposures (111, 222, 333, 444, 555), got %d: %+v", len(ver.UnticketedExposures), ver.UnticketedExposures)
	}
	// First entry must be 444444444444 (merged CriticalCount=3, HighCount=4), second 555555555555 (CriticalCount=2, HighCount=1)!
	if ver.UnticketedExposures[0].AccountID != "444444444444" ||
		ver.UnticketedExposures[0].CriticalCount != 3 ||
		ver.UnticketedExposures[0].HighCount != 4 {
		t.Fatalf("multi-scope posture must merge max(crit)=3 and max(high)=4, got %+v", ver.UnticketedExposures[0])
	}
	if ver.UnticketedExposures[1].AccountID != "555555555555" ||
		ver.UnticketedExposures[1].CriticalCount != 2 ||
		ver.UnticketedExposures[1].HighCount != 1 {
		t.Fatalf("findings-only resource must accumulate all 2 CRITICAL + 1 HIGH findings, got %+v", ver.UnticketedExposures[1])
	}
}

func TestVerifyRegressionTruncationFlagsAndScopeFilterNarrowing(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	posture := []cloudposture.PostureRow{
		activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000001", "ACTIVE", false, fresh),
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "111111111111", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:ecr1", RepositoryName: "orders-api", ScanStatus: "ACTIVE",
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
	}
	taChecks := []cloudposture.TrustedAdvisorCheckRow{
		{AccountID: "111111111111", CheckID: "ta-ok-chk", Status: "OK", LastUpdatedAt: timePtr(fresh)},
	}
	items := []WorkItem{
		{WorkItemKey: "TR-TA", Title: "Fix ta-ok-chk in 111111111111", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		{WorkItemKey: "TR-AMI", Title: "Roll launch template ami-0abc12345678 in 111111111111", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		{WorkItemKey: "TR-ECR", Title: "Patch orders-api in 111111111111", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		{WorkItemKey: "TR-CVE1", Title: "Patch CVE-2026-0001 in 111111111111", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		{WorkItemKey: "TR-CVE2", Title: "Patch CVE-2026-0001 and CVE-2026-0002 in 111111111111", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
	}
	corr := CorrelateWorkItems(CorrelationInput{
		WorkItems:            items,
		Posture:              posture,
		TrustedAdvisorChecks: taChecks,
	})

	// 1. TrustedAdvisorTruncated + RegressionsTruncated block TA and AMI tickets, NOT unrelated ECR ticket.
	verTrunc := VerifyTickets(VerificationInput{
		EvaluatedAt:             now,
		BaselineDate:            now.Add(-24 * time.Hour),
		ScanFreshnessWindow:     48 * time.Hour,
		TrustedAdvisorTruncated: true,
		RegressionsTruncated:    true,
		WorkItems:               items,
		Correlations:            corr.Correlations,
		Posture:                 posture,
		TrustedAdvisorChecks:    taChecks,
	})
	byKey := map[string]TicketVerification{}
	for _, v := range verTrunc.Verdicts {
		byKey[v.WorkItemKey] = v
	}
	if byKey["TR-TA"].Verdict != VerdictScanLapsedUnverified || byKey["TR-TA"].VerdictReason != "current_query_truncated" {
		t.Fatalf("TR-TA must be blocked by TrustedAdvisorTruncated, got %+v", byKey["TR-TA"])
	}
	if byKey["TR-AMI"].Verdict != VerdictScanLapsedUnverified || byKey["TR-AMI"].VerdictReason != "current_query_truncated" {
		t.Fatalf("TR-AMI must be blocked by RegressionsTruncated, got %+v", byKey["TR-AMI"])
	}
	if byKey["TR-ECR"].Verdict != VerdictVerifiedDone {
		t.Fatalf("TR-ECR unrelated to TA/regressions should remain VERIFIED_DONE, got %+v", byKey["TR-ECR"])
	}

	// 2. CVEID filter: single matching CVE ticket can be VERIFIED_DONE, multi-CVE ticket MUST be SCAN_LAPSED_UNVERIFIED.
	verCVE := VerifyTickets(VerificationInput{
		EvaluatedAt:          now,
		BaselineDate:         now.Add(-24 * time.Hour),
		ScanFreshnessWindow:  48 * time.Hour,
		Filter:               ScopeFilter{AccountID: "111111111111", CVEID: "cve-2026-0001"},
		WorkItems:            items,
		Correlations:         corr.Correlations,
		Posture:              posture,
		TrustedAdvisorChecks: taChecks,
	})
	byCVE := map[string]TicketVerification{}
	for _, v := range verCVE.Verdicts {
		byCVE[v.WorkItemKey] = v
	}
	if byCVE["TR-CVE1"].Verdict != VerdictVerifiedDone {
		t.Fatalf("single matching CVE ticket should be VERIFIED_DONE, got %+v", byCVE["TR-CVE1"])
	}
	if byCVE["TR-CVE2"].Verdict != VerdictScanLapsedUnverified || byCVE["TR-CVE2"].VerdictReason != "request_filter_narrowed_ticket_scope" {
		t.Fatalf("multi-CVE ticket under single-CVE filter must be SCAN_LAPSED_UNVERIFIED, got %+v", byCVE["TR-CVE2"])
	}
	if _, hasTA := byCVE["TR-TA"]; hasTA {
		t.Fatalf("TA-only ticket must be excluded under CVEID filter")
	}
}

func TestVerifyRegressionAccountsTruncatedBlocksAliasAndLabelTickets(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	accounts := []cloudposture.AccountMetadataRow{
		{AccountID: "111111111111", Alias: "prod-alpha", Tags: map[string]string{"team": "team-checkout"}},
	}
	posture := []cloudposture.PostureRow{
		activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000001", "ACTIVE", false, fresh),
	}
	taChecks := []cloudposture.TrustedAdvisorCheckRow{
		{AccountID: "111111111111", CheckID: "ta-ok-chk", Status: "OK", LastUpdatedAt: timePtr(fresh)},
	}
	items := []WorkItem{
		{WorkItemKey: "ACC-ALIAS", Title: "Patch prod-alpha", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		{WorkItemKey: "ACC-LABEL", Title: "Patch service", Labels: []string{"team-checkout"}, Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		{WorkItemKey: "ACC-TA-ALIAS", Title: "Fix ta-ok-chk in prod-alpha", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		{WorkItemKey: "ACC-ID", Title: "Patch 111111111111", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
	}
	corr := CorrelateWorkItems(CorrelationInput{
		WorkItems:            items,
		Accounts:             accounts,
		Posture:              posture,
		TrustedAdvisorChecks: taChecks,
	})
	ver := VerifyTickets(VerificationInput{
		EvaluatedAt:          now,
		BaselineDate:         now.Add(-24 * time.Hour),
		ScanFreshnessWindow:  48 * time.Hour,
		AccountsTruncated:    true,
		WorkItems:            items,
		Correlations:         corr.Correlations,
		Accounts:             accounts,
		Posture:              posture,
		TrustedAdvisorChecks: taChecks,
	})
	byKey := map[string]TicketVerification{}
	for _, v := range ver.Verdicts {
		byKey[v.WorkItemKey] = v
	}
	for _, key := range []string{"ACC-ALIAS", "ACC-LABEL", "ACC-TA-ALIAS"} {
		if byKey[key].Verdict != VerdictScanLapsedUnverified || byKey[key].VerdictReason != "current_query_truncated" {
			t.Fatalf("%s under AccountsTruncated=true must be SCAN_LAPSED_UNVERIFIED(current_query_truncated), got %+v", key, byKey[key])
		}
	}
	if byKey["ACC-ID"].Verdict != VerdictVerifiedDone {
		t.Fatalf("ACC-ID with explicit account_id must remain VERIFIED_DONE under AccountsTruncated=true, got %+v", byKey["ACC-ID"])
	}
}
