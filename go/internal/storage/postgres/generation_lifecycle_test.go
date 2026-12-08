// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/generation"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func lifecycleRow(
	scopeID, generationID, scopeKind, sourceSystem, collectorKind, activeGen string,
	isActive bool,
	trigger, freshnessHint, generationStatus string,
	observed, ingested, activated, superseded any,
	total, outstanding, inflight, retrying, succeeded, failed, deadLetter int64,
	failureClass, failureMessage, failureWorkItemStatus string,
	failureObserved any,
) []any {
	return []any{
		scopeID, generationID, scopeKind, sourceSystem, collectorKind, activeGen,
		isActive, trigger, freshnessHint, generationStatus,
		observed, ingested, activated, superseded,
		total, outstanding, inflight, retrying, succeeded, failed, deadLetter,
		failureClass, failureMessage, failureWorkItemStatus, failureObserved,
		"",
		"",
	}
}

func TestListGenerationLifecycleActiveRecord(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 6, 9, 10, 0, 0, 0, time.UTC)
	ingested := observed.Add(time.Minute)
	activated := observed.Add(2 * time.Minute)
	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{
		lifecycleRow(
			"git-repository-scope:acme/app", "gen-active", "repository", "github", "git", "gen-active",
			true, "snapshot", "head_sha", "active",
			observed, ingested, activated, nil,
			3, 1, 1, 0, 1, 0, 0,
			"", "", "", nil,
		),
	}}}}
	store := NewStatusStore(queryer)

	page, err := store.ListGenerationLifecycle(context.Background(), generation.LifecycleFilter{
		ScopeID: "git-repository-scope:acme/app",
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle() error = %v", err)
	}
	if len(page.Records) != 1 {
		t.Fatalf("records = %d, want 1", len(page.Records))
	}
	rec := page.Records[0]
	if !rec.IsActive {
		t.Fatalf("IsActive = false, want true")
	}
	if rec.Status != "active" || rec.CurrentActiveGenerationID != "gen-active" {
		t.Fatalf("unexpected record: %+v", rec)
	}
	if rec.ObservedAt != "2026-06-09T10:00:00Z" || rec.ActivatedAt != "2026-06-09T10:02:00Z" {
		t.Fatalf("timestamps wrong: %+v", rec)
	}
	if rec.SupersededAt != "" {
		t.Fatalf("SupersededAt = %q, want empty", rec.SupersededAt)
	}
	if rec.QueueStatus.Total != 3 || rec.QueueStatus.Succeeded != 1 || rec.QueueStatus.InFlight != 1 {
		t.Fatalf("queue rollup wrong: %+v", rec.QueueStatus)
	}
	if rec.LatestFailure != nil {
		t.Fatalf("LatestFailure = %+v, want nil", rec.LatestFailure)
	}
	if page.Truncated {
		t.Fatalf("Truncated = true, want false")
	}
}

func TestListGenerationLifecyclePendingBuildingRecord(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 6, 9, 11, 0, 0, 0, time.UTC)
	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{
		lifecycleRow(
			"git-repository-scope:acme/app", "gen-pending", "repository", "github", "git", "",
			false, "snapshot", "head_sha", "pending",
			observed, observed, nil, nil,
			2, 2, 0, 0, 0, 0, 0,
			"", "", "", nil,
		),
	}}}}
	store := NewStatusStore(queryer)

	page, err := store.ListGenerationLifecycle(context.Background(), generation.LifecycleFilter{
		Repository: "acme/app",
		Limit:      50,
	})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle() error = %v", err)
	}
	rec := page.Records[0]
	if rec.Status != "pending" || rec.IsActive {
		t.Fatalf("unexpected pending record: %+v", rec)
	}
	if rec.QueueStatus.Outstanding != 2 {
		t.Fatalf("Outstanding = %d, want 2", rec.QueueStatus.Outstanding)
	}
}

func TestListGenerationLifecycleSupersededRecord(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 6, 9, 9, 0, 0, 0, time.UTC)
	superseded := observed.Add(time.Hour)
	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{
		lifecycleRow(
			"git-repository-scope:acme/app", "gen-old", "repository", "github", "git", "gen-new",
			false, "snapshot", "head_sha", "superseded",
			observed, observed, observed, superseded,
			1, 0, 0, 0, 1, 0, 0,
			"", "", "", nil,
		),
	}}}}
	store := NewStatusStore(queryer)

	page, err := store.ListGenerationLifecycle(context.Background(), generation.LifecycleFilter{
		GenerationID: "gen-old",
		Limit:        50,
	})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle() error = %v", err)
	}
	rec := page.Records[0]
	if rec.Status != "superseded" || rec.SupersededAt != "2026-06-09T10:00:00Z" {
		t.Fatalf("unexpected superseded record: %+v", rec)
	}
	if rec.CurrentActiveGenerationID != "gen-new" || rec.IsActive {
		t.Fatalf("superseded should not be active and points to gen-new: %+v", rec)
	}
}

