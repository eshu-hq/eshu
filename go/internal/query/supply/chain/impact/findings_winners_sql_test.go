// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/jackc/pgx/v5"
)

type recordingWinnersQueryer struct {
	lastQuery string
	lastArgs  []any
}

func (r *recordingWinnersQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	r.lastQuery = query
	r.lastArgs = append([]any(nil), args...)
	return nil, errors.New("recorded")
}

func (r *recordingWinnersQueryer) QueryRowContext(context.Context, string, ...any) db.Row {
	return nil
}

func extractPlaceholderOrdinals(sqlText string) map[int]bool {
	re := regexp.MustCompile(`\$(\d+)`)
	matches := re.FindAllStringSubmatch(sqlText, -1)
	out := make(map[int]bool, len(matches))
	for _, m := range matches {
		n, err := strconv.Atoi(m[1])
		if err == nil {
			out[n] = true
		}
	}
	return out
}

func assertEveryBoundArgReferenced(t *testing.T, sqlText string, argCount int) {
	t.Helper()
	used := extractPlaceholderOrdinals(sqlText)
	if len(used) != argCount {
		t.Fatalf("bind parameter count = %d (%v), want %d sequential parameters", len(used), used, argCount)
	}
	for i := 1; i <= argCount; i++ {
		if !used[i] {
			t.Fatalf("bound arg $%d is not referenced in SQL:\n%s", i, sqlText)
		}
	}
}

func assertOrderByHasNoCaseWhen(t *testing.T, sqlText string) {
	t.Helper()
	idx := strings.LastIndex(sqlText, "ORDER BY")
	if idx < 0 {
		t.Fatalf("SQL missing ORDER BY:\n%s", sqlText)
	}
	orderTail := sqlText[idx:]
	if strings.Contains(orderTail, "CASE WHEN") {
		t.Fatalf("ORDER BY must not contain CASE WHEN, got:\n%s", orderTail)
	}
}

