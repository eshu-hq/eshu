// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// errReadinessQueryer fails every query: the readiness probe and the page
// load both observe the failure.
type errReadinessQueryer struct{ err error }

func (q errReadinessQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, q.err
}

func (q errReadinessQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, q.err
}

// readyThenErrQueryer answers the first query (the supports readiness probe)
// with ready=true and fails every query after it.
type readyThenErrQueryer struct {
	err   error
	calls int
}

func (q *readyThenErrQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	q.calls++
	if q.calls == 1 {
		return &queueFakeRows{rows: [][]any{{true}}}, nil
	}
	return nil, q.err
}

func (q *readyThenErrQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, q.err
}

// TestSecurityAlertReadinessProbeFailureIsLogged is the #10875 review
// regression: a failing readiness probe must emit its signal line instead
// of silently falling back to the legacy query.
func TestSecurityAlertReadinessProbeFailureIsLogged(t *testing.T) {
	buf := logging.CaptureStandardLogger(t)

	// The supports readiness probe (first query) succeeds; every later query,
	// the keys readiness probe and the page load, fails.
	store := FactStore{database: &readyThenErrQueryer{err: errors.New("probe boom")}}
	_, err := store.ListActiveSecurityAlertReconciliationFacts(
		context.Background(),
		securityalert.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}},
	)
	if err == nil {
		t.Fatal("ListActiveSecurityAlertReconciliationFacts() error = nil, want the page-load failure")
	}
	line := buf.String()
	if !strings.Contains(line, "event_name=security_alert_reconciliation_keys.readiness_probe_failed") {
		t.Fatalf("log = %q, want the readiness_probe_failed signal line", line)
	}
	if !strings.Contains(line, "repository_filters=1") {
		t.Fatalf("log = %q, want the filter-class counts", line)
	}
}

func securityAlertPartitionFactRow(factID string, tombstone bool, payload string) []any {
	return []any{
		factID, "scope-12962", "gen-12962", "security_alert.repository_alert",
		"stable-" + factID, "1.0.0", "github", int64(0), "reported", "github",
		"source-" + factID, "", "", time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC),
		tombstone, []byte(payload),
	}
}

// TestListSecurityAlertPartitionFactsRejectsMissingDatabase proves the indexed
// partition read fails loudly instead of reading as an empty partition.
func TestListSecurityAlertPartitionFactsRejectsMissingDatabase(t *testing.T) {
	t.Parallel()

	_, err := FactStore{}.ListSecurityAlertPartitionFacts(context.Background(), "scope-12962", "gen-12962", []string{"repo-a"})
	if err == nil || !strings.Contains(err.Error(), "fact store database is required") {
		t.Fatalf("ListSecurityAlertPartitionFacts() error = %v, want database required", err)
	}
}

// TestListSecurityAlertPartitionFactsEmptyRepositoriesSkipsQuery proves a set
// that cleans to empty returns no facts without a round trip.
func TestListSecurityAlertPartitionFactsEmptyRepositoriesSkipsQuery(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	loaded, err := NewFactStore(db).ListSecurityAlertPartitionFacts(context.Background(), "scope-12962", "gen-12962", []string{"", "  "})
	if err != nil || loaded != nil {
		t.Fatalf("ListSecurityAlertPartitionFacts() = %v, %v, want nil, nil", loaded, err)
	}
	if len(db.queries) != 0 {
		t.Fatalf("query count = %d, want 0", len(db.queries))
	}
}

