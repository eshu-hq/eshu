// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

type filteringSnapshotReader struct {
	dates          []time.Time
	byDate         map[string][]cloudposture.SnapshotRow
	lastDateLimit  int
	lastSnapFilter []cloudposture.SnapshotFilter
}

func (s *filteringSnapshotReader) ListByDate(_ context.Context, filter cloudposture.SnapshotFilter) ([]cloudposture.SnapshotRow, error) {
	s.lastSnapFilter = append(s.lastSnapFilter, filter)
	all := s.byDate[filter.SnapshotDate.UTC().Format("2006-01-02")]
	var matched []cloudposture.SnapshotRow
	for _, r := range all {
		if filter.AccountID != "" && r.AccountID != filter.AccountID {
			continue
		}
		if filter.Region != "" && r.Region != filter.Region {
			continue
		}
		if filter.ResourceType != "" && r.ResourceType != filter.ResourceType {
			continue
		}
		if filter.CVEID != "" && r.CVEID != filter.CVEID {
			continue
		}
		matched = append(matched, r)
	}
	if filter.Offset >= len(matched) {
		return nil, nil
	}
	end := len(matched)
	if filter.Limit > 0 && filter.Offset+filter.Limit < end {
		end = filter.Offset + filter.Limit
	}
	return matched[filter.Offset:end], nil
}

func (s *filteringSnapshotReader) ListDates(_ context.Context, _ []string, _ string, limit int) ([]time.Time, error) {
	s.lastDateLimit = limit
	if limit > 0 && len(s.dates) > limit {
		return s.dates[:limit], nil
	}
	return s.dates, nil
}

