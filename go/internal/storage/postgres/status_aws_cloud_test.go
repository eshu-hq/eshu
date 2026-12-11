// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func TestReadAWSCloudScanStatusesMapsNullTimesUTCAndTruncation(t *testing.T) {
	t.Parallel()

	offsetTime := time.Date(2026, 5, 13, 9, 30, 0, 0, time.FixedZone("EDT", -4*60*60))
	rows := make([][]any, 0, awsCloudScanStatusLimit+1)
	for i := 0; i < awsCloudScanStatusLimit+1; i++ {
		rows = append(rows, awsCloudScanStatusRow(offsetTime))
	}
	queryer := &fakeQueryer{responses: []fakeRows{{rows: rows}}}

	statuses, truncated, err := readAWSCloudScanStatuses(context.Background(), queryer)
	if err != nil {
		t.Fatalf("readAWSCloudScanStatuses() error = %v, want nil", err)
	}
	if len(statuses) != awsCloudScanStatusLimit {
		t.Fatalf("statuses = %d, want %d", len(statuses), awsCloudScanStatusLimit)
	}
	if !truncated {
		t.Fatal("truncated = false, want true")
	}
	row := statuses[0]
	if !row.LastStartedAt.IsZero() || !row.LastCompletedAt.IsZero() || !row.LastSuccessfulAt.IsZero() {
		t.Fatalf("nullable times = %s/%s/%s, want zero values", row.LastStartedAt, row.LastCompletedAt, row.LastSuccessfulAt)
	}
	if row.LastObservedAt.Location() != time.UTC || row.UpdatedAt.Location() != time.UTC {
		t.Fatalf("times not normalized to UTC: observed=%s updated=%s", row.LastObservedAt, row.UpdatedAt)
	}
	if !strings.Contains(queryer.queries[0], "LIMIT $1") {
		t.Fatalf("query = %s, want bounded parameterized limit", queryer.queries[0])
	}
}

func TestReadAWSCloudScanStatusesReturnsQueryError(t *testing.T) {
	t.Parallel()

	want := errors.New("query failed")
	_, _, err := readAWSCloudScanStatuses(
		context.Background(),
		&fakeQueryer{responses: []fakeRows{{err: want}}},
	)
	if !errors.Is(err, want) {
		t.Fatalf("readAWSCloudScanStatuses() error = %v, want %v", err, want)
	}
}

func awsCloudScanStatusRow(observedAt time.Time) []any {
	return []any{
		"aws-prod",
		"123456789012",
		"us-east-1",
		"ecr",
		"",
		"",
		"partial",
		"committed",
		"budget_exhausted",
		"budget hit",
		int64(51),
		int64(3),
		int64(1),
		int64(10),
		int64(4),
		int64(2),
		true,
		false,
		nil,
		observedAt,
		nil,
		nil,
		observedAt,
		"[]",
	}
}

func TestReadAWSCloudScanStatusesAggregatesAWSWarningsFromFactRecords(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 13, 9, 30, 0, 0, time.UTC)
	row := awsCloudScanStatusRow(observedAt)
	row[4] = "succeeded"
	row[6] = ""
	row[7] = ""
	row[10] = int64(0)
	warningsJSON := `[{"fact_kind":"aws_warning","warning_kind":"permission_denied","error_class":"access_denied","service_kind":"iam"},{"fact_kind":"aws_warning","warning_kind":"permission_denied","error_class":"permission_denied","service_kind":"ec2"},{"fact_kind":"aws_warning","warning_kind":"service_skipped","error_class":"unsupported","service_kind":"eks"}]`
	row = append([]any{row[0], row[1], row[2], row[3]}, "aws:123456789012:us-east-1:aws", "gen-1")
	_ = row
	fullRow := []any{
		"aws-prod", "123456789012", "us-east-1", "ecr",
		"aws:123456789012:us-east-1:aws", "gen-1",
		"succeeded", "committed", "", "",
		int64(51), int64(0), int64(0), int64(10), int64(4), int64(2),
		false, false, nil, observedAt, observedAt, observedAt, observedAt,
		warningsJSON,
	}
	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{fullRow}}}}
	statuses, truncated, err := readAWSCloudScanStatuses(context.Background(), queryer)
	if err != nil {
		t.Fatalf("readAWSCloudScanStatuses() error = %v", err)
	}
	if truncated || len(statuses) != 1 {
		t.Fatalf("len=%d truncated=%t, want len=1 truncated=false", len(statuses), truncated)
	}
	got := statuses[0]
	if got.WarningCount != 3 {
		t.Fatalf("WarningCount = %d, want 3", got.WarningCount)
	}
	if strings.Join(got.DeniedServices, ",") != "ec2,iam" {
		t.Fatalf("DeniedServices = %v, want [ec2 iam]", got.DeniedServices)
	}
	if strings.Join(got.SkippedServices, ",") != "eks" {
		t.Fatalf("SkippedServices = %v, want [eks]", got.SkippedServices)
	}
}