func TestListGenerationLifecycleFailedRecordCarriesLatestFailure(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 6, 9, 8, 0, 0, 0, time.UTC)
	failureObserved := observed.Add(5 * time.Minute)
	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{
		lifecycleRow(
			"git-repository-scope:acme/app", "gen-failed", "repository", "github", "git", "",
			false, "snapshot", "head_sha", "failed",
			observed, observed, nil, nil,
			1, 0, 0, 0, 0, 1, 0,
			"parser_panic", "panic decoding tree", "failed",
			failureObserved,
		),
	}}}}
	store := NewStatusStore(queryer)

	page, err := store.ListGenerationLifecycle(context.Background(), generation.LifecycleFilter{
		ScopeID: "git-repository-scope:acme/app",
		Status:  "failed",
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle() error = %v", err)
	}
	rec := page.Records[0]
	if rec.LatestFailure == nil {
		t.Fatalf("LatestFailure = nil, want failure")
	}
	if rec.LatestFailure.FailureClass != "parser_panic" ||
		rec.LatestFailure.FailureMessage != "panic decoding tree" ||
		rec.LatestFailure.WorkItemStatus != "failed" ||
		rec.LatestFailure.ObservedAt != "2026-06-09T08:05:00Z" {
		t.Fatalf("unexpected failure: %+v", rec.LatestFailure)
	}
	if rec.QueueStatus.Failed != 1 {
		t.Fatalf("Failed = %d, want 1", rec.QueueStatus.Failed)
	}
}

func TestListGenerationLifecycleTruncatesAtLimit(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 6, 9, 7, 0, 0, 0, time.UTC)
	rows := make([][]any, 0, 3)
	for i := 0; i < 3; i++ {
		rows = append(rows, lifecycleRow(
			"git-repository-scope:acme/app", "gen-"+string(rune('a'+i)), "repository", "github", "git", "",
			false, "snapshot", "", "completed",
			observed, observed, nil, nil,
			0, 0, 0, 0, 0, 0, 0,
			"", "", "", nil,
		))
	}
	queryer := &fakeQueryer{responses: []fakeRows{{rows: rows}}}
	store := NewStatusStore(queryer)

	// limit 2 means the reader fetched limit+1 = 3 rows and must report
	// truncation while trimming the page back to 2.
	page, err := store.ListGenerationLifecycle(context.Background(), generation.LifecycleFilter{
		CollectorKind: "git",
		Limit:         2,
	})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle() error = %v", err)
	}
	if len(page.Records) != 2 {
		t.Fatalf("records = %d, want 2", len(page.Records))
	}
	if !page.Truncated {
		t.Fatalf("Truncated = false, want true")
	}
}

func TestListGenerationLifecycleSkippedRefreshHasNoOutstandingQueue(t *testing.T) {
	t.Parallel()

	// An unchanged/skipped refresh keeps the prior generation active and emits
	// no new work, so the active generation shows zero outstanding queue rows.
	observed := time.Date(2026, 6, 9, 6, 0, 0, 0, time.UTC)
	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{
		lifecycleRow(
			"git-repository-scope:acme/app", "gen-active", "repository", "github", "git", "gen-active",
			true, "snapshot", "unchanged", "completed",
			observed, observed, observed, nil,
			4, 0, 0, 0, 4, 0, 0,
			"", "", "", nil,
		),
	}}}}
	store := NewStatusStore(queryer)

	page, err := store.ListGenerationLifecycle(context.Background(), generation.LifecycleFilter{
		ScopeID: "git-repository-scope:acme/app",
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle() error = %v", err)
	}
	rec := page.Records[0]
	if rec.FreshnessHint != "unchanged" {
		t.Fatalf("FreshnessHint = %q, want unchanged", rec.FreshnessHint)
	}
	if rec.QueueStatus.Outstanding != 0 || rec.QueueStatus.Succeeded != 4 {
		t.Fatalf("skipped-refresh queue wrong: %+v", rec.QueueStatus)
	}
}