func TestServiceRegressionSnapshotModeVerifiesTicketsAndUnfilteredCoverage(t *testing.T) {
	t.Parallel()

	day1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	snaps := &filteringSnapshotReader{
		byDate: map[string][]cloudposture.SnapshotRow{
			"2026-06-01": {
				baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000001", "CVE-2026-0001", "openssl", "fk-1", "CRITICAL", day1),
				baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000002", "CVE-2026-0002", "curl", "fk-2", "HIGH", day1),
			},
			"2026-06-08": {
				// CVE-2026-0001 is STILL OPEN on day2!
				baseSnap("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000001", "CVE-2026-0001", "openssl", "fk-1", "CRITICAL", day2),
				// CVE-2026-0002 was patched on i-2; only a coverage-only row remains for i-2.
				{
					ScopeID: "scope-1", SnapshotDate: day2, Provider: "aws", SourceService: "inspector2",
					AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE", ResourceID: "i-0a00000000000002",
					ScanStatus: "ACTIVE", ResourceActive: true, LastScannedAt: timePtr(day2.Add(4 * time.Hour)),
				},
			},
		},
	}

	svc, err := NewProgressService(Config{
		Snapshots: snaps,
		// Live posture/findings are intentionally empty/clean to prove snapshot mode uses CurrentDate snapshots!
		Posture: &stubPostureReader{
			rows: []cloudposture.PostureRow{
				activePosture("123456789012", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000001", "ACTIVE", false, now.Add(-1*time.Hour)),
			},
		},
		Findings: &stubFindingReader{},
		WorkItems: &stubWorkItemReader{
			items: []WorkItem{
				// Done ticket for CVE-2026-0001 which is STILL OPEN in day2 snapshot -> MUST be DONE_WITH_REMAINING_CRITICALS!
				{WorkItemKey: "SEC-SNAP1", Title: "Patch CVE-2026-0001 in 123456789012", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(day2)},
			},
		},
		Clock: clock.NewSimulated(now),
	})
	if err != nil {
		t.Fatalf("NewProgressService() error = %v", err)
	}

	// 1. Snapshot mode with WorkItems: Done ticket with open CVE-2026-0001 in CurrentDate snapshot MUST NOT be VERIFIED_DONE!
	rep, err := svc.Evaluate(context.Background(), ProgressRequest{
		BaselineDate: day1,
		CurrentDate:  day2,
	})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	if len(rep.TicketVerdicts) != 1 || rep.TicketVerdicts[0].Verdict != VerdictDoneWithRemainingCriticals {
		t.Fatalf("snapshot mode must verify tickets against CurrentDate snapshots, got %+v", rep.TicketVerdicts)
	}

	// 2. Snapshot mode with CVEID filter (lowercase to also test case normalization):
	// CVE-2026-0002 disappeared on day2; coverage-only row (cve_id=="") must NOT be dropped by CVE filter!
	cveRep, err := svc.Evaluate(context.Background(), ProgressRequest{
		BaselineDate: day1,
		CurrentDate:  day2,
		CVEID:        "cve-2026-0002",
	})
	if err != nil {
		t.Fatalf("Evaluate(CVEID snapshot mode) error = %v", err)
	}
	if cveRep.Totals.PatchedOnActiveCount != 1 || cveRep.Totals.NewlyIntroducedCount != 0 {
		t.Fatalf("snapshot mode + CVEID filter must preserve coverage-only rows and not leak other CVEs, got totals=%+v", cveRep.Totals)
	}
}

func TestServiceRegressionFilteredRequestPreventsFalseVerifiedDoneAndOutOfScopePollution(t *testing.T) {
	t.Parallel()

	day1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	svc, err := NewProgressService(Config{
		Snapshots: &stubSnapshotReader{},
		Posture: &stubPostureReader{
			rows: []cloudposture.PostureRow{
				activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000001", "ACTIVE", false, fresh),
			},
		},
		Findings: &stubFindingReader{},
		Accounts: &stubAccountReader{
			rows: []cloudposture.AccountMetadataRow{
				{AccountID: "111111111111", Alias: "acct-one"},
				{AccountID: "222222222222", Alias: "acct-two"},
			},
		},
		WorkItems: &stubWorkItemReader{
			items: []WorkItem{
				// Account-wide Done ticket on 111111111111 (broader than Region=us-east-1 filter)
				{WorkItemKey: "SEC-F1", Title: "Patch account 111111111111", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
				// Out-of-filter Done ticket on 222222222222
				{WorkItemKey: "SEC-F2", Title: "Patch account 222222222222", Status: "Done", Assignee: "bob", UpdatedAt: timePtr(fresh)},
			},
		},
		Clock: clock.NewSimulated(now),
	})
	if err != nil {
		t.Fatalf("NewProgressService() error = %v", err)
	}

	// Request filtered to AccountID=111111111111 and Region=US-EAST-1 (mixed case).
	rep, err := svc.Evaluate(context.Background(), ProgressRequest{
		BaselineDate: day1,
		AccountID:    "111111111111",
		Region:       "US-EAST-1",
	})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	// Out-of-filter SEC-F2 must NOT appear in TicketVerdicts!
	if len(rep.TicketVerdicts) != 1 || rep.TicketVerdicts[0].WorkItemKey != "SEC-F1" {
		t.Fatalf("out-of-filter account ticket SEC-F2 must not pollute TicketVerdicts, got %+v", rep.TicketVerdicts)
	}
	// Account-wide SEC-F1 narrowed by Region=us-east-1 MUST NOT get VERIFIED_DONE!
	if rep.TicketVerdicts[0].Verdict != VerdictScanLapsedUnverified ||
		!slices.Contains(rep.TicketVerdicts[0].ScanLapseReasons, "request_filter_narrowed_ticket_scope") {
		t.Fatalf("narrowed Done ticket must be SCAN_LAPSED_UNVERIFIED with request_filter_narrowed_ticket_scope, got %+v", rep.TicketVerdicts[0])
	}
	// Explicit BaselineDate with 0 snapshot rows must report BaselineAvailable=false!
	if rep.Truth.BaselineAvailable {
		t.Fatalf("explicit BaselineDate with 0 rows must set Truth.BaselineAvailable=false")
	}

	// Account-only filter (no Region/ResourceType/CVEID) on clean account 111111111111 must NOT flip ScanLapseDetected because of out-of-filter 222222222222!
	repAcct, err := svc.Evaluate(context.Background(), ProgressRequest{
		AccountID: "111111111111",
	})
	if err != nil {
		t.Fatalf("Evaluate(account only) error = %v", err)
	}
	if len(repAcct.TicketVerdicts) != 1 || repAcct.TicketVerdicts[0].Verdict != VerdictVerifiedDone || repAcct.Truth.ScanLapseDetected {
		t.Fatalf("account-filtered clean request must yield VERIFIED_DONE and ScanLapseDetected=false, got verdicts=%+v truth=%+v", repAcct.TicketVerdicts, repAcct.Truth)
	}
}

func TestServiceRegressionTruncationPropagationAndBaselineDateResolution(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	// Build a full page (MaxQueryLimit) of findings so MaxFetchPages=1 triggers FindingsTruncated=true.
	manyFindings := make([]cloudposture.FindingRow, cloudposture.MaxQueryLimit)
	for i := range manyFindings {
		manyFindings[i] = activeFinding("999999999999", "us-west-2", "AWS_EC2_INSTANCE", "i-other", "CVE-2026-9999", "pkg", "fk-"+string(rune('a'+i%26)), "LOW", fresh)
	}
	manyRegr := make([]AMIRegressionSignal, MaxResultLimit)
	for i := range manyRegr {
		manyRegr[i] = AMIRegressionSignal{AccountID: "999999999999", LaunchTemplateID: "lt-other"}
	}

	dates := []time.Time{
		time.Date(2026, 6, 18, 0, 0, 0, 0, time.UTC), // After CurrentDate (June 10) -> must be skipped!
		time.Date(2026, 6, 5, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
	}
	snaps := &filteringSnapshotReader{dates: dates}

	svc, err := NewProgressService(Config{
		Snapshots: snaps,
		Posture: &stubPostureReader{
			rows: []cloudposture.PostureRow{
				activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000001", "ACTIVE", false, fresh),
			},
		},
		Findings:    &stubFindingReader{rows: manyFindings},
		Regressions: &stubRegressionReader{signals: manyRegr},
		WorkItems: &stubWorkItemReader{
			items: []WorkItem{
				{WorkItemKey: "SEC-T1", Title: "Patch account 111111111111", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
			},
		},
		Clock:         clock.NewSimulated(now),
		MaxFetchPages: 1,
	})
	if err != nil {
		t.Fatalf("NewProgressService() error = %v", err)
	}

	// 1. Truncated findings query must prevent VERIFIED_DONE and emit regressions_truncated in TruthMetadata.
	rep, err := svc.Evaluate(context.Background(), ProgressRequest{
		BaselineWindowDays: 90,
	})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	if len(rep.TicketVerdicts) != 1 || rep.TicketVerdicts[0].Verdict != VerdictScanLapsedUnverified ||
		!slices.Contains(rep.TicketVerdicts[0].ScanLapseReasons, "current_query_truncated") {
		t.Fatalf("truncated findings must block VERIFIED_DONE with current_query_truncated, got %+v", rep.TicketVerdicts)
	}
	if !slices.Contains(rep.Truth.TruncationReasons, "regressions_truncated") {
		t.Fatalf("expected regressions_truncated in Truth.TruncationReasons, got %+v", rep.Truth.TruncationReasons)
	}
	// BaselineWindowDays=90 must request at least 120 dates from ListDates (not clamped to 60!).
	if snaps.lastDateLimit < 120 {
		t.Fatalf("ListDates limit = %d, want >= 120 for 90-day window", snaps.lastDateLimit)
	}

	// 2. Snapshot mode with CurrentDate=2026-06-10 and window 5 days must anchor at CurrentDate and skip 2026-06-18!
	snapRep, err := svc.Evaluate(context.Background(), ProgressRequest{
		CurrentDate:        time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC),
		BaselineWindowDays: 5,
	})
	if err != nil {
		t.Fatalf("Evaluate(anchored baseline) error = %v", err)
	}
	if snapRep.BaselineDate == nil || snapRep.BaselineDate.Format("2006-01-02") != "2026-06-05" {
		t.Fatalf("expected baseline anchored to CurrentDate=2026-06-10 minus 5d -> 2026-06-05, got %v", snapRep.BaselineDate)
	}
}

func TestServiceRegressionAccountsAndTrustedAdvisorPaginationAndCaseNormalization(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	manyAccounts := make([]cloudposture.AccountMetadataRow, cloudposture.MaxQueryLimit+1)
	for i := range manyAccounts {
		manyAccounts[i] = cloudposture.AccountMetadataRow{AccountID: "111111111111", Alias: "acct-page"}
	}
	manyTA := make([]cloudposture.TrustedAdvisorCheckRow, cloudposture.MaxQueryLimit+1)
	for i := range manyTA {
		manyTA[i] = cloudposture.TrustedAdvisorCheckRow{AccountID: "111111111111", CheckID: "ta-ok-chk", Status: "OK", LastUpdatedAt: timePtr(fresh)}
	}

	snaps := &filteringSnapshotReader{}
	svc, err := NewProgressService(Config{
		Snapshots:      snaps,
		Posture:        &stubPostureReader{},
		Findings:       &stubFindingReader{},
		Accounts:       &stubAccountReader{rows: manyAccounts},
		TrustedAdvisor: &stubTrustedAdvisorReader{rows: manyTA},
		Clock:          clock.NewSimulated(now),
		MaxFetchPages:  1,
	})
	if err != nil {
		t.Fatalf("NewProgressService() error = %v", err)
	}

	rep, err := svc.Evaluate(context.Background(), ProgressRequest{
		BaselineDate: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		Region:       "US-EAST-1",
		ResourceType: "aws_ec2_instance",
		CVEID:        "cve-2026-0001",
	})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	if !slices.Contains(rep.Truth.TruncationReasons, "accounts_truncated") ||
		!slices.Contains(rep.Truth.TruncationReasons, "trusted_advisor_truncated") {
		t.Fatalf("expected accounts_truncated and trusted_advisor_truncated, got %+v", rep.Truth.TruncationReasons)
	}
	if len(snaps.lastSnapFilter) == 0 {
		t.Fatalf("expected baseline snapshot filter to be recorded")
	}
	f := snaps.lastSnapFilter[0]
	if f.Region != "us-east-1" || f.ResourceType != "AWS_EC2_INSTANCE" || f.CVEID != "CVE-2026-0001" {
		t.Fatalf("expected normalized SQL filter (us-east-1, AWS_EC2_INSTANCE, CVE-2026-0001), got %+v", f)
	}
}

func TestServiceRegressionAccountFilterPreservesAmbiguityAndSharedAnchors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	fresh := now.Add(-1 * time.Hour)

	accounts := &stubAccountReader{
		rows: []cloudposture.AccountMetadataRow{
			{AccountID: "111111111111", Alias: "shared-prod"},
			{AccountID: "222222222222", Alias: "shared-prod"},
		},
	}
	posture := &stubPostureReader{
		rows: []cloudposture.PostureRow{
			activePosture("111111111111", "us-east-1", "AWS_EC2_INSTANCE", "i-0a00000000000001", "ACTIVE", false, fresh),
			{
				ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
				AccountID: "111111111111", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
				ResourceID: "sha256:ecr11", RepositoryName: "shared-ecr-repo", ScanStatus: "ACTIVE",
				LastScannedAt: timePtr(fresh), ObservedAt: fresh,
			},
			{
				ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
				AccountID: "222222222222", Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE",
				ResourceID: "sha256:ecr22", RepositoryName: "shared-ecr-repo", ScanStatus: "ACTIVE",
				LastScannedAt: timePtr(fresh), ObservedAt: fresh,
			},
			{
				ScopeID: "scope-1", Provider: "aws", SourceService: "inspector2",
				AccountID: "111111111111", Region: "us-east-1", ResourceType: "AWS_AUTO_SCALING_GROUP",
				ResourceID: "shared-web-asg", ScanStatus: "ACTIVE",
				LastScannedAt: timePtr(fresh), ObservedAt: fresh,
			},
		},
	}
	ta := &stubTrustedAdvisorReader{
		rows: []cloudposture.TrustedAdvisorCheckRow{
			{AccountID: "111111111111", CheckID: "ta-shared-chk", Status: "OK", LastUpdatedAt: timePtr(fresh)},
			{AccountID: "222222222222", CheckID: "ta-shared-chk", Status: "OK", LastUpdatedAt: timePtr(fresh)},
		},
	}
	workItems := &stubWorkItemReader{
		items: []WorkItem{
			{WorkItemKey: "SEC-AMB", Title: "Patch shared-prod", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
			{WorkItemKey: "SEC-ECR-UNSCOPED", Title: "Patch shared-ecr-repo", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
			{WorkItemKey: "SEC-FLEET-UNSCOPED", Title: "Patch shared-web-asg", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
			{WorkItemKey: "SEC-TA-UNSCOPED", Title: "Fix ta-shared-chk", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
			{WorkItemKey: "SEC-ECR-EXPLICIT", Title: "Patch shared-ecr-repo in 111111111111", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
			{WorkItemKey: "SEC-TA-EXPLICIT", Title: "Fix ta-shared-chk in 111111111111", Status: "Done", Assignee: "alice", UpdatedAt: timePtr(fresh)},
		},
	}

	svc, err := NewProgressService(Config{
		Snapshots:      &stubSnapshotReader{},
		Posture:        posture,
		Findings:       &stubFindingReader{},
		Accounts:       accounts,
		TrustedAdvisor: ta,
		WorkItems:      workItems,
		Clock:          clock.NewSimulated(now),
	})
	if err != nil {
		t.Fatalf("NewProgressService() error = %v", err)
	}

	rep, err := svc.Evaluate(context.Background(), ProgressRequest{AccountID: "111111111111"})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}

	byKey := map[string]TicketVerification{}
	for _, v := range rep.TicketVerdicts {
		byKey[v.WorkItemKey] = v
	}
	if byKey["SEC-AMB"].Verdict != VerdictAmbiguousTarget {
		t.Fatalf("duplicate alias under req.AccountID must stay AMBIGUOUS_TARGET, got %+v", byKey["SEC-AMB"])
	}
	for _, key := range []string{"SEC-ECR-UNSCOPED", "SEC-FLEET-UNSCOPED", "SEC-TA-UNSCOPED"} {
		if byKey[key].Verdict != VerdictScanLapsedUnverified || byKey[key].VerdictReason != "request_filter_narrowed_ticket_scope" {
			t.Fatalf("%s under req.AccountID must be SCAN_LAPSED_UNVERIFIED(request_filter_narrowed_ticket_scope), got %+v", key, byKey[key])
		}
	}
	for _, key := range []string{"SEC-ECR-EXPLICIT", "SEC-TA-EXPLICIT"} {
		if byKey[key].Verdict != VerdictVerifiedDone {
			t.Fatalf("%s with explicit account ID must remain VERIFIED_DONE, got %+v", key, byKey[key])
		}
	}

	// Without WorkItems configured, fetchAccounts still forwards req.AccountID.
	noWISvc, err := NewProgressService(Config{
		Snapshots: &stubSnapshotReader{},
		Posture:   posture,
		Findings:  &stubFindingReader{},
		Accounts:  accounts,
		Clock:     clock.NewSimulated(now),
	})
	if err != nil {
		t.Fatalf("NewProgressService(no WorkItems) error = %v", err)
	}
	if _, err := noWISvc.Evaluate(context.Background(), ProgressRequest{AccountID: "111111111111"}); err != nil {
		t.Fatalf("Evaluate(no WorkItems) error = %v", err)
	}
	if len(accounts.lastFilters) < 2 || accounts.lastFilters[0].AccountID != "" || accounts.lastFilters[1].AccountID != "111111111111" {
		t.Fatalf("expected accounts filter AccountID='' with WorkItems and '111111111111' without, got %+v", accounts.lastFilters)
	}
}

func TestServiceRegressionHistoricalCurrentDateBaselineDateLimit(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	currentDate := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -90) // 2026-03-22
	dates := make([]time.Time, 0, 140)
	for i := range 140 {
		dates = append(dates, now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -i))
	}
	snaps := &filteringSnapshotReader{dates: dates}

	svc, err := NewProgressService(Config{
		Snapshots: snaps,
		Posture:   &stubPostureReader{},
		Findings:  &stubFindingReader{},
		Clock:     clock.NewSimulated(now),
	})
	if err != nil {
		t.Fatalf("NewProgressService() error = %v", err)
	}

	rep, err := svc.Evaluate(context.Background(), ProgressRequest{
		CurrentDate:        currentDate,
		BaselineWindowDays: 30,
	})
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	if snaps.lastDateLimit < 150 {
		t.Fatalf("ListDates limit = %d, want >= 150 for CurrentDate 90d ago + 30d window", snaps.lastDateLimit)
	}
	wantBase := currentDate.AddDate(0, 0, -30).Format("2006-01-02")
	if rep.BaselineDate == nil || rep.BaselineDate.Format("2006-01-02") != wantBase {
		t.Fatalf("BaselineDate = %v, want %s", rep.BaselineDate, wantBase)
	}
}