// TestListSecurityAlertPartitionFactsBindsCleanArgsAndScans proves the read
// binds scope, generation, and the trimmed, deduplicated, sorted repository
// set to the single indexed statement and scans live and tombstoned rows in
// the order the database returns them (#12962).
func TestListSecurityAlertPartitionFactsBindsCleanArgsAndScans(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{
		securityAlertPartitionFactRow("alert-1", false, `{"repository_id":"repo-a"}`),
		securityAlertPartitionFactRow("alert-2", true, `{"repository_id":"repo-b"}`),
	}}}}
	loaded, err := NewFactStore(db).ListSecurityAlertPartitionFacts(
		context.Background(), "scope-12962", "gen-12962", []string{"repo-b", " repo-a ", "repo-b", ""},
	)
	if err != nil {
		t.Fatalf("ListSecurityAlertPartitionFacts() error = %v", err)
	}
	if len(db.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(db.queries))
	}
	call := db.queries[0]
	if call.query != listSecurityAlertPartitionFactsQuery {
		t.Fatalf("query = %q, want listSecurityAlertPartitionFactsQuery", call.query)
	}
	if want := []any{"scope-12962", "gen-12962", []string{"repo-a", "repo-b"}}; !reflect.DeepEqual(call.args, want) {
		t.Fatalf("args = %#v, want %#v", call.args, want)
	}
	if len(loaded) != 2 || loaded[0].FactID != "alert-1" || loaded[1].FactID != "alert-2" {
		t.Fatalf("loaded = %+v, want alert-1 then alert-2", loaded)
	}
	if loaded[0].IsTombstone || !loaded[1].IsTombstone {
		t.Fatalf("tombstones = %v/%v, want false/true", loaded[0].IsTombstone, loaded[1].IsTombstone)
	}
	if got := loaded[1].Payload["repository_id"]; got != "repo-b" {
		t.Fatalf("payload repository_id = %v, want repo-b", got)
	}
}

// TestListSecurityAlertPartitionFactsQueryShape pins the arms that let each
// branch use its partial index and the outer scope generation fence.
func TestListSecurityAlertPartitionFactsQueryShape(t *testing.T) {
	t.Parallel()

	query := listSecurityAlertPartitionFactsQuery
	liveArm, tombstoneArm, ok := strings.Cut(query, "UNION")
	if !ok {
		t.Fatalf("query = %q, want a UNION of live and tombstone arms", query)
	}
	tombstoneArm, outer, _ := strings.Cut(tombstoneArm, "SELECT\n    f.fact_id")
	for _, want := range []string{"domain_family = 'supply_chain'", "is_tombstone = FALSE", "(payload ->> 'repository_id') = ANY($3::text[])", "generation_id = $2"} {
		if !strings.Contains(liveArm, want) {
			t.Fatalf("live arm missing %q:\n%s", want, liveArm)
		}
	}
	if strings.Contains(liveArm, "scope_id") {
		t.Fatalf("live arm names scope_id; the planner would leave the repository lookup index:\n%s", liveArm)
	}
	for _, want := range []string{"domain_family = 'supply_chain'", "scope_id = $1", "is_tombstone = TRUE", `fact_kind NOT LIKE 'reducer\_%'`} {
		if !strings.Contains(tombstoneArm, want) {
			t.Fatalf("tombstone arm missing %q:\n%s", want, tombstoneArm)
		}
	}
	for _, want := range []string{"ON f.domain_family = 'supply_chain'", "WHERE f.scope_id = $1", "AND f.generation_id = $2", "ORDER BY f.observed_at ASC, f.fact_id ASC"} {
		if !strings.Contains(outer, want) {
			t.Fatalf("outer select missing %q:\n%s", want, outer)
		}
	}
	if strings.Contains(outer, "fact_kind =") || strings.Contains(outer, "fact_kind IN") {
		t.Fatalf("outer select repeats fact_kind; matched_ids must drive the join:\n%s", outer)
	}
	// The literal leaf must stay the kind's registered domain family, or
	// partition pruning would read the wrong leaf and return nothing.
	family, err := facts.DomainFamilyForFactKind(facts.SecurityAlertRepositoryAlertFactKind)
	if err != nil || family != "supply_chain" {
		t.Fatalf("DomainFamilyForFactKind(%q) = %q, %v; want supply_chain to match the query literal",
			facts.SecurityAlertRepositoryAlertFactKind, family, err)
	}
}