func TestListGenerationLifecyclePassesNormalizedLimitPlusOne(t *testing.T) {
	t.Parallel()

	queryer := &fakeQueryer{responses: []fakeRows{{}}}
	store := NewStatusStore(queryer)

	if _, err := store.ListGenerationLifecycle(context.Background(), generation.LifecycleFilter{
		Limit: generation.MaxLifecycleLimit + 100,
	}); err != nil {
		t.Fatalf("ListGenerationLifecycle() error = %v", err)
	}
	if len(queryer.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(queryer.queries))
	}
	if !strings.Contains(queryer.queries[0], "FROM scope_generations AS generation") {
		t.Fatalf("unexpected query:\n%s", queryer.queries[0])
	}
}

func TestListGenerationLifecycleRequiresQueryer(t *testing.T) {
	t.Parallel()

	var store StatusStore
	if _, err := store.ListGenerationLifecycle(context.Background(), generation.LifecycleFilter{}); err == nil {
		t.Fatal("expected error for nil queryer")
	}
}

func TestListGenerationLifecycleAggregatesAWSWarnings(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 6, 9, 12, 0, 0, 0, time.UTC)
	row := lifecycleRow(
		"aws:123456789012:us-east-1:aws", "gen-partial", "account", "aws", "aws", "gen-partial",
		true, "scheduled", "", "completed",
		observed, observed, observed, nil,
		2, 0, 0, 0, 2, 0, 0,
		"", "", "", nil,
	)
	warningsJSON := `[{"fact_kind":"aws_warning","warning_kind":"permission_denied","error_class":"access_denied","service_kind":"iam"},{"fact_kind":"aws_warning","warning_kind":"permission_denied","error_class":"permission_denied","service_kind":"ec2"},{"fact_kind":"aws_warning","warning_kind":"service_skipped","error_class":"unsupported","service_kind":"eks"},{"fact_kind":"aws_warning","warning_kind":"permission_denied","error_class":"access_denied","service_kind":"ec2"}]`
	row[len(row)-2] = warningsJSON

	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{row}}}}
	page, err := NewStatusStore(queryer).ListGenerationLifecycle(context.Background(), generation.LifecycleFilter{
		ScopeID: "aws:123456789012:us-east-1:aws",
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle() error = %v", err)
	}
	if len(page.Records) != 1 {
		t.Fatalf("records = %d, want 1", len(page.Records))
	}
	rec := page.Records[0]
	if rec.WarningCount != 4 {
		t.Fatalf("WarningCount = %d, want 4", rec.WarningCount)
	}
	if got, want := strings.Join(rec.DeniedServices, ","), "ec2,iam"; got != want {
		t.Fatalf("DeniedServices = %v, want [ec2 iam]", rec.DeniedServices)
	}
	if got, want := strings.Join(rec.SkippedServices, ","), "eks"; got != want {
		t.Fatalf("SkippedServices = %v, want [eks]", rec.SkippedServices)
	}
}

func TestListGenerationLifecycleMapsLoaderFailedAndRejectsMalformedWarningsJSON(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 6, 9, 12, 0, 0, 0, time.UTC)
	row := lifecycleRow(
		"aws:123456789012:us-east-1:aws", "gen-partial", "account", "aws", "aws", "gen-partial",
		true, "scheduled", "", "completed",
		observed, observed, observed, nil,
		2, 0, 0, 0, 2, 0, 0,
		"", "", "", nil,
	)
	row[len(row)-2] = `[{"warning_kind":"loader_failed","error_class":"throttled","service_kind":"eks"},{"warning_kind":"loader_failed","error_class":"access_denied","service_kind":"iam"}]`

	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{row}}}}
	page, err := NewStatusStore(queryer).ListGenerationLifecycle(context.Background(), generation.LifecycleFilter{
		ScopeID: "aws:123456789012:us-east-1:aws",
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle() error = %v", err)
	}
	rec := page.Records[0]
	if rec.WarningCount != 2 || strings.Join(rec.DeniedServices, ",") != "iam" || strings.Join(rec.SkippedServices, ",") != "eks" {
		t.Fatalf("unexpected loader_failed rollup: %+v", rec)
	}

	badRow := append([]any(nil), row...)
	badRow[len(badRow)-2] = "{invalid-json"
	if _, err := NewStatusStore(&fakeQueryer{responses: []fakeRows{{rows: [][]any{badRow}}}}).ListGenerationLifecycle(
		context.Background(),
		generation.LifecycleFilter{ScopeID: "aws:123456789012:us-east-1:aws", Limit: 50},
	); err == nil {
		t.Fatal("ListGenerationLifecycle() error = nil for malformed aws_warnings_json, want error")
	}
}