func TestReadAWSCloudScanStatusesMapsSatelliteLoaderFailedWarnings(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 13, 9, 30, 0, 0, time.UTC)
	warningsJSON := `[` +
		`{"fact_kind":"aws_warning","warning_kind":"loader_failed","error_class":"throttled","service_kind":"eks"},` +
		`{"fact_kind":"aws_warning","warning_kind":"loader_failed","error_class":"not_found","service_kind":"rds"},` +
		`{"fact_kind":"aws_warning","warning_kind":"loader_failed","error_class":"network_timeout","service_kind":"lambda"},` +
		`{"fact_kind":"aws_warning","warning_kind":"loader_failed","error_class":"loader_error","service_kind":"kms"},` +
		`{"fact_kind":"aws_warning","warning_kind":"loader_failed","error_class":"access_denied","service_kind":"iam"},` +
		`{"fact_kind":"aws_warning","warning_kind":"loader_failed","error_class":"permission_denied","service_kind":"ec2"}` +
		`]`
	fullRow := []any{
		"aws-prod", "123456789012", "us-east-1", "eks",
		"aws:123456789012:us-east-1:aws", "gen-1",
		"succeeded", "committed", "", "",
		int64(51), int64(0), int64(0), int64(10), int64(4), int64(2),
		false, false, nil, observedAt, observedAt, observedAt, observedAt,
		warningsJSON,
	}
	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{fullRow}}}}
	statuses, _, err := readAWSCloudScanStatuses(context.Background(), queryer)
	if err != nil {
		t.Fatalf("readAWSCloudScanStatuses() error = %v", err)
	}
	got := statuses[0]
	if got.WarningCount != 6 || got.FactWarningCount != 6 {
		t.Fatalf("WarningCount=%d FactWarningCount=%d, want 6/6", got.WarningCount, got.FactWarningCount)
	}
	if strings.Join(got.DeniedServices, ",") != "ec2,iam" {
		t.Fatalf("DeniedServices = %v, want [ec2 iam]", got.DeniedServices)
	}
	if strings.Join(got.SkippedServices, ",") != "eks,kms,lambda,rds" {
		t.Fatalf("SkippedServices = %v, want [eks kms lambda rds]", got.SkippedServices)
	}
}

// TestReadAWSCloudScanStatusesKeepsPostureCutsOutOfServiceRollups proves a cut
// posture read (eshu-hq/eshu#12540) counts as a warning but never as a skipped
// or denied service, because the service's other reads completed. The fields
// are the ones the AWS collector's posture-truncated warning golden carries. A
// whole-service failure of the same service still marks it skipped.
func TestReadAWSCloudScanStatusesKeepsPostureCutsOutOfServiceRollups(t *testing.T) {
	t.Parallel()

	cut := func(errorClass string) string {
		return `{"warning_kind":"loader_failed","error_class":"` + errorClass +
			`","service_kind":"inspector2","effect":"posture-truncated"}`
	}
	cases := map[string]struct {
		warnings    []string
		wantSkipped []string
	}{
		"posture cut only": {warnings: []string{cut("network_timeout"), cut("loader_error"), cut("access_denied")}},
		"posture cut beside a whole-service failure": {
			warnings: []string{
				cut("network_timeout"),
				`{"warning_kind":"loader_failed","error_class":"throttled","service_kind":"inspector2","effect":"loader-failed"}`,
			},
			wantSkipped: []string{"inspector2"},
		},
		// Only Inspector2 has a posture read, and the finding reducer treats the
		// effect on any other service's warning as an ordinary loader failure,
		// so the rollup must too. The legacy inspector token is Inspector2.
		"posture effect on another service is a loader failure": {
			warnings: []string{
				`{"warning_kind":"loader_failed","error_class":"network_timeout","service_kind":"guardduty","effect":"posture-truncated"}`,
			},
			wantSkipped: []string{"guardduty"},
		},
		"legacy inspector posture cut": {
			warnings: []string{
				`{"warning_kind":"loader_failed","error_class":"network_timeout","service_kind":"inspector","effect":"posture-truncated"}`,
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			row := awsCloudScanStatusRow(time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC))
			row[len(row)-1] = "[" + strings.Join(tc.warnings, ",") + "]"
			statuses, _, err := readAWSCloudScanStatuses(context.Background(),
				&fakeQueryer{responses: []fakeRows{{rows: [][]any{row}}}})
			if err != nil {
				t.Fatalf("readAWSCloudScanStatuses() error = %v", err)
			}
			got := statuses[0]
			if got.FactWarningCount != len(tc.warnings) {
				t.Fatalf("FactWarningCount = %d, want %d", got.FactWarningCount, len(tc.warnings))
			}
			if !slices.Equal(got.SkippedServices, tc.wantSkipped) || len(got.DeniedServices) != 0 {
				t.Fatalf("skipped = %v denied = %v, want skipped %v and none denied",
					got.SkippedServices, got.DeniedServices, tc.wantSkipped)
			}
		})
	}
}

