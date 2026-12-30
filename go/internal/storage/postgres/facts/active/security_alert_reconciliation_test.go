// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	alertmatch "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity/alert"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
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

	_, err := ListSecurityAlertPartitionFacts(context.Background(), Env{}, "scope-12962", "gen-12962", []string{"repo-a"})
	if err == nil || !strings.Contains(err.Error(), "fact store database is required") {
		t.Fatalf("ListSecurityAlertPartitionFacts() error = %v, want database required", err)
	}
}

// TestListSecurityAlertPartitionFactsEmptyRepositoriesSkipsQuery proves a set
// that cleans to empty returns no facts without a round trip.
func TestListSecurityAlertPartitionFactsEmptyRepositoriesSkipsQuery(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	loaded, err := ListSecurityAlertPartitionFacts(context.Background(), Env{DB: db}, "scope-12962", "gen-12962", []string{"", "  "})
	if err != nil || loaded != nil {
		t.Fatalf("ListSecurityAlertPartitionFacts() = %v, %v, want nil, nil", loaded, err)
	}
	if len(db.Queries) != 0 {
		t.Fatalf("query count = %d, want 0", len(db.Queries))
	}
}

// TestListSecurityAlertPartitionFactsBindsCleanArgsAndScans proves the read
// binds scope, generation, and the trimmed, deduplicated, sorted repository
// set to the single indexed statement and scans live and tombstoned rows in
// the order the database returns them (#12962).
func TestListSecurityAlertPartitionFactsBindsCleanArgsAndScans(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{
		securityAlertPartitionFactRow("alert-1", false, `{"repository_id":"repo-a"}`),
		securityAlertPartitionFactRow("alert-2", true, `{"repository_id":"repo-b"}`),
	}}}}
	loaded, err := ListSecurityAlertPartitionFacts(
		context.Background(), Env{DB: db}, "scope-12962", "gen-12962", []string{"repo-b", " repo-a ", "repo-b", ""},
	)
	if err != nil {
		t.Fatalf("ListSecurityAlertPartitionFacts() error = %v", err)
	}
	if len(db.Queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(db.Queries))
	}
	call := db.Queries[0]
	if call.Query != ListSecurityAlertPartitionFactsQuery {
		t.Fatalf("query = %q, want ListSecurityAlertPartitionFactsQuery", call.Query)
	}
	if want := []any{"scope-12962", "gen-12962", []string{"repo-a", "repo-b"}}; !reflect.DeepEqual(call.Args, want) {
		t.Fatalf("args = %#v, want %#v", call.Args, want)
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

	query := ListSecurityAlertPartitionFactsQuery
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

	db := &fake.ExecQueryer{QueryResponses: []fake.Rows{{}}}
	if _, err := ListSecurityAlertPartitionFacts(context.Background(), Env{DB: db, StaticSnapshot: true}, "scope-12962", "gen-12962", []string{"repo-a"}); err != nil {
		t.Fatalf("ListSecurityAlertPartitionFacts() error = %v", err)
	}
	if len(db.Queries) != 1 || !strings.Contains(db.Queries[0].Query, "WHERE f.scope_id NOT LIKE 'image://derived/%'\n  AND f.scope_id = $1") {
		t.Fatalf("queries = %+v, want the derived image scope exclusion", db.Queries)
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
		_, err := ListSecurityAlertPartitionFacts(
			context.Background(), Env{DB: errReadinessQueryer{err: cause}}, "scope-12962", "gen-12962", []string{"repo-a"},
		)
		if !errors.Is(err, cause) || !strings.HasPrefix(err.Error(), "list security alert partition facts: ") {
			t.Fatalf("ListSecurityAlertPartitionFacts() error = %v, want wrapped cause", err)
		}
	})

	t.Run("scan_error", func(t *testing.T) {
		t.Parallel()
		scanCause := errors.New("corrupt payload column")
		rows := &oneShotScanErrRows{scanErr: scanCause}
		_, err := ListSecurityAlertPartitionFacts(
			context.Background(), Env{DB: oneShotRowsQueryer{rows: rows}}, "scope-12962", "gen-12962", []string{"repo-a"},
		)
		if !errors.Is(err, scanCause) || !strings.HasPrefix(err.Error(), "list security alert partition facts: ") {
			t.Fatalf("ListSecurityAlertPartitionFacts() scan error = %v, want wrapped %v", err, scanCause)
		}
	})

	t.Run("rows_err", func(t *testing.T) {
		t.Parallel()
		rowCause := errors.New("stream truncated")
		db := &fake.ExecQueryer{QueryResponses: []fake.Rows{{IterErr: rowCause}}}
		_, err := ListSecurityAlertPartitionFacts(
			context.Background(), Env{DB: db}, "scope-12962", "gen-12962", []string{"repo-a"},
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
		filter    alertmatch.SecurityAlertReconciliationFactFilter
		wantRepos []string
		wantPkgs  []string
		wantCVEs  []string
		wantGHSAs []string
	}{
		{
			name: "keyed_scoped_binds_repositories_only",
			filter: alertmatch.SecurityAlertReconciliationFactFilter{
				RepositoryIDs: []string{"acme/app", "repository:r_01"},
				PackageIDs:    []string{"pkg:npm/shared"},
				CVEIDs:        []string{"CVE-2026-0001"},
				GHSAIDs:       []string{"GHSA-1111-2222-3333"},
			},
			wantRepos: []string{"acme/app", "repository:r_01"},
		},
		{
			name: "unscoped_package_only_keeps_all_key_arms",
			filter: alertmatch.SecurityAlertReconciliationFactFilter{
				PackageIDs: []string{"pkg:npm/shared"},
				CVEIDs:     []string{"CVE-2026-0001"},
				GHSAIDs:    []string{"GHSA-1111-2222-3333"},
			},
			wantPkgs:  []string{"pkg:npm/shared"},
			wantCVEs:  []string{"CVE-2026-0001"},
			wantGHSAs: []string{"GHSA-1111-2222-3333"},
		},
		{
			name: "repository_only_binds_repositories",
			filter: alertmatch.SecurityAlertReconciliationFactFilter{
				RepositoryIDs: []string{"acme/app"},
			},
			wantRepos: []string{"acme/app"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
				{Data: [][]any{
					reconciliationFactRow("fact-alert", "security_alert.repository_alert", `{"repository_id":"acme/app"}`),
					reconciliationFactRow("fact-cons", "reducer_package_consumption_correlation", `{"repository_id":"repository:r_01","package_id":"pkg:npm/shared"}`),
				}},
				{}, // supports drain empty
			}}
			got, err := ListActiveSecurityAlertReconciliationFacts(context.Background(), Env{DB: database}, tc.filter)
			if err != nil {
				t.Fatalf("ListActiveSecurityAlertReconciliationFacts() error = %v", err)
			}
			if len(got) != 2 || got[0].FactID != "fact-alert" || got[1].FactID != "fact-cons" {
				t.Fatalf("loaded = %+v, want [fact-alert fact-cons]", got)
			}
			var factCall *fake.QueryCall
			for i := range database.Queries {
				if database.Queries[i].Query == ListActiveSecurityAlertReconciliationFactsKeyedQuery {
					factCall = &database.Queries[i]
					break
				}
			}
			if factCall == nil {
				t.Fatalf("expected keyed Stream A query not found in %d queries", len(database.Queries))
			}
			if len(factCall.Args) != 6 {
				t.Fatalf("Stream A args len = %d, want 6", len(factCall.Args))
			}
			for idx, want := range [][]string{tc.wantRepos, tc.wantPkgs, tc.wantCVEs, tc.wantGHSAs} {
				gotSlice, ok := factCall.Args[idx].([]string)
				if !ok || len(gotSlice) != len(want) || (len(want) > 0 && !reflect.DeepEqual(gotSlice, want)) {
					t.Fatalf("Stream A $%d = %#v, want %#v", idx+1, factCall.Args[idx], want)
				}
			}
		})
	}
}
