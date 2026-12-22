// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// TestBackfillSourceSelectionExcludesOpenRetirements pins the #10822 S2b
// open-tombstone source filter: every deferred-backfill source-selection
// surface must anti-join repository_retirements on an open row
// (readmitted_at IS NULL) so a retiring repository contributes no
// partition, no active generation, and no per-partition facts, while a
// re-admitted repository (readmitted_at IS NOT NULL) flows again.
func TestBackfillSourceSelectionExcludesOpenRetirements(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"ActiveScopeGenerationPartitionsQuery":                ActiveScopeGenerationPartitionsQuery,
		"ActiveRepositoryGenerationsQuery":                    ActiveRepositoryGenerationsQuery,
		"ListDeferredScopedRelationshipFactRecordsQuery":      ListDeferredScopedRelationshipFactRecordsQuery,
		"ListArgoCDGeneratorConfigFactRecordsQuery":           ListArgoCDGeneratorConfigFactRecordsQuery,
		"ListArgoCDGeneratorConfigFactRecordsFirstPageQuery":  ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
		"ListArgoCDGeneratorConfigFactRecordsCursorPageQuery": ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
	} {
		for _, want := range []string{
			"repository_retirements",
			"readmitted_at IS NULL",
			"NOT EXISTS",
		} {
			if !strings.Contains(query, want) {
				t.Errorf("%s missing open-tombstone filter fragment %q:\n%s", name, want, query)
			}
		}
	}

	// The anti-join keys on the repository identity the tombstone itself
	// records (repo_id through ingestion_scopes.partition_key, plus the
	// retired scope_id), never on payload text.
	for _, want := range []string{
		"retirement.repo_id = scope.partition_key",
		"retirement.scope_id = scope.scope_id",
	} {
		if !strings.Contains(ActiveScopeGenerationPartitionsQuery, want) {
			t.Fatalf("ActiveScopeGenerationPartitionsQuery missing %q:\n%s", want, ActiveScopeGenerationPartitionsQuery)
		}
		if !strings.Contains(ActiveRepositoryGenerationsQuery, want) {
			t.Fatalf("ActiveRepositoryGenerationsQuery missing %q:\n%s", want, ActiveRepositoryGenerationsQuery)
		}
		if !strings.Contains(ListArgoCDGeneratorConfigFactRecordsQuery, want) {
			t.Fatalf("ListArgoCDGeneratorConfigFactRecordsQuery missing %q:\n%s", want, ListArgoCDGeneratorConfigFactRecordsQuery)
		}
	}
	for _, want := range []string{
		"retirement.scope_id = $3",
		"retirement.repo_id = (",
		"scope.partition_key",
	} {
		if !strings.Contains(ListDeferredScopedRelationshipFactRecordsQuery, want) {
			t.Fatalf("ListDeferredScopedRelationshipFactRecordsQuery missing %q:\n%s",
				want, ListDeferredScopedRelationshipFactRecordsQuery)
		}
	}

	// #11918 shape invariants the filter must not regress: the scope_kind
	// filter stays inside latest_generations before the outer SELECT and
	// the targeted-derivation marker stays byte-identical.
	if count := strings.Count(ActiveRepositoryGenerationsQuery, "WHERE repo_id <> ''\n"); count != 1 {
		t.Fatalf("ActiveRepositoryGenerationsQuery targeted marker count = %d, want 1", count)
	}
	if count := strings.Count(ActiveRepositoryGenerationsQuery, "FROM ingestion_scopes AS scope"); count != 1 {
		t.Fatalf("ActiveRepositoryGenerationsQuery FROM ingestion_scopes count = %d, want 1", count)
	}
	if strings.Contains(ActiveRepositoryGenerationsQuery, "LEFT JOIN ingestion_scopes") {
		t.Fatalf("ActiveRepositoryGenerationsQuery must not gain a redundant LEFT JOIN ingestion_scopes")
	}

	// The operator probe shares the exact open-row predicate served by the
	// partial open-repo index.
	for _, want := range []string{"repository_retirements", "readmitted_at IS NULL", "count(*)"} {
		if !strings.Contains(OpenRepositoryRetirementsCountQuery, want) {
			t.Fatalf("OpenRepositoryRetirementsCountQuery missing %q:\n%s", want, OpenRepositoryRetirementsCountQuery)
		}
	}
}

type fakeRetirementCountQueryer struct {
	queryErr error
	rows     db.Rows
}

func (f fakeRetirementCountQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	return f.rows, nil
}

type fakeRetirementCountRows struct {
	count   int64
	hasRow  bool
	stepped bool
	scanErr error
	rowsErr error
}

func (r *fakeRetirementCountRows) Next() bool {
	if r.stepped || !r.hasRow {
		return false
	}
	r.stepped = true
	return true
}

func (r *fakeRetirementCountRows) Scan(dest ...any) error {
	if len(dest) == 1 {
		if p, ok := dest[0].(*int64); ok {
			*p = r.count
		}
	}
	return r.scanErr
}

func (r *fakeRetirementCountRows) Err() error   { return r.rowsErr }
func (r *fakeRetirementCountRows) Close() error { return nil }

// TestLogOpenRetirementSourceFilter exercises every branch of
// logOpenRetirementSourceFilter so open counts emit the operator signal,
// zero stays silent, and query/scan/rows errors never emit a false signal.
func TestLogOpenRetirementSourceFilter(t *testing.T) {
	buf := logging.CaptureStandardLogger(t)

	cases := []struct {
		name    string
		queryer db.Queryer
		want    string
	}{
		{
			name:    "positive open count logs structured event",
			queryer: fakeRetirementCountQueryer{rows: &fakeRetirementCountRows{hasRow: true, count: 3}},
			want:    "event_name=deferred_backfill.open_retirement_source_filter open_retirements=3",
		},
		{
			name:    "zero open count stays silent",
			queryer: fakeRetirementCountQueryer{rows: &fakeRetirementCountRows{hasRow: true, count: 0}},
			want:    "",
		},
		{
			name:    "query error logs distinct probe-failure event",
			queryer: fakeRetirementCountQueryer{queryErr: errors.New("boom")},
			want:    `event_name=deferred_backfill.open_retirement_source_filter_probe_failed error="boom"`,
		},
		{
			name:    "scan error logs distinct probe-failure event even when count populated",
			queryer: fakeRetirementCountQueryer{rows: &fakeRetirementCountRows{hasRow: true, count: 5, scanErr: errors.New("scan fail")}},
			want:    `event_name=deferred_backfill.open_retirement_source_filter_probe_failed error="scan fail"`,
		},
		{
			name:    "rows.Err logs distinct probe-failure event even after positive scan",
			queryer: fakeRetirementCountQueryer{rows: &fakeRetirementCountRows{hasRow: true, count: 5, rowsErr: errors.New("rows fail")}},
			want:    `event_name=deferred_backfill.open_retirement_source_filter_probe_failed error="rows fail"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buf.Reset()
			logOpenRetirementSourceFilter(context.Background(), tc.queryer)
			got := strings.TrimSpace(buf.String())
			if tc.want == "" {
				if got != "" {
					t.Fatalf("log output = %q, want silent", got)
				}
				return
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("log output = %q, want substring %q", got, tc.want)
			}
		})
	}
}