// TestListSecurityAlertPartitionFactsProtectedSnapshotExcludesDerivedScopes
// proves a supply-chain impact snapshot store applies the derived image scope
// exclusion of the protected kind-filtered read.
func TestListSecurityAlertPartitionFactsProtectedSnapshotExcludesDerivedScopes(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{}}}
	store := FactStore{database: db, impactStaticSnapshot: true}
	if _, err := store.ListSecurityAlertPartitionFacts(context.Background(), "scope-12962", "gen-12962", []string{"repo-a"}); err != nil {
		t.Fatalf("ListSecurityAlertPartitionFacts() error = %v", err)
	}
	if len(db.queries) != 1 || !strings.Contains(db.queries[0].query, "WHERE f.scope_id NOT LIKE 'image://derived/%'\n  AND f.scope_id = $1") {
		t.Fatalf("queries = %+v, want the derived image scope exclusion", db.queries)
	}
}

// TestListSecurityAlertPartitionFactsWrapsQueryErrors keeps the cause
// unwrappable for the reducer's retry classification across query, scan, and
// row-iteration errors.
func TestListSecurityAlertPartitionFactsWrapsQueryErrors(t *testing.T) {
	t.Parallel()

	t.Run("query_error", func(t *testing.T) {
		t.Parallel()
		cause := errors.New("connection reset")
		_, err := NewFactStore(errReadinessQueryer{err: cause}).ListSecurityAlertPartitionFacts(
			context.Background(), "scope-12962", "gen-12962", []string{"repo-a"},
		)
		if !errors.Is(err, cause) || !strings.HasPrefix(err.Error(), "list security alert partition facts: ") {
			t.Fatalf("ListSecurityAlertPartitionFacts() error = %v, want wrapped cause", err)
		}
	})

	t.Run("scan_error", func(t *testing.T) {
		t.Parallel()
		scanCause := errors.New("corrupt payload column")
		rows := &oneShotScanErrRows{scanErr: scanCause}
		_, err := NewFactStore(oneShotRowsQueryer{rows: rows}).ListSecurityAlertPartitionFacts(
			context.Background(), "scope-12962", "gen-12962", []string{"repo-a"},
		)
		if !errors.Is(err, scanCause) || !strings.HasPrefix(err.Error(), "list security alert partition facts: ") {
			t.Fatalf("ListSecurityAlertPartitionFacts() scan error = %v, want wrapped %v", err, scanCause)
		}
	})

	t.Run("rows_err", func(t *testing.T) {
		t.Parallel()
		rowCause := errors.New("stream truncated")
		db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rowErr: rowCause}}}
		_, err := NewFactStore(db).ListSecurityAlertPartitionFacts(
			context.Background(), "scope-12962", "gen-12962", []string{"repo-a"},
		)
		if !errors.Is(err, rowCause) || !strings.HasPrefix(err.Error(), "list security alert partition facts: ") {
			t.Fatalf("ListSecurityAlertPartitionFacts() rows error = %v, want wrapped %v", err, rowCause)
		}
	})
}

type oneShotRowsQueryer struct {
	rows db.Rows
}