func TestListGenerationLifecycleQueryPagesBeforeLateralWarningProbe(t *testing.T) {
	t.Parallel()

	cteIdx := strings.Index(listGenerationLifecycleQuery, "WITH paged_generations AS (")
	limitIdx := strings.Index(listGenerationLifecycleQuery, "LIMIT $7")
	fromPagedIdx := strings.Index(listGenerationLifecycleQuery, "FROM paged_generations AS generation")
	lateralIdx := strings.Index(listGenerationLifecycleQuery, "LEFT JOIN LATERAL")
	if cteIdx < 0 || limitIdx < 0 || fromPagedIdx < 0 || lateralIdx < 0 {
		t.Fatalf("listGenerationLifecycleQuery missing paged_generations CTE / LIMIT / LATERAL markers:\n%s", listGenerationLifecycleQuery)
	}
	if cteIdx >= limitIdx || limitIdx >= fromPagedIdx || fromPagedIdx >= lateralIdx {
		t.Fatalf("listGenerationLifecycleQuery must bound paged_generations with LIMIT $7 before LATERAL joins (cte=%d limit=%d fromPaged=%d lateral=%d)",
			cteIdx, limitIdx, fromPagedIdx, lateralIdx)
	}
	wantWarnLimit := fmt.Sprintf("LIMIT %d", awsWarningPerRowLimit+1)
	if !strings.Contains(listGenerationLifecycleQuery, "ORDER BY fr.observed_at DESC, fr.fact_id ASC") || !strings.Contains(listGenerationLifecycleQuery, wantWarnLimit) {
		t.Fatalf("listGenerationLifecycleQuery must cap per-generation aws_warning LATERAL with ORDER BY fr.observed_at DESC, fr.fact_id ASC and %s:\n%s", wantWarnLimit, listGenerationLifecycleQuery)
	}
}

func TestListGenerationLifecycleTruncatesOverLimitAWSWarnings(t *testing.T) {
	now := time.Date(2026, 4, 2, 16, 0, 0, 0, time.UTC)
	buildWarningsJSON := func(n int) string {
		items := make([]string, 0, n)
		for i := 0; i < n; i++ {
			items = append(items, `{"warning_kind":"permission_denied","error_class":"access_denied","service_kind":"iam"}`)
		}
		return "[" + strings.Join(items, ",") + "]"
	}
	makeRow := func(genID, warningsJSON string) []any {
		return []any{
			"aws:123456789012:us-east-1:aws", genID, "account", "aws", "aws",
			genID, true, "scheduled", "fresh", "completed",
			now, now, now, nil,
			int64(1), int64(0), int64(0), int64(0), int64(1), int64(0), int64(0),
			"", "", "", nil,
			warningsJSON,
			"",
		}
	}

	logBuf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn})
	})

	exactStore := NewStatusStore(&fakeQueryer{responses: []fakeRows{{rows: [][]any{
		makeRow("gen-exact", buildWarningsJSON(awsWarningPerRowLimit)),
	}}}})
	exactPage, err := exactStore.ListGenerationLifecycle(context.Background(), generation.LifecycleFilter{ScopeID: "aws:123456789012:us-east-1:aws", Limit: 10})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle(exact) error = %v", err)
	}
	if len(exactPage.Records) != 1 || exactPage.Records[0].WarningCount != awsWarningPerRowLimit || exactPage.Records[0].WarningsTruncated {
		t.Fatalf("exact boundary record = %+v, want WarningCount=%d WarningsTruncated=false", exactPage.Records, awsWarningPerRowLimit)
	}
	if logBuf.String() != "" {
		t.Fatalf("exact boundary unexpectedly emitted warning log: %s", logBuf.String())
	}

	overStore := NewStatusStore(&fakeQueryer{responses: []fakeRows{{rows: [][]any{
		makeRow("gen-over", buildWarningsJSON(awsWarningPerRowLimit+1)),
	}}}})
	overPage, err := overStore.ListGenerationLifecycle(context.Background(), generation.LifecycleFilter{ScopeID: "aws:123456789012:us-east-1:aws", Limit: 10})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle(over) error = %v", err)
	}
	if len(overPage.Records) != 1 || overPage.Records[0].WarningCount != awsWarningPerRowLimit || !overPage.Records[0].WarningsTruncated {
		t.Fatalf("over-limit record = %+v, want WarningCount=%d WarningsTruncated=true", overPage.Records, awsWarningPerRowLimit)
	}
	if !strings.Contains(logBuf.String(), "generation lifecycle aws_warning rollup truncated at per-row limit") {
		t.Fatalf("expected truncation WARN log, got %q", logBuf.String())
	}
}