// TestAWSWarningRollupQueriesReadTheEffect pins both rollup queries to select
// attributes.effect, which parseAWSWarningsJSON needs to tell a posture cut
// from a whole-service failure.
func TestAWSWarningRollupQueriesReadTheEffect(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"scan status": awsCloudScanStatusQuery, "generation lifecycle": listGenerationLifecycleQuery,
	} {
		for _, want := range []string{"fr.payload->'attributes'->>'effect'", "'effect', w.effect"} {
			if !strings.Contains(query, want) {
				t.Fatalf("%s query is missing %q", name, want)
			}
		}
	}
}

func TestReadAWSCloudScanStatusesSurfacesMalformedWarningsJSONError(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 13, 9, 30, 0, 0, time.UTC)
	fullRow := []any{
		"aws-prod", "123456789012", "us-east-1", "eks",
		"aws:123456789012:us-east-1:aws", "gen-1",
		"succeeded", "committed", "", "",
		int64(51), int64(0), int64(0), int64(10), int64(4), int64(2),
		false, false, nil, observedAt, observedAt, observedAt, observedAt,
		"{not valid json",
	}
	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{fullRow}}}}
	if _, _, err := readAWSCloudScanStatuses(context.Background(), queryer); err == nil {
		t.Fatal("readAWSCloudScanStatuses() error = nil for malformed aws_warnings_json, want non-nil wrapped error")
	}
}

func TestAWSCloudScanStatusQueryScopesWarningsByServiceKind(t *testing.T) {
	t.Parallel()

	if !strings.Contains(awsCloudScanStatusQuery, "fr.payload->>'service_kind' = aws_scan_status.service_kind") {
		t.Fatalf("awsCloudScanStatusQuery must scope aws_warning aggregation by service_kind:\n%s", awsCloudScanStatusQuery)
	}
}

func TestReadAWSCloudScanStatusesSkipsFactRecordsWhenFactWarningsDisabled(t *testing.T) {
	t.Parallel()

	queryer := &fakeQueryer{responses: []fakeRows{{rows: [][]any{awsCloudScanStatusRow(time.Now().UTC())}}}}
	if _, _, err := readAWSCloudScanStatusesWithWarnings(context.Background(), queryer, false); err != nil {
		t.Fatalf("readAWSCloudScanStatusesWithWarnings(false) error = %v", err)
	}
	if len(queryer.queries) != 1 || strings.Contains(queryer.queries[0], "fact_records") {
		t.Fatalf("metrics summary AWS scan status query must not query fact_records, got: %v", queryer.queries)
	}
}

