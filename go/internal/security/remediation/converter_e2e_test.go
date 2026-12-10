// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"slices"
	"testing"
	"time"

	workitemv1 "github.com/eshu-hq/eshu-sdk/factschema/workitem/v1"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

func TestWorkItemFromFactEvidenceEndToEndCorrelationAndVerification(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)
	staleResolved := now.Add(-10 * 24 * time.Hour)

	posture := []cloudposture.PostureRow{
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "444444444444", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
			ResourceID: "i-0a00000000000044", ScanStatus: "ACTIVE",
			CriticalCount: 1, TotalFindingsCount: 1,
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
		{
			ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
			AccountID: "555555555555", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
			ResourceID: "i-0a00000000000055", ScanStatus: "ACTIVE",
			CriticalCount: 1, TotalFindingsCount: 1,
			LastScannedAt: timePtr(fresh), ObservedAt: fresh,
		},
	}
	findings := []cloudposture.FindingRow{
		activeFinding("444444444444", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000044", "CVE-2026-4401", "openssl", "fk-4401", "CRITICAL", fresh),
		activeFinding("555555555555", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000055", "CVE-2026-5501", "glibc", "fk-5501", "CRITICAL", fresh),
	}
	regressions := []AMIRegressionSignal{
		{
			AccountID:        "444444444444",
			Region:           "us-east-1",
			LaunchTemplateID: "lt-0regressed9999999",
			AutoScalingGroup: "eks-workers-asg",
			RepositoryID:     "org/infra-eks",
			PreviousAMIID:    "ami-0new9999999999999",
			RegressedAMIID:   "ami-0old9999999999999",
			RegressedAt:      timePtr(fresh),
			ReintroducedCVEs: []string{"CVE-2026-4401"},
			Reason:           "terraform reverted eks launch template AMI",
		},
	}

	// 1. Standalone collector-redacted WorkItemRecord -> correlates MatchUnlinked (never fabricated).
	standaloneRec := workitemv1.WorkItemRecord{
		Provider:            "jira_cloud",
		ProviderWorkItemID:  "10001",
		WorkItemKey:         "SEC-901",
		ProjectKey:          strPtr("SEC"),
		IssueTypeName:       strPtr("Bug"),
		StatusID:            strPtr("10"),
		StatusName:          strPtr("In Progress"),
		Summary:             strPtr(""),
		SummaryPresent:      boolPtr(true),
		AssigneeAccountID:   strPtr(""),
		AssigneeDisplayName: strPtr(""),
		AssigneePresent:     boolPtr(true),
		SelfURL:             strPtr(""),
		SourceURL:           strPtr(""),
		UpdatedAt:           strPtr(fresh.Format(time.RFC3339)),
	}
	standaloneItem := WorkItemFromFactRecord(standaloneRec)

	// 2. Redacted WorkItemRecord with unknown custom status "Awaiting CAB" + stale ResolvedAt + nil statusMeta -> NOT Done!
	awaitingCABRec := workitemv1.WorkItemRecord{
		Provider:           "jira_cloud",
		ProviderWorkItemID: "10002",
		WorkItemKey:        "SEC-902",
		ProjectKey:         strPtr("SEC"),
		StatusID:           strPtr("20"),
		StatusName:         strPtr("Awaiting CAB"),
		Summary:            strPtr(""),
		AssigneePresent:    boolPtr(true),
		UpdatedAt:          strPtr(fresh.Format(time.RFC3339)),
		ResolvedAt:         strPtr(staleResolved.Format(time.RFC3339)),
	}
	awaitingCABItem := WorkItemFromFactEvidence(awaitingCABRec, nil, nil)
	if isWorkItemDone(awaitingCABItem) {
		t.Fatalf("SEC-902 custom status 'Awaiting CAB' with nil statusMeta and stale ResolvedAt must NOT be Done")
	}
	// Also test through VerifyTickets using a populated target anchor to prove verdict is IN_PROGRESS_ACTIVE, never Done.
	awaitingCABWithTarget := awaitingCABItem
	awaitingCABWithTarget.WorkItemKey = "SEC-902T"
	awaitingCABWithTarget.Labels = []string{"555555555555"}

	// 3. Redacted WorkItemRecord joined with WorkItemStatusMetadata{StatusID: "42", StatusCategory: "In Progress"} + stale ResolvedAt -> NOT Done.
	inProgressRec := workitemv1.WorkItemRecord{
		Provider:           "jira_cloud",
		ProviderWorkItemID: "10003",
		WorkItemKey:        "SEC-903",
		ProjectKey:         strPtr("SEC"),
		StatusID:           strPtr("42"),
		StatusName:         strPtr("QA Hold"),
		Summary:            strPtr(""),
		AssigneePresent:    boolPtr(true),
		UpdatedAt:          strPtr(fresh.Format(time.RFC3339)),
		ResolvedAt:         strPtr(staleResolved.Format(time.RFC3339)),
	}
	inProgressMeta := &workitemv1.WorkItemStatusMetadata{
		Provider:          "jira_cloud",
		StatusID:          "42",
		StatusCategory:    strPtr("In Progress"),
		StatusCategoryKey: strPtr("indeterminate"),
	}
	inProgressItem := WorkItemFromFactEvidence(inProgressRec, inProgressMeta, nil)
	if inProgressItem.StatusCategory != "In Progress" {
		t.Fatalf("SEC-903 StatusCategory = %q, want %q", inProgressItem.StatusCategory, "In Progress")
	}
	if isWorkItemDone(inProgressItem) {
		t.Fatalf("SEC-903 with StatusCategory='In Progress' and stale ResolvedAt must NOT be Done")
	}
	inProgressWithTarget := inProgressItem
	inProgressWithTarget.WorkItemKey = "SEC-903T"
	inProgressWithTarget.Labels = []string{"555555555555"}

	// 4. Redacted WorkItemRecord joined with Done WorkItemStatusMetadata + WorkItemExternalLink{LinkedRepositoryID: "org/infra-eks"}
	//    -> correlates deterministically and produces REGRESSED_BY_IAC!
	regressedRec := workitemv1.WorkItemRecord{
		Provider:            "jira_cloud",
		ProviderWorkItemID:  "10004",
		WorkItemKey:         "SEC-904",
		ProjectKey:          strPtr("SEC"),
		StatusID:            strPtr("99"),
		StatusName:          strPtr("Shipped"),
		Summary:             strPtr(""),
		SummaryPresent:      boolPtr(true),
		AssigneeAccountID:   strPtr(""),
		AssigneeDisplayName: strPtr(""),
		AssigneePresent:     boolPtr(true),
		UpdatedAt:           strPtr(fresh.Format(time.RFC3339)),
		ResolvedAt:          strPtr(fresh.Format(time.RFC3339)),
	}
	doneMeta := &workitemv1.WorkItemStatusMetadata{
		Provider:          "jira_cloud",
		StatusID:          "99",
		StatusCategory:    strPtr("Done"),
		StatusCategoryKey: strPtr("done"),
	}
	extLinks := []workitemv1.WorkItemExternalLink{
		{
			Provider:           "jira_cloud",
			ProviderWorkItemID: strPtr("10004"),
			WorkItemKey:        strPtr("SEC-904"),
			URL:                strPtr(""),
			URLPresent:         boolPtr(true),
			LinkedRepositoryID: strPtr("org/infra-eks"),
		},
	}
	regressedItem := WorkItemFromFactEvidence(regressedRec, doneMeta, extLinks)
	if regressedItem.StatusCategory != "Done" {
		t.Fatalf("SEC-904 StatusCategory = %q, want %q", regressedItem.StatusCategory, "Done")
	}
	if !slices.Equal(regressedItem.LinkedRepositoryIDs, []string{"org/infra-eks"}) {
		t.Fatalf("SEC-904 LinkedRepositoryIDs = %v, want [org/infra-eks]", regressedItem.LinkedRepositoryIDs)
	}
	if !isWorkItemDone(regressedItem) {
		t.Fatalf("SEC-904 with joined StatusCategory='Done' must be Done")
	}

	items := []WorkItem{standaloneItem, awaitingCABItem, awaitingCABWithTarget, inProgressItem, inProgressWithTarget, regressedItem}
	corrRes := CorrelateWorkItems(CorrelationInput{
		WorkItems:   items,
		Posture:     posture,
		Findings:    findings,
		Regressions: regressions,
	})
	corrByKey := make(map[string]TicketCorrelation, len(corrRes.Correlations))
	for _, c := range corrRes.Correlations {
		corrByKey[c.WorkItemKey] = c
	}

	if c := corrByKey["SEC-901"]; c.MatchStatus != MatchUnlinked || len(c.AccountIDs) != 0 || len(c.LaunchTemplateIDs) != 0 {
		t.Fatalf("SEC-901 standalone redacted record must be MatchUnlinked, got %+v", c)
	}
	if c := corrByKey["SEC-902"]; c.MatchStatus != MatchUnlinked {
		t.Fatalf("SEC-902 redacted record without links must be MatchUnlinked, got %+v", c)
	}
	if c := corrByKey["SEC-903"]; c.MatchStatus != MatchUnlinked {
		t.Fatalf("SEC-903 redacted record without links must be MatchUnlinked, got %+v", c)
	}
	if c := corrByKey["SEC-904"]; c.MatchStatus != MatchMatched ||
		!slices.Equal(c.MatchReasons, []string{"linked_repository_id"}) ||
		!slices.Equal(c.AccountIDs, []string{"444444444444"}) ||
		!slices.Equal(c.LaunchTemplateIDs, []string{"lt-0regressed9999999"}) {
		t.Fatalf("SEC-904 must correlate deterministically via linked_repository_id, got %+v", c)
	}

	verRes := VerifyTickets(VerificationInput{
		EvaluatedAt:         now,
		BaselineDate:        now.Add(-24 * time.Hour),
		ScanFreshnessWindow: 48 * time.Hour,
		StallThreshold:      14 * 24 * time.Hour,
		WorkItems:           items,
		Correlations:        corrRes.Correlations,
		Posture:             posture,
		Findings:            findings,
		Regressions:         regressions,
	})
	verByKey := make(map[string]TicketVerification, len(verRes.Verdicts))
	for _, v := range verRes.Verdicts {
		verByKey[v.WorkItemKey] = v
	}

	if _, exists := verByKey["SEC-901"]; exists {
		t.Fatalf("SEC-901 unlinked ticket must not receive a verification verdict")
	}
	if v := verByKey["SEC-902T"]; v.Verdict != VerdictInProgressActive || !v.Assigned {
		t.Fatalf("SEC-902T custom status 'Awaiting CAB' + stale ResolvedAt must stay IN_PROGRESS_ACTIVE, got %+v", v)
	}
	if v := verByKey["SEC-903T"]; v.Verdict != VerdictInProgressActive || !v.Assigned {
		t.Fatalf("SEC-903T StatusCategory='In Progress' + stale ResolvedAt must stay IN_PROGRESS_ACTIVE, got %+v", v)
	}
	if v := verByKey["SEC-904"]; v.Verdict != VerdictRegressedByIaC ||
		!slices.Equal(v.MatchedRegressionIDs, []string{"lt-0regressed9999999"}) ||
		!v.Assigned {
		t.Fatalf("SEC-904 must produce REGRESSED_BY_IAC with matched regression ID, got %+v", v)
	}
}

func TestWorkItemFromFactEvidenceMetadataAndDoneGuardEdgeCases(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)

	// 1. StatusCategoryKey fallback when StatusCategory is blank; blank rec.StatusID accepts statusMeta.
	recFallback := workitemv1.WorkItemRecord{
		Provider:           "jira_cloud",
		ProviderWorkItemID: "20001",
		WorkItemKey:        "SEC-910",
		StatusName:         strPtr("Released"),
	}
	metaKeyOnly := &workitemv1.WorkItemStatusMetadata{
		Provider:          "jira_cloud",
		StatusID:          "88",
		StatusCategory:    strPtr(" "),
		StatusCategoryKey: strPtr("done"),
	}
	linksMixed := []workitemv1.WorkItemExternalLink{
		{Provider: "jira_cloud", LinkedRepositoryID: strPtr(" org/repo-b ")},
		{Provider: "jira_cloud", LinkedRepositoryID: strPtr("org/repo-a")},
		{Provider: "jira_cloud", LinkedRepositoryID: strPtr("org/repo-a")},
		{Provider: "jira_cloud", LinkedRepositoryID: strPtr("   ")},
		{Provider: "jira_cloud", ProviderWorkItemID: strPtr("99999"), LinkedRepositoryID: strPtr("org/other-id")},
		{Provider: "jira_cloud", WorkItemKey: strPtr("SEC-999"), LinkedRepositoryID: strPtr("org/other-key")},
	}
	itemFallback := WorkItemFromFactEvidence(recFallback, metaKeyOnly, linksMixed)
	if itemFallback.StatusCategory != "done" || !isWorkItemDone(itemFallback) {
		t.Fatalf("expected StatusCategoryKey fallback 'done' and isWorkItemDone=true, got %+v", itemFallback)
	}
	if !slices.Equal(itemFallback.LinkedRepositoryIDs, []string{"org/repo-a", "org/repo-b"}) {
		t.Fatalf("LinkedRepositoryIDs = %v, want [org/repo-a org/repo-b]", itemFallback.LinkedRepositoryIDs)
	}

	// 2. Mismatched StatusID must NOT attach StatusCategory.
	recMismatch := workitemv1.WorkItemRecord{
		Provider:           "jira_cloud",
		ProviderWorkItemID: "20002",
		WorkItemKey:        "SEC-911",
		StatusID:           strPtr("42"),
		StatusName:         strPtr("Awaiting CAB"),
		ResolvedAt:         strPtr(now.Add(-24 * time.Hour).Format(time.RFC3339)),
	}
	metaMismatch := &workitemv1.WorkItemStatusMetadata{
		Provider:       "jira_cloud",
		StatusID:       "99",
		StatusCategory: strPtr("Done"),
	}
	itemMismatch := WorkItemFromFactEvidence(recMismatch, metaMismatch, nil)
	if itemMismatch.StatusCategory != "" || isWorkItemDone(itemMismatch) {
		t.Fatalf("mismatched StatusID must not populate StatusCategory or mark Done, got %+v", itemMismatch)
	}

	// 3. No status observed at all (Status == "" && StatusCategory == "") falls back to ResolvedAt.
	if !isWorkItemDone(WorkItem{WorkItemKey: "SEC-912", ResolvedAt: timePtr(now)}) {
		t.Fatalf("empty status/category with non-zero ResolvedAt should be Done")
	}
	if isWorkItemDone(WorkItem{WorkItemKey: "SEC-913"}) {
		t.Fatalf("empty status/category with nil ResolvedAt must not be Done")
	}
	// 4. Known done status "complete" is Done; unknown custom status "QA Hold" with stale ResolvedAt is NOT Done.
	if !isWorkItemDone(WorkItem{WorkItemKey: "SEC-914", Status: "Complete"}) {
		t.Fatalf("status 'Complete' must be Done")
	}
	if isWorkItemDone(WorkItem{WorkItemKey: "SEC-915", Status: "QA Hold", ResolvedAt: timePtr(now)}) {
		t.Fatalf("unknown custom status 'QA Hold' with stale ResolvedAt must not be Done")
	}
	if isWorkItemDone(WorkItem{WorkItemKey: "SEC-916", StatusCategory: "custom_unknown", ResolvedAt: timePtr(now)}) {
		t.Fatalf("unknown custom StatusCategory with stale ResolvedAt must not be Done")
	}
}