func TestRouteWinnersEmitsActivePredicatesOnlyAndCacheDescribe(t *testing.T) {
	t.Parallel()

	if RouteWinners.wantsJITOff() {
		t.Fatal("RouteWinners.wantsJITOff() = true, want false (dynamic active-predicate cost stays below jit_above_cost)")
	}

	readAt := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)

	tests := []struct {
		name            string
		filter          FindingFilter
		want            []string
		wantNot         []string
		wantWhereHidden bool
		wantArgs        []any
	}{
		{
			name:   "repo and severity default finding_id sort no cursor no runtime",
			filter: FindingFilter{RepositoryID: "repository:r1", Severity: "critical", Limit: 51},
			want: []string{
				"FROM supply_chain_impact_canonical_winners AS w",
				"NOT EXISTS (",
				"scanner_image_result_fact_associations",
				"w.winner_scope_id NOT LIKE 'image://derived/%'",
				"w.repository_id = $2",
				"w.severity_bucket = $3",
				"ORDER BY w.finding_id ASC",
				"LIMIT $4",
			},
			wantNot: []string{
				"= '' OR",
				"= 0 OR",
				"$1 = $1",
				"runtime_filter_",
				"runtime_workload_",
				"filtered AS NOT MATERIALIZED",
				"SELECT c.priority_score",
				"CASE WHEN",
			},
			wantWhereHidden: true,
			wantArgs:        []any{readAt, "repository:r1", "critical", 51},
		},
		{
			name: "priority_score_desc without cursor omits filtered CTE and cursor subqueries",
			filter: FindingFilter{
				RepositoryID: "repository:r1",
				Severity:     "critical",
				Sort:         "priority_score_desc",
				Limit:        51,
			},
			want: []string{
				"w.repository_id = $2",
				"w.severity_bucket = $3",
				"ORDER BY w.priority_score DESC, (w.payload->>'known_exploited' = 'true') DESC, w.finding_id ASC",
				"LIMIT $4",
			},
			wantNot: []string{
				"= '' OR",
				"runtime_filter_",
				"filtered AS NOT MATERIALIZED",
				"SELECT c.priority_score",
				"CASE WHEN",
			},
			wantWhereHidden: true,
			wantArgs:        []any{readAt, "repository:r1", "critical", 51},
		},
		{
			name: "priority_score_desc with cursor keeps filter-scoped priority lookup and direct order",
			filter: FindingFilter{
				RepositoryID:   "repository:r1",
				Severity:       "critical",
				Sort:           "priority_score_desc",
				AfterFindingID: "finding:10",
				Limit:          25,
			},
			want: []string{
				"filtered AS NOT MATERIALIZED (",
				"SELECT c.priority_score FROM filtered c WHERE c.finding_id = $4",
				"-1)",
				"ORDER BY f.priority_score DESC, (f.payload->>'known_exploited' = 'true') DESC, f.finding_id ASC",
				"LIMIT $5",
			},
			wantNot: []string{
				"= '' OR",
				"runtime_filter_",
				"101)",
				"CASE WHEN",
			},
			wantWhereHidden: true,
			wantArgs:        []any{readAt, "repository:r1", "critical", "finding:10", 25},
		},
		{
			name: "priority_score_asc with cursor uses ascending bound and direct order",
			filter: FindingFilter{
				RepositoryID:   "repository:r1",
				Sort:           "priority_score_asc",
				AfterFindingID: "finding:10",
				Limit:          25,
			},
			want: []string{
				"filtered AS NOT MATERIALIZED (",
				"SELECT c.priority_score FROM filtered c WHERE c.finding_id = $3",
				"101)",
				"ORDER BY f.priority_score ASC, f.finding_id ASC",
				"LIMIT $4",
			},
			wantNot: []string{
				"= '' OR",
				"runtime_filter_",
				"-1)",
				"CASE WHEN",
			},
			wantWhereHidden: true,
			wantArgs:        []any{readAt, "repository:r1", "finding:10", 25},
		},
		{
			name: "finding_id sort with cursor emits simple finding_id predicate without filtered CTE",
			filter: FindingFilter{
				RepositoryID:   "repository:r1",
				Sort:           "finding_id",
				AfterFindingID: "finding:10",
				Limit:          25,
			},
			want: []string{
				"w.finding_id > $3",
				"ORDER BY w.finding_id ASC",
				"LIMIT $4",
			},
			wantNot: []string{
				"filtered AS NOT MATERIALIZED",
				"SELECT c.priority_score",
				"CASE WHEN",
			},
			wantWhereHidden: true,
			wantArgs:        []any{readAt, "repository:r1", "finding:10", 25},
		},
		{
			name: "service_id only includes runtime CTEs with unused dimensions stubbed and service EXISTS only",
			filter: FindingFilter{
				ServiceID: "service:api",
				Limit:     20,
			},
			want: []string{
				"WITH",
				"runtime_filter_repositories AS MATERIALIZED",
				"runtime_filter.filter_kind = 'service'",
				"runtime_workload_identity_matches AS MATERIALIZED (\n  SELECT CAST(NULL AS text)",
				"ORDER BY w.finding_id ASC",
			},
			wantNot: []string{
				"runtime_filter.filter_kind = 'workload'",
				"runtime_filter.filter_kind = 'environment'",
				"runtime_filter_digests",
				"CASE WHEN",
			},
			wantWhereHidden: true,
			wantArgs:        []any{readAt, "service:api", 20},
		},
		{
			name: "include_suppressed omits hidden suppression filter while keeping suppression_state predicate",
			filter: FindingFilter{
				RepositoryID:      "repository:r1",
				IncludeSuppressed: true,
				SuppressionState:  "accepted_risk",
				Limit:             10,
			},
			want: []string{
				"w.repository_id = $2",
				"= $3",
				"ORDER BY w.finding_id ASC",
			},
			wantNot: []string{
				"= '' OR",
				") NOT IN (" + supplyChainImpactHiddenSuppressionStatesSQL + ")",
			},
			wantWhereHidden: false,
			wantArgs:        []any{readAt, "repository:r1", "accepted_risk", 10},
		},
		{
			name: "include_suppressed without suppression_state leaves WHERE free of hidden exclusion",
			filter: FindingFilter{
				RepositoryID:      "repository:r1",
				IncludeSuppressed: true,
				Limit:             10,
			},
			want: []string{
				"w.repository_id = $2",
				"ORDER BY w.finding_id ASC",
			},
			wantNot: []string{
				"= '' OR",
				") NOT IN (" + supplyChainImpactHiddenSuppressionStatesSQL + ")",
			},
			wantWhereHidden: false,
			wantArgs:        []any{readAt, "repository:r1", 10},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := &recordingWinnersQueryer{}
			store := NewPostgresFindingStoreWithReadStore(rec, true)
			store.Now = func() time.Time { return readAt }

			_, _ = store.ListSupplyChainImpactFindings(context.Background(), tc.filter)
			if rec.lastQuery == "" {
				t.Fatal("ListSupplyChainImpactFindings issued no SQL query")
			}
			if len(rec.lastArgs) < 2 {
				t.Fatalf("args length = %d, want exec mode + bind args", len(rec.lastArgs))
			}
			mode, ok := rec.lastArgs[0].(pgx.QueryExecMode)
			if !ok || mode != pgx.QueryExecModeCacheDescribe {
				t.Fatalf("args[0] = %#v (%T), want pgx.QueryExecModeCacheDescribe", rec.lastArgs[0], rec.lastArgs[0])
			}
			boundArgs := rec.lastArgs[1:]
			assertEveryBoundArgReferenced(t, rec.lastQuery, len(boundArgs))
			assertOrderByHasNoCaseWhen(t, rec.lastQuery)

			if len(boundArgs) != len(tc.wantArgs) {
				t.Fatalf("bound arg count = %d (%#v), want %d (%#v)\nSQL:\n%s", len(boundArgs), boundArgs, len(tc.wantArgs), tc.wantArgs, rec.lastQuery)
			}
			for i := range tc.wantArgs {
				if boundArgs[i] != tc.wantArgs[i] {
					t.Fatalf("bound arg[%d] = %#v, want %#v\nSQL:\n%s", i, boundArgs[i], tc.wantArgs[i], rec.lastQuery)
				}
			}
			hasWhereHidden := strings.Contains(rec.lastQuery, "END NOT IN ("+supplyChainImpactHiddenSuppressionStatesSQL+")")
			if hasWhereHidden != tc.wantWhereHidden {
				t.Errorf("hasWhereHidden = %v, want %v\nSQL:\n%s", hasWhereHidden, tc.wantWhereHidden, rec.lastQuery)
			}
			for _, sub := range tc.want {
				if !strings.Contains(rec.lastQuery, sub) {
					t.Errorf("SQL missing %q\nSQL:\n%s", sub, rec.lastQuery)
				}
			}
			for _, banned := range tc.wantNot {
				if strings.Contains(rec.lastQuery, banned) {
					t.Errorf("SQL unexpectedly contains %q\nSQL:\n%s", banned, rec.lastQuery)
				}
			}
		})
	}
}

