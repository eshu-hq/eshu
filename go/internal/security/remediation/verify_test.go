// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

func TestVerifyTicketsAllRequiredVerdictsAndScanLapseGuard(t *testing.T) {
	t.Parallel()

	baselineDay := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-2 * time.Hour)
	stalledTime := now.Add(-20 * 24 * time.Hour)
	recentTime := now.Add(-2 * 24 * time.Hour)

	accounts := []cloudposture.AccountMetadataRow{
		{AccountID: "111111111111", Alias: "clean-prod"},
		{AccountID: "222222222222", Alias: "lapsed-prod"},
		{AccountID: "333333333333", Alias: "vuln-prod"},
		{AccountID: "444444444444", Alias: "regressed-prod"},
		{AccountID: "555555555555", Alias: "unticketed-prod"},
		{AccountID: "666666666666", Alias: "dup-prod"},
		{AccountID: "777777777777", Alias: "dup-prod"},
	}

	posture := []cloudposture.PostureRow{
		// Account 111111111111: clean & actively scanned
		activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000001", "ACTIVE", false, fresh),
		// Account 222222222222: scan lapsed (INACTIVE) with 0 findings
		activePosture("222222222222", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000002", "INACTIVE", false, fresh),
		// Account 333333333333: actively scanned with open critical finding
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "333333333333", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
			ResourceID: "i-0a00000000000003", ScanStatus: "ACTIVE", CriticalCount: 1, TotalFindingsCount: 1,
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
		// Account 444444444444: actively scanned but regressed via IaC Launch Template
		activePosture("444444444444", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000004", "ACTIVE", false, fresh),
		// Account 555555555555: open CRITICAL posture with NO Jira ticket at all
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "555555555555", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
			ResourceID: "i-0a00000000000005", ScanStatus: "ACTIVE", CriticalCount: 3, HighCount: 2, TotalFindingsCount: 5,
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
	}

	findings := []cloudposture.FindingRow{
		activeFinding("333333333333", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000003", "CVE-2026-3001", "openssl", "fk-3001", "CRITICAL", fresh),
		activeFinding("444444444444", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000004", "CVE-2026-4001", "glibc", "fk-4001", "CRITICAL", fresh),
		activeFinding("555555555555", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000005", "CVE-2026-5001", "kernel", "fk-5001", "CRITICAL", fresh),
	}

	regressions := []AMIRegressionSignal{
		{
			AccountID:        "444444444444",
			Region:           "us-east-1",
			LaunchTemplateID: "lt-0123456789abcdef0",
			AutoScalingGroup: "payments-web-asg",
			PreviousAMIID:    "ami-0new0000000000001",
			RegressedAMIID:   "ami-0old0000000000001",
			RegressedAt:      timePtr(now.Add(-6 * time.Hour)),
			ReintroducedCVEs: []string{"CVE-2026-4001"},
			Reason:           "terraform reverted launch template AMI",
		},
	}

	items := []WorkItem{
		// 1. VERIFIED_DONE: Done, 0 findings, active fresh scan
		{
			WorkItemKey: "SEC-1", Title: "Patch clean-prod 111111111111",
			Status: "Done", StatusCategory: "Done", Assignee: "alice",
			UpdatedAt: timePtr(recentTime), ResolvedAt: timePtr(recentTime),
		},
		// 2. SCAN_LAPSED_UNVERIFIED: Done, 0 findings, BUT scan is INACTIVE -> MUST NOT be VERIFIED_DONE!
		{
			WorkItemKey: "SEC-2", Title: "Patch lapsed-prod 222222222222",
			Status: "Resolved", StatusCategory: "Done", Assignee: "bob",
			UpdatedAt: timePtr(recentTime), ResolvedAt: timePtr(recentTime),
		},
		// 3. DONE_WITH_REMAINING_CRITICALS: Closed, BUT CRITICAL CVE-2026-3001 still active
		{
			WorkItemKey: "SEC-3", Title: "Patch CVE-2026-3001 in 333333333333",
			Status: "Closed", StatusCategory: "Done", Assignee: "carol",
			UpdatedAt: timePtr(recentTime), ResolvedAt: timePtr(recentTime),
		},
		// 4. REGRESSED_BY_IAC: Done, AND active Launch Template AMI regression reverted fleet
		{
			WorkItemKey: "SEC-4", Title: "Patch payments-web-asg AMI in 444444444444",
			Status: "Done", StatusCategory: "Done", Assignee: "dave",
			UpdatedAt: timePtr(recentTime), ResolvedAt: timePtr(recentTime),
		},
		// 5. STALLED_IN_PROGRESS: Open, assigned, unchanged for 20 days (> 14d), open finding remains
		{
			WorkItemKey: "SEC-5", Title: "Fix CVE-2026-3001 on i-0a00000000000003",
			Status: "In Progress", StatusCategory: "In Progress", Assignee: "erin",
			UpdatedAt: timePtr(stalledTime),
		},
		// 6. UNASSIGNED: Open, no assignee, open finding remains
		{
			WorkItemKey: "SEC-6", Title: "Remediate 333333333333 criticals",
			Status: "To Do", StatusCategory: "To Do", Assignee: "",
			UpdatedAt: timePtr(recentTime),
		},
		// 7. Redacted assigned ticket (Assignee == "" but AssigneePresent == true) -> IN_PROGRESS_ACTIVE, NOT UNASSIGNED!
		{
			WorkItemKey: "SEC-7", Title: "Active work on i-0a00000000000003",
			Status: "In Progress", Assignee: "", AssigneePresent: boolPtr(true),
			UpdatedAt: timePtr(recentTime),
		},
		// 8. AMBIGUOUS_TARGET: dup-prod matches two accounts
		{
			WorkItemKey: "SEC-8", Title: "Patch dup-prod",
			Status: "Done", StatusCategory: "Done", Assignee: "frank",
			UpdatedAt: timePtr(recentTime),
		},
	}

	corr := CorrelateWorkItems(CorrelationInput{
		WorkItems:   items,
		Accounts:    accounts,
		Posture:     posture,
		Findings:    findings,
		Regressions: regressions,
	})

	ver := VerifyTickets(VerificationInput{
		EvaluatedAt:         now,
		BaselineDate:        baselineDay,
		ScanFreshnessWindow: 48 * time.Hour,
		StallThreshold:      14 * 24 * time.Hour,
		WorkItems:           items,
		Correlations:        corr.Correlations,
		Accounts:            accounts,
		Posture:             posture,
		Findings:            findings,
		Regressions:         regressions,
	})

	byKey := map[string]TicketVerification{}
	for _, v := range ver.Verdicts {
		byKey[v.WorkItemKey] = v
	}

	wantVerdicts := map[string]TicketVerdict{
		"SEC-1": VerdictVerifiedDone,
		"SEC-2": VerdictScanLapsedUnverified,
		"SEC-3": VerdictDoneWithRemainingCriticals,
		"SEC-4": VerdictRegressedByIaC,
		"SEC-5": VerdictStalledInProgress,
		"SEC-6": VerdictUnassigned,
		"SEC-7": VerdictInProgressActive,
		"SEC-8": VerdictAmbiguousTarget,
	}

	for key, want := range wantVerdicts {
		got, ok := byKey[key]
		if !ok {
			t.Fatalf("missing verdict for %s", key)
		}
		if got.Verdict != want {
			t.Fatalf("%s verdict = %q (reason=%q), want %q", key, got.Verdict, got.VerdictReason, want)
		}
	}

	if !byKey["SEC-2"].ScanLapsed {
		t.Fatalf("SEC-2 must report ScanLapsed=true")
	}
	if byKey["SEC-3"].OpenCriticalCount != 1 {
		t.Fatalf("SEC-3 OpenCriticalCount = %d, want 1", byKey["SEC-3"].OpenCriticalCount)
	}
	if len(byKey["SEC-4"].MatchedRegressionIDs) == 0 {
		t.Fatalf("SEC-4 must include MatchedRegressionIDs")
	}
	if byKey["SEC-5"].StalledDurationDays != 20 {
		t.Fatalf("SEC-5 StalledDurationDays = %d, want 20", byKey["SEC-5"].StalledDurationDays)
	}
	if !byKey["SEC-7"].Assigned {
		t.Fatalf("SEC-7 with AssigneePresent=true must report Assigned=true")
	}

	// Bidirectional check: account 555555555555 has CRITICAL posture with NO assigned ticket,
	// and account 444444444444 has an active CRITICAL finding whose only ticket (SEC-4) is Done -> both are UnticketedExposures!
	if len(ver.UnticketedExposures) != 2 {
		t.Fatalf("len(UnticketedExposures) = %d, want 2 (got %+v)", len(ver.UnticketedExposures), ver.UnticketedExposures)
	}
	ue := ver.UnticketedExposures[0]
	if ue.AccountID != "555555555555" || ue.ResourceID != "i-0a00000000000005" || ue.Verdict != VerdictUnassigned {
		t.Fatalf("unexpected UnticketedExposure[0]: %+v", ue)
	}
	if ver.UnticketedExposures[1].AccountID != "444444444444" {
		t.Fatalf("unexpected UnticketedExposure[1]: %+v", ver.UnticketedExposures[1])
	}

	// Summary tallies
	if ver.Summary.VerifiedDone != 1 || ver.Summary.ScanLapsedUnverified != 1 ||
		ver.Summary.DoneWithRemainingCriticals != 1 || ver.Summary.RegressedByIaC != 1 ||
		ver.Summary.StalledInProgress != 1 || ver.Summary.UnassignedTickets != 1 ||
		ver.Summary.UnticketedExposures != 2 || ver.Summary.InProgressActive != 1 ||
		ver.Summary.AmbiguousTargets != 1 {
		t.Fatalf("unexpected VerdictSummary: %+v", ver.Summary)
	}
}

func TestVerifyTicketsTrustedAdvisorAndNonCriticalDoneFindings(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	posture := []cloudposture.PostureRow{
		activePosture("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-0b00000000000001", "ACTIVE", false, fresh),
	}
	findings := []cloudposture.FindingRow{
		activeFinding("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-0b00000000000001", "CVE-2026-7001", "libfoo", "fk-7001", "MEDIUM", fresh),
	}
	taChecks := []cloudposture.TrustedAdvisorCheckRow{
		{AccountID: "123456789012", CheckID: "ta-s3-open", Status: "ERROR", ErrorCount: 2, LastUpdatedAt: timePtr(fresh)},
		{AccountID: "123456789012", CheckID: "ta-iam-mfa", Status: "OK", OKCount: 5, LastUpdatedAt: timePtr(fresh)},
	}

	items := []WorkItem{
		// Done ticket for TA check still in ERROR -> DONE_WITH_REMAINING_CRITICALS
		{WorkItemKey: "SEC-20", Title: "Fix ta-s3-open", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		// Done ticket for TA check now OK -> VERIFIED_DONE
		{WorkItemKey: "SEC-21", Title: "Fix ta-iam-mfa", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		// Done ticket targeting specific MEDIUM CVE that is still open -> DONE_WITH_REMAINING_CRITICALS
		{WorkItemKey: "SEC-22", Title: "Patch CVE-2026-7001 on 123456789012", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		// Done ticket on instance with only MEDIUM remaining -> DONE_WITH_REMAINING_FINDINGS (not VERIFIED_DONE)
		{WorkItemKey: "SEC-23", Title: "Close all findings on i-0b00000000000001", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
	}

	corr := CorrelateWorkItems(CorrelationInput{
		WorkItems:            items,
		Posture:              posture,
		Findings:             findings,
		TrustedAdvisorChecks: taChecks,
	})
	ver := VerifyTickets(VerificationInput{
		EvaluatedAt:          now,
		BaselineDate:         now.Add(-24 * time.Hour),
		ScanFreshnessWindow:  48 * time.Hour,
		StallThreshold:       14 * 24 * time.Hour,
		WorkItems:            items,
		Correlations:         corr.Correlations,
		Posture:              posture,
		Findings:             findings,
		TrustedAdvisorChecks: taChecks,
	})

	byKey := map[string]TicketVerification{}
	for _, v := range ver.Verdicts {
		byKey[v.WorkItemKey] = v
	}

	if byKey["SEC-20"].Verdict != VerdictDoneWithRemainingCriticals {
		t.Fatalf("SEC-20 verdict = %q, want DONE_WITH_REMAINING_CRITICALS", byKey["SEC-20"].Verdict)
	}
	if byKey["SEC-21"].Verdict != VerdictVerifiedDone {
		t.Fatalf("SEC-21 verdict = %q, want VERIFIED_DONE", byKey["SEC-21"].Verdict)
	}
	if byKey["SEC-22"].Verdict != VerdictDoneWithRemainingCriticals {
		t.Fatalf("SEC-22 verdict = %q, want DONE_WITH_REMAINING_CRITICALS", byKey["SEC-22"].Verdict)
	}
	if byKey["SEC-23"].Verdict != VerdictDoneWithRemainingFindings {
		t.Fatalf("SEC-23 verdict = %q, want DONE_WITH_REMAINING_FINDINGS", byKey["SEC-23"].Verdict)
	}
}

func TestVerifyTicketsEdgeCasesReopenedZeroPostureAndLinkedRepoRegression(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	posture := []cloudposture.PostureRow{
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
			ResourceID: "sha256:ecr1", RepositoryName: "payments-api", ScanStatus: "ACTIVE",
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
	}
	regressions := []AMIRegressionSignal{
		{
			AccountID:      "888888888888",
			Region:         "us-east-1",
			RepositoryID:   "repo-infra-asg",
			RegressedAMIID: "ami-0old1111222233334",
		},
	}

	items := []WorkItem{
		// Done ticket on account 999999999999 which has ZERO posture rows -> SCAN_LAPSED_UNVERIFIED (never VERIFIED_DONE!)
		{WorkItemKey: "SEC-30", Title: "Patch account 999999999999", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		// Reopened ticket with stale ResolvedAt must NOT be treated as Done!
		{WorkItemKey: "SEC-31", Title: "Patch payments-api", Status: "Reopened", Assignee: "alice", UpdatedAt: timePtr(fresh), ResolvedAt: timePtr(now.Add(-48 * time.Hour))},
		// Open ticket targeting an AMI fleet linked via repo-infra-asg with active regression -> REGRESSED_BY_IAC
		{
			WorkItemKey: "SEC-32", Title: "Upgrade launch template ami-0new1111222233334 in 888888888888",
			Status: "In Progress", Assignee: "bob", LinkedRepositoryIDs: []string{"repo-infra-asg"},
			UpdatedAt: timePtr(fresh),
		},
		// Done ticket on clean actively scanned ECR repository -> VERIFIED_DONE
		{WorkItemKey: "SEC-33", Title: "Patch payments-api image", Status: "Done", Assignee: "carol", UpdatedAt: timePtr(fresh)},
	}

	corr := CorrelateWorkItems(CorrelationInput{
		WorkItems:   items,
		Posture:     posture,
		Regressions: regressions,
	})
	ver := VerifyTickets(VerificationInput{
		EvaluatedAt:         now,
		BaselineDate:        now.Add(-24 * time.Hour),
		ScanFreshnessWindow: 48 * time.Hour,
		StallThreshold:      14 * 24 * time.Hour,
		WorkItems:           items,
		Correlations:        corr.Correlations,
		Posture:             posture,
		Regressions:         regressions,
	})

	byKey := map[string]TicketVerification{}
	for _, v := range ver.Verdicts {
		byKey[v.WorkItemKey] = v
	}

	if byKey["SEC-30"].Verdict != VerdictScanLapsedUnverified || !byKey["SEC-30"].ScanLapsed {
		t.Fatalf("SEC-30 with zero posture must be SCAN_LAPSED_UNVERIFIED, got %+v", byKey["SEC-30"])
	}
	if byKey["SEC-31"].Verdict != VerdictInProgressActive {
		t.Fatalf("SEC-31 reopened ticket must not be Done, got %+v", byKey["SEC-31"])
	}
	if byKey["SEC-32"].Verdict != VerdictRegressedByIaC {
		t.Fatalf("SEC-32 open AMI ticket with active regression must be REGRESSED_BY_IAC, got %+v", byKey["SEC-32"])
	}
	if byKey["SEC-33"].Verdict != VerdictVerifiedDone {
		t.Fatalf("SEC-33 clean ECR repo must be VERIFIED_DONE, got %+v", byKey["SEC-33"])
	}
}