func TestCorrelateLinkedRepositoryIDAmbiguousDisambiguatedAndScopeGuards(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	posture := []cloudposture.PostureRow{
		activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-0111111111111111", "ACTIVE", false, fresh),
		activePosture("222222222222", "us-east-1", "AWS_EC2_INSTANCE", "i-0222222222222222", "ACTIVE", false, fresh),
		activePosture("333333333333", "us-east-1", "AWS_EC2_INSTANCE", "i-0333333333333333", "ACTIVE", false, fresh),
	}
	regressions := []AMIRegressionSignal{
		{
			AccountID:        "111111111111",
			Region:           "us-east-1",
			LaunchTemplateID: "lt-1111111111111111",
			RepositoryID:     "org/shared-terraform",
			RegressedAMIID:   "ami-0old1111111111111",
		},
		{
			AccountID:        "222222222222",
			Region:           "us-east-1",
			LaunchTemplateID: "lt-2222222222222222",
			RepositoryID:     "org/shared-terraform",
			RegressedAMIID:   "ami-0old2222222222222",
		},
		{
			AccountID:        "111111111111",
			Region:           "us-east-1",
			LaunchTemplateID: "lt-0unique111111111",
			RepositoryID:     "org/single-eks",
			RegressedAMIID:   "ami-0old3333333333333",
		},
	}

	items := []WorkItem{
		// Ambiguous: repo maps to two accounts without disambiguating account ID.
		{
			WorkItemKey: "REPO-1", Status: "Done", AssigneePresent: boolPtr(true),
			LinkedRepositoryIDs: []string{"org/shared-terraform"}, UpdatedAt: timePtr(fresh),
		},
		// Disambiguated: explicit account 111111111111 narrows shared repo to 111111111111 and ONLY lt-1111111111111111.
		{
			WorkItemKey: "REPO-2", Title: "Account 111111111111", Status: "Done", Assignee: "alice",
			LinkedRepositoryIDs: []string{"Org/Shared-Terraform"}, UpdatedAt: timePtr(fresh),
		},
		// Disjoint explicit account 333333333333 must NOT fabricate a link to shared-terraform's LTs or match its regressions.
		{
			WorkItemKey: "REPO-3", Title: "Account 333333333333", Status: "Done", Assignee: "bob",
			LinkedRepositoryIDs: []string{"org/shared-terraform"}, UpdatedAt: timePtr(fresh),
		},
		// Unique repo with different casing -> matches deterministically.
		{
			WorkItemKey: "REPO-4", Status: "Done", AssigneePresent: boolPtr(true),
			LinkedRepositoryIDs: []string{"Org/Single-EKS"}, UpdatedAt: timePtr(fresh),
		},
	}

	corrRes := CorrelateWorkItems(CorrelationInput{
		WorkItems:   items,
		Posture:     posture,
		Regressions: regressions,
	})
	byKey := make(map[string]TicketCorrelation, len(corrRes.Correlations))
	for _, c := range corrRes.Correlations {
		byKey[c.WorkItemKey] = c
	}

	if c := byKey["REPO-1"]; c.MatchStatus != MatchAmbiguous ||
		!slices.Equal(c.CandidateAccountIDs, []string{"111111111111", "222222222222"}) ||
		!slices.Equal(c.AmbiguityReasons, []string{"linked_repository_ambiguous:org/shared-terraform"}) ||
		len(c.AccountIDs) != 0 || len(c.LaunchTemplateIDs) != 0 {
		t.Fatalf("REPO-1 shared repo must be MatchAmbiguous, got %+v", c)
	}
	if c := byKey["REPO-2"]; c.MatchStatus != MatchMatched ||
		!slices.Equal(c.AccountIDs, []string{"111111111111"}) ||
		!slices.Equal(c.LaunchTemplateIDs, []string{"lt-1111111111111111"}) ||
		!slices.Contains(c.MatchReasons, "linked_repository_id") {
		t.Fatalf("REPO-2 must disambiguate to 111111111111 and lt-1111111111111111 only, got %+v", c)
	}
	if c := byKey["REPO-3"]; c.MatchStatus != MatchMatched ||
		!slices.Equal(c.AccountIDs, []string{"333333333333"}) ||
		len(c.LaunchTemplateIDs) != 0 ||
		slices.Contains(c.MatchReasons, "linked_repository_id") {
		t.Fatalf("REPO-3 disjoint account must not fabricate linked_repository_id or LTs, got %+v", c)
	}
	if c := byKey["REPO-4"]; c.MatchStatus != MatchMatched ||
		!slices.Equal(c.AccountIDs, []string{"111111111111"}) ||
		!slices.Equal(c.LaunchTemplateIDs, []string{"lt-0unique111111111"}) ||
		!slices.Equal(c.MatchReasons, []string{"linked_repository_id"}) {
		t.Fatalf("REPO-4 case-insensitive unique repo must match 111111111111 and lt-0unique111111111, got %+v", c)
	}

	verRes := VerifyTickets(VerificationInput{
		EvaluatedAt:         now,
		BaselineDate:        now.Add(-24 * time.Hour),
		ScanFreshnessWindow: 48 * time.Hour,
		WorkItems:           items,
		Correlations:        corrRes.Correlations,
		Posture:             posture,
		Regressions:         regressions,
	})
	verByKey := make(map[string]TicketVerification, len(verRes.Verdicts))
	for _, v := range verRes.Verdicts {
		verByKey[v.WorkItemKey] = v
	}

	if verByKey["REPO-1"].Verdict != VerdictAmbiguousTarget {
		t.Fatalf("REPO-1 verdict = %q, want AMBIGUOUS_TARGET", verByKey["REPO-1"].Verdict)
	}
	if v := verByKey["REPO-2"]; v.Verdict != VerdictRegressedByIaC || !slices.Equal(v.MatchedRegressionIDs, []string{"lt-1111111111111111"}) {
		t.Fatalf("REPO-2 must match only lt-1111111111111111, got %+v", v)
	}
	if v := verByKey["REPO-3"]; v.Verdict != VerdictVerifiedDone || len(v.MatchedRegressionIDs) != 0 {
		t.Fatalf("REPO-3 disjoint account must not inherit shared-terraform regressions, got %+v", v)
	}
	if v := verByKey["REPO-4"]; v.Verdict != VerdictRegressedByIaC || !slices.Equal(v.MatchedRegressionIDs, []string{"lt-0unique111111111"}) {
		t.Fatalf("REPO-4 must be REGRESSED_BY_IAC, got %+v", v)
	}

	// ScopeFilter & RegressionsTruncated guard for linked_repository_id without active regressions in scope.
	repoOnlyCorr := []TicketCorrelation{
		{
			WorkItemKey:  "REPO-4",
			MatchStatus:  MatchMatched,
			MatchReasons: []string{"linked_repository_id"},
			AccountIDs:   []string{"111111111111"},
		},
	}
	verFiltered := VerifyTickets(VerificationInput{
		EvaluatedAt:         now,
		BaselineDate:        now.Add(-24 * time.Hour),
		ScanFreshnessWindow: 48 * time.Hour,
		Filter:              ScopeFilter{AccountID: "111111111111"},
		WorkItems:           []WorkItem{items[3]},
		Correlations:        repoOnlyCorr,
		Posture:             posture,
	})
	if len(verFiltered.Verdicts) != 1 ||
		verFiltered.Verdicts[0].Verdict != VerdictScanLapsedUnverified ||
		verFiltered.Verdicts[0].VerdictReason != "request_filter_narrowed_ticket_scope" {
		t.Fatalf("linked_repository_id under AccountID filter must block VERIFIED_DONE, got %+v", verFiltered.Verdicts)
	}

	verTrunc := VerifyTickets(VerificationInput{
		EvaluatedAt:          now,
		BaselineDate:         now.Add(-24 * time.Hour),
		ScanFreshnessWindow:  48 * time.Hour,
		RegressionsTruncated: true,
		WorkItems:            []WorkItem{items[3]},
		Correlations:         repoOnlyCorr,
		Posture:              posture,
	})
	if len(verTrunc.Verdicts) != 1 ||
		verTrunc.Verdicts[0].Verdict != VerdictScanLapsedUnverified ||
		verTrunc.Verdicts[0].VerdictReason != "current_query_truncated" {
		t.Fatalf("linked_repository_id under RegressionsTruncated must block VERIFIED_DONE, got %+v", verTrunc.Verdicts)
	}
}