func TestBuildListFindingsFromWinnersQueryAllFiltersAndGrantedColumns(t *testing.T) {
	t.Parallel()

	// Exact granted columns on supply_chain_impact_canonical_winners from
	// eshu-api/internal/supplyread/grants.go (#12313).
	grantedWinnersColumns := map[string]bool{
		"advisory_id": true, "canonical_key": true, "cve_id": true,
		"detection_profile": true, "ecosystem": true, "finding_id": true,
		"image_ref": true, "impact_status": true, "match_reason": true,
		"observed_version": true, "owner_scope_id": true, "package_id": true,
		"payload": true, "priority_bucket": true, "priority_score": true,
		"repository_id": true, "severity_bucket": true, "source_confidence": true,
		"subject_digest": true, "suppression_expires_at": true,
		"suppression_state": true, "winner_fact_id": true, "winner_scope_id": true,
	}
	colRefRe := regexp.MustCompile(`\b(?:w|f)\.([a-z_]+)\b`)
	readAt := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		filter   FindingFilter
		wantSub  []string
		wantGone []string
	}{
		{
			name: "all equality and profile precise plus ecosystem fold and grants",
			filter: FindingFilter{
				CVEID: "CVE-2026-1", AdvisoryID: "GHSA-1", PackageID: "pkg:npm/a@1",
				RepositoryID: "repository:r1", SubjectDigest: "sha256:abc", ImageRef: "ghcr.io/a:1",
				Status: "affected_exact", Ecosystem: "NPM", Severity: "critical",
				DetectionProfile: ProfilePrecise, PriorityBucket: "high", MinPriorityScore: 50,
				AllowedRepositoryIDs: []string{"repository:r1"}, AllowedScopeIDs: []string{"scope:a"},
				Sort: "priority_score_desc", AfterFindingID: "finding:9", Limit: 25,
			},
			wantSub: []string{
				"w.cve_id =", "w.package_id =", "w.repository_id =", "w.subject_digest =",
				"w.impact_status =", "w.advisory_id =", "w.severity_bucket =", "w.priority_bucket =",
				"w.image_ref =", `COLLATE "C") COLLATE "default"`,
				"w.match_reason IN (", "w.priority_score >=",
				"w.repository_id = ANY(", "w.owner_scope_id = ANY(", "w.winner_scope_id = ANY(",
				"SELECT c.priority_score FROM filtered c WHERE c.finding_id =",
				"ORDER BY f.priority_score DESC, (f.payload->>'known_exploited' = 'true') DESC, f.finding_id ASC",
			},
			wantGone: []string{"= '' OR", "= 0 OR", "CASE WHEN", "runtime_filter_"},
		},
		{
			name: "comprehensive profile allows blank detection_profile",
			filter: FindingFilter{
				RepositoryID: "repository:r1", DetectionProfile: ProfileComprehensive, Limit: 10,
			},
			wantSub:  []string{"(w.detection_profile = $3 OR COALESCE(w.detection_profile, '') = '')"},
			wantGone: []string{"w.match_reason IN (", "CASE WHEN", "= '' OR"},
		},
		{
			name: "custom detection profile uses direct equality",
			filter: FindingFilter{
				RepositoryID: "repository:r1", DetectionProfile: "custom_profile", Limit: 10,
			},
			wantSub:  []string{"w.detection_profile = $3"},
			wantGone: []string{"COALESCE(w.detection_profile, '') = ''", "CASE WHEN"},
		},
		{
			name: "environment runtime enables k8s digest arm and stubs workload and service",
			filter: FindingFilter{
				Environment: "prod", Limit: 15,
			},
			wantSub: []string{
				"runtime_environment_matches AS MATERIALIZED",
				"runtime_kubernetes_environment_matches AS MATERIALIZED",
				"runtime_filter_digests AS MATERIALIZED",
				"runtime_service_matches AS MATERIALIZED (\n  SELECT CAST(NULL AS text)",
				"runtime_workload_identity_matches AS MATERIALIZED (\n  SELECT CAST(NULL AS text)",
				"runtime_filter.filter_kind = 'environment'",
				"runtime_digest_filter.filter_kind = 'environment'",
			},
			wantGone: []string{
				"runtime_filter.filter_kind = 'service'",
				"runtime_filter.filter_kind = 'workload'",
				"CASE WHEN",
			},
		},
		{
			name: "workload and service runtime together omit environment k8s CTEs",
			filter: FindingFilter{
				ServiceID: "service:api", WorkloadID: "workload:w1",
				AllowedRepositoryIDs: []string{"repository:r1"}, Limit: 15,
			},
			wantSub: []string{
				"runtime_service_matches AS MATERIALIZED",
				"runtime_workload_identity_matches AS MATERIALIZED",
				"runtime_filter.filter_kind = 'service'",
				"runtime_filter.filter_kind = 'workload'",
				"w.repository_id = ANY(",
			},
			wantGone: []string{
				"runtime_kubernetes_environment_matches",
				"runtime_filter_digests",
				"runtime_filter.filter_kind = 'environment'",
				"CASE WHEN",
			},
		},
		{
			name: "scope grants only without repository grants emits owner_scope fallback predicate",
			filter: FindingFilter{
				RepositoryID: "repository:r1", AllowedScopeIDs: []string{"scope:a"}, Limit: 10,
			},
			wantSub:  []string{"w.owner_scope_id = ANY($2::text[])", "w.winner_scope_id = ANY($2::text[])", "w.repository_id = $3"},
			wantGone: []string{"w.repository_id = ANY(", "COALESCE(cardinality("},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sqlText, args := BuildListFindingsFromWinnersQuery(tc.filter, readAt)
			assertEveryBoundArgReferenced(t, sqlText, len(args))
			assertOrderByHasNoCaseWhen(t, sqlText)

			// Verify only granted supply_chain_impact_canonical_winners columns are referenced.
			for _, match := range colRefRe.FindAllStringSubmatch(sqlText, -1) {
				col := match[1]
				if col == "effective_suppression_state" {
					continue // CTE projection alias
				}
				if !grantedWinnersColumns[col] {
					t.Errorf("query references ungranted winners column %q (not in eshu-api grants.go)\nSQL:\n%s", col, sqlText)
				}
			}
			for _, s := range tc.wantSub {
				if !strings.Contains(sqlText, s) {
					t.Errorf("SQL missing %q\nSQL:\n%s", s, sqlText)
				}
			}
			for _, s := range tc.wantGone {
				if strings.Contains(sqlText, s) {
					t.Errorf("SQL unexpectedly contains %q\nSQL:\n%s", s, sqlText)
				}
			}
		})
	}
}