func (q oneShotRowsQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func (q oneShotRowsQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

type oneShotScanErrRows struct {
	seen    bool
	scanErr error
}

func (r *oneShotScanErrRows) Next() bool {
	if r.seen {
		return false
	}
	r.seen = true
	return true
}

func (r *oneShotScanErrRows) Scan(...any) error { return r.scanErr }
func (r *oneShotScanErrRows) Err() error        { return nil }
func (r *oneShotScanErrRows) Close() error      { return nil }

// TestListActiveSecurityAlertReconciliationFactsScopesFactStreamToAlertRepos
// pins #12981: when RepositoryIDs is set alongside PackageIDs, CVEIDs, or
// GHSAIDs, Stream A binds only RepositoryIDs (empty package/CVE/advisory
// slices) on both keyed and legacy paths so hot shared packages/CVEs/advisories
// cannot fan out across other repositories, while unscoped filters without
// RepositoryIDs still bind their package/CVE/advisory slices unchanged.
func TestListActiveSecurityAlertReconciliationFactsScopesFactStreamToAlertRepos(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		keyed     bool
		filter    securityalert.SecurityAlertReconciliationFactFilter
		wantRepos []string
		wantPkgs  []string
		wantCVEs  []string
		wantGHSAs []string
	}{
		{
			name:  "keyed_scoped_binds_repositories_only",
			keyed: true,
			filter: securityalert.SecurityAlertReconciliationFactFilter{
				RepositoryIDs: []string{"acme/app", "repository:r_01"},
				PackageIDs:    []string{"pkg:npm/shared"},
				CVEIDs:        []string{"CVE-2026-0001"},
				GHSAIDs:       []string{"GHSA-1111-2222-3333"},
			},
			wantRepos: []string{"acme/app", "repository:r_01"},
		},
		{
			name:  "legacy_scoped_binds_repositories_only",
			keyed: false,
			filter: securityalert.SecurityAlertReconciliationFactFilter{
				RepositoryIDs: []string{"acme/app"},
				PackageIDs:    []string{"pkg:npm/shared"},
			},
			wantRepos: []string{"acme/app"},
		},
		{
			name:  "unscoped_package_only_keeps_all_key_arms",
			keyed: true,
			filter: securityalert.SecurityAlertReconciliationFactFilter{
				PackageIDs: []string{"pkg:npm/shared"},
				CVEIDs:     []string{"CVE-2026-0001"},
				GHSAIDs:    []string{"GHSA-1111-2222-3333"},
			},
			wantPkgs:  []string{"pkg:npm/shared"},
			wantCVEs:  []string{"CVE-2026-0001"},
			wantGHSAs: []string{"GHSA-1111-2222-3333"},
		},
		{
			name:  "repository_only_binds_repositories",
			keyed: true,
			filter: securityalert.SecurityAlertReconciliationFactFilter{
				RepositoryIDs: []string{"acme/app"},
			},
			wantRepos: []string{"acme/app"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database := &fakeExecQueryer{queryResponses: []queueFakeRows{
				{rows: [][]any{{true}}},     // supports readiness
				{rows: [][]any{{tc.keyed}}}, // keyed sidecar readiness
				{rows: [][]any{
					reconciliationFactRow("fact-alert", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
					reconciliationFactRow("fact-cons", "reducer_package_consumption_correlation", `{"repository_id":"repository:r_01","package_id":"pkg:npm/shared"}`),
				}},
				{rows: nil}, // supports drain empty
			}}
			got, err := NewFactStore(database).ListActiveSecurityAlertReconciliationFacts(context.Background(), tc.filter)
			if err != nil {
				t.Fatalf("ListActiveSecurityAlertReconciliationFacts() error = %v", err)
			}
			if len(got) != 2 || got[0].FactID != "fact-alert" || got[1].FactID != "fact-cons" {
				t.Fatalf("loaded = %+v, want [fact-alert fact-cons]", got)
			}
			wantSQL := listActiveSecurityAlertReconciliationFactsQuery
			if tc.keyed {
				wantSQL = listActiveSecurityAlertReconciliationFactsKeyedQuery
			}
			var factCall *fakeQueryCall
			for i := range database.queries {
				if database.queries[i].query == wantSQL {
					factCall = &database.queries[i]
					break
				}
			}
			if factCall == nil {
				t.Fatalf("expected Stream A query (%v) not found in %d queries", tc.keyed, len(database.queries))
			}
			if len(factCall.args) != 6 {
				t.Fatalf("Stream A args len = %d, want 6", len(factCall.args))
			}
			for idx, want := range [][]string{tc.wantRepos, tc.wantPkgs, tc.wantCVEs, tc.wantGHSAs} {
				gotSlice, ok := factCall.args[idx].([]string)
				if !ok || len(gotSlice) != len(want) || (len(want) > 0 && !reflect.DeepEqual(gotSlice, want)) {
					t.Fatalf("Stream A $%d = %#v, want %#v", idx+1, factCall.args[idx], want)
				}
			}
		})
	}
}