func TestAWSCloudScanStatusQueryPagesBeforeLateralWarningProbe(t *testing.T) {
	t.Parallel()

	cteIdx := strings.Index(awsCloudScanStatusQuery, "WITH paged_statuses AS (")
	limitIdx := strings.Index(awsCloudScanStatusQuery, "LIMIT $1")
	fromPagedIdx := strings.Index(awsCloudScanStatusQuery, "FROM paged_statuses AS aws_scan_status")
	lateralIdx := strings.Index(awsCloudScanStatusQuery, "LEFT JOIN LATERAL")
	if cteIdx < 0 || limitIdx < 0 || fromPagedIdx < 0 || lateralIdx < 0 {
		t.Fatalf("awsCloudScanStatusQuery missing paged_statuses CTE / LIMIT / LATERAL markers:\n%s", awsCloudScanStatusQuery)
	}
	if cteIdx >= limitIdx || limitIdx >= fromPagedIdx || fromPagedIdx >= lateralIdx {
		t.Fatalf("awsCloudScanStatusQuery must bound paged_statuses with LIMIT $1 before LATERAL join (cte=%d limit=%d fromPaged=%d lateral=%d)",
			cteIdx, limitIdx, fromPagedIdx, lateralIdx)
	}
	wantWarnLimit := fmt.Sprintf("LIMIT %d", awsWarningPerRowLimit+1)
	if !strings.Contains(awsCloudScanStatusQuery, "ORDER BY fr.observed_at DESC, fr.fact_id ASC") || !strings.Contains(awsCloudScanStatusQuery, wantWarnLimit) {
		t.Fatalf("awsCloudScanStatusQuery must cap per-row aws_warning LATERAL with ORDER BY fr.observed_at DESC, fr.fact_id ASC and %s:\n%s", wantWarnLimit, awsCloudScanStatusQuery)
	}
}

func TestReadAWSCloudScanStatusesTruncatesOverLimitAWSWarnings(t *testing.T) {
	observedAt := time.Date(2026, 4, 15, 22, 15, 0, 0, time.UTC)
	buildWarningsJSON := func(n int) string {
		items := make([]string, 0, n)
		for i := 0; i < n; i++ {
			items = append(items, `{"warning_kind":"loader_failed","error_class":"throttled","service_kind":"ec2"}`)
		}
		return "[" + strings.Join(items, ",") + "]"
	}
	makeRow := func(persistedWarnings int64, warningsJSON string) []any {
		return []any{
			"aws-prod", "123456789012", "us-east-1", "ec2",
			"aws:123456789012:us-east-1:aws", "gen-1",
			"succeeded", "committed", "", "",
			int64(51), int64(0), persistedWarnings, int64(10), int64(4), int64(2),
			false, false, nil, observedAt, observedAt, observedAt, observedAt,
			warningsJSON,
		}
	}

	logBuf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn})
	})

	exactRows, _, err := readAWSCloudScanStatuses(context.Background(), &fakeQueryer{responses: []fakeRows{{rows: [][]any{
		makeRow(0, buildWarningsJSON(awsWarningPerRowLimit)),
	}}}})
	if err != nil {
		t.Fatalf("readAWSCloudScanStatuses(exact) error = %v", err)
	}
	if len(exactRows) != 1 || exactRows[0].FactWarningCount != awsWarningPerRowLimit || exactRows[0].WarningCount != awsWarningPerRowLimit || exactRows[0].WarningsTruncated {
		t.Fatalf("exact boundary scan status = %+v, want count=%d WarningsTruncated=false", exactRows, awsWarningPerRowLimit)
	}
	if logBuf.String() != "" {
		t.Fatalf("exact boundary unexpectedly emitted warning log: %s", logBuf.String())
	}

	overRows, _, err := readAWSCloudScanStatuses(context.Background(), &fakeQueryer{responses: []fakeRows{{rows: [][]any{
		makeRow(0, buildWarningsJSON(awsWarningPerRowLimit+1)),
		makeRow(300, buildWarningsJSON(awsWarningPerRowLimit+1)),
	}}}})
	if err != nil {
		t.Fatalf("readAWSCloudScanStatuses(over) error = %v", err)
	}
	if len(overRows) != 2 || overRows[0].FactWarningCount != awsWarningPerRowLimit || overRows[0].WarningCount != awsWarningPerRowLimit || !overRows[0].WarningsTruncated {
		t.Fatalf("over-limit scan status[0] = %+v, want count=%d WarningsTruncated=true", overRows, awsWarningPerRowLimit)
	}
	if overRows[1].FactWarningCount != awsWarningPerRowLimit || overRows[1].WarningCount != 300 || !overRows[1].WarningsTruncated {
		t.Fatalf("over-limit scan status[1] = %+v, want FactWarningCount=%d persisted WarningCount=300 WarningsTruncated=true", overRows[1], awsWarningPerRowLimit)
	}
	if !strings.Contains(logBuf.String(), "aws scan status aws_warning rollup truncated at per-row limit") {
		t.Fatalf("expected truncation WARN log, got %q", logBuf.String())
	}
}
