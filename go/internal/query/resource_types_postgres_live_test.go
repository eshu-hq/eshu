// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	cloudcatalog "github.com/eshu-hq/eshu/go/internal/query/cloud/catalog"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// Live Postgres proof for #12360: the triple-grouped resource-type summary,
// the service_kind summary dimension, and the include_catalog merge-then-page
// contract against a disposable PostgreSQL 18 schema. The proof walks every
// (stamped, originStamped) combination the marker gate can select — legacy,
// stamped-only, and fully stamped — across every management_origin filter,
// and pins the owner scan to an index with EXPLAIN (ANALYZE, BUFFERS).
//
//	ESHU_POSTGRES_DSN="postgresql://eshu:change-me@127.0.0.1:56432/eshu?sslmode=disable" ESHU_POSTGRES_DISPOSABLE=1
//	go test ./internal/query -run 'TestCloudResourceTypesLivePostgres' -count=1 -v

// seedCloudResourceTypesLiveCorpus reuses the shared list corpus, then stamps
// service_kind plus a mix of catalog-listed and synthetic resource types so
// the merge can prove supported=true/false and zero-count rows. Management
// origin is assigned by uid modulo four (declared, applied, observed, unset)
// so every origin filter has a deterministic 5,000-row oracle.
func seedCloudResourceTypesLiveCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	seedCloudResourceListLiveCorpus(t, ctx, db)
	// The shared corpus TEMP fact_records predates the columns the shipped
	// liveness and origin joins predicate on; backfill them session-locally.
	for _, statement := range []string{
		`ALTER TABLE fact_records ADD COLUMN IF NOT EXISTS domain_family text NOT NULL DEFAULT 'cloud_infra'`,
		`ALTER TABLE fact_records ADD COLUMN IF NOT EXISTS fact_kind text NOT NULL DEFAULT 'aws_resource'`,
		`ALTER TABLE fact_records ADD COLUMN IF NOT EXISTS observed_at timestamptz NOT NULL DEFAULT now()`,
		// The origin laterals probe fact_records by kind/family per owner
		// row; without this index each probe is a full TEMP seq scan.
		`CREATE INDEX IF NOT EXISTS fact_records_kind_family_idx ON fact_records (fact_kind, domain_family)`,
		`ANALYZE fact_records`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("backfill fact_records column: %v", err)
		}
	}
	for i, statement := range []string{
		`UPDATE graph_node_owner SET winning_row = winning_row || '{"service_kind":"ec2","collector_kind":"aws"}'
		  WHERE substr(uid, 5)::int % 2 = 1`,
		`UPDATE graph_node_owner SET winning_row = winning_row || '{"service_kind":"s3","collector_kind":"aws"}'
		  WHERE substr(uid, 5)::int % 2 = 0`,
		`UPDATE graph_node_owner SET winning_row = winning_row ||
		  '{"collector_kind":"aws_cloud","resource_type":"aws_ec2_instance"}'
		  WHERE substr(uid, 5)::int % 20 = 1 AND substr(uid, 5)::int % 2 = 1 AND uid <> 'uid-000001'`,
		`UPDATE graph_node_owner SET winning_row = winning_row ||
		  '{"collector_kind":"cloudflare","service_kind":"dns","resource_type":"cloudflare_zone"}'
		  WHERE uid = 'uid-000001'`,
		`UPDATE graph_node_owner SET winning_row = winning_row || '{"management_origin":"declared"}'
		  WHERE substr(uid, 5)::int % 4 = 1`,
		`UPDATE graph_node_owner SET winning_row = winning_row || '{"management_origin":"applied"}'
		  WHERE substr(uid, 5)::int % 4 = 2`,
		`UPDATE graph_node_owner SET winning_row = winning_row || '{"management_origin":"observed"}'
		  WHERE substr(uid, 5)::int % 4 = 3`,
		`ANALYZE graph_node_owner`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("seed update %d: %v", i, err)
		}
	}
}

// stampCloudResourceTypesLiveOwners writes the #12438 winning_row liveness
// stamps from each owner's winning fact, mirroring the production stamp
// shape, so the stamped summary path can serve the corpus once the marker
// is recorded.
func stampCloudResourceTypesLiveOwners(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
UPDATE graph_node_owner AS owner
SET winning_row = owner.winning_row || jsonb_build_object(
  'scope_id', fact.scope_id,
  'generation_id', fact.generation_id,
  'source_is_tombstone', false,
  'source_payload_appsync_key', false)
FROM fact_records AS fact
WHERE fact.fact_id = owner.winning_row->>'source_fact_id'`); err != nil {
		t.Fatalf("stamp owners: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE graph_node_owner`); err != nil {
		t.Fatalf("analyze stamped owners: %v", err)
	}
}

// oracleCloudResourceTypes12360 mirrors seedCloudResourceTypesLiveCorpus in
// Go: the expected (provider, service_kind, resource_type) -> count map for
// the seeded 1..20000 uid range.
func oracleCloudResourceTypes12360() map[cloudResourceTypeKey]int64 {
	out := map[cloudResourceTypeKey]int64{}
	add := func(provider, serviceKind, resourceType string) {
		out[cloudResourceTypeKey{Provider: provider, ServiceKind: serviceKind, ResourceType: resourceType}]++
	}
	for value := 1; value <= 20000; value++ {
		if value == 1 {
			add("cloudflare", "dns", "cloudflare_zone")
			continue
		}
		if value%2 == 1 {
			if value%20 == 1 {
				add("aws", "ec2", "aws_ec2_instance")
			} else {
				add("aws", "ec2", fmt.Sprintf("type-%02d", value%20))
			}
		} else {
			add("aws", "s3", fmt.Sprintf("type-%02d", value%20))
		}
	}
	return out
}

// TestCloudResourceTypesLivePostgres proves the triple-grouped summary, the
// service_kind summary dimension, and merge-then-page include_catalog
// correctness against live Postgres across every stamped-path combination
// and management_origin filter, plus an index-backed EXPLAIN plan.
func TestCloudResourceTypesLivePostgres(t *testing.T) {
	// Fresh disposable database with the migrated schema (empty backfill
	// state selects the legacy liveness leg). Requires ESHU_POSTGRES_DISPOSABLE=1.
	db, ctx := openCloudResourceDisposableQueryLiveDB(t)
	// The shared corpus is TEMP tables, which are session-local; pin the
	// pool to one connection so every statement lands on the seeded session.
	db.SetMaxOpenConns(1)

	seedCloudResourceTypesLiveCorpus(t, ctx, db)
	store := NewPostgresCloudResourceListStore(db)
	oracle := oracleCloudResourceTypes12360()

	assertPaths := func(t *testing.T, wantStamped, wantOriginStamped bool) {
		t.Helper()
		stamped, originStamped, err := store.cloudResourceStampedPaths(ctx)
		if err != nil {
			t.Fatalf("stamp paths: %v", err)
		}
		if stamped != wantStamped || originStamped != wantOriginStamped {
			t.Fatalf("stamp paths = (%v, %v), want (%v, %v)", stamped, originStamped, wantStamped, wantOriginStamped)
		}
	}
	assertOriginTotals := func(t *testing.T, phase string) {
		t.Helper()
		for _, origin := range []string{"", "declared", "applied", "observed"} {
			summary, err := store.SummarizeCloudResourceTypes(ctx, CloudResourceTypeSummaryFilter{
				AllScopes:        true,
				ManagementOrigin: origin,
			})
			if err != nil {
				t.Fatalf("%s SummarizeCloudResourceTypes origin %q: %v", phase, origin, err)
			}
			want := int64(20000)
			if origin != "" {
				want = 5000
			}
			if summary.Total != want {
				t.Errorf("%s origin %q total = %d, want %d", phase, origin, summary.Total, want)
			}
			var grouped int64
			for _, group := range summary.Groups {
				grouped += group.Count
			}
			if grouped != summary.Total {
				t.Errorf("%s origin %q grouped sum = %d, want summary total %d", phase, origin, grouped, summary.Total)
			}
		}
	}
	// Scoped grant proof for the triple-grouped summary: scope:allowed owns
	// exactly the odd uids (10,000 rows). Origin is assigned by uid modulo
	// four, so the allowed grant sees declared (1 mod 4) and observed
	// (3 mod 4) at 5,000 each and applied (2 mod 4, denied scope) at zero.
	assertScopedOriginTotals := func(t *testing.T, phase string) {
		t.Helper()
		wantByOrigin := map[string]int64{"": 10000, "declared": 5000, "applied": 0, "observed": 5000}
		for _, origin := range []string{"", "declared", "applied", "observed"} {
			summary, err := store.SummarizeCloudResourceTypes(ctx, CloudResourceTypeSummaryFilter{
				AllScopes:            false,
				AllowedRepositoryIDs: []string{"repository:allowed"},
				AllowedScopeIDs:      []string{"scope:allowed"},
				ManagementOrigin:     origin,
			})
			if err != nil {
				t.Fatalf("%s scoped SummarizeCloudResourceTypes origin %q: %v", phase, origin, err)
			}
			if summary.Total != wantByOrigin[origin] {
				t.Errorf("%s scoped origin %q total = %d, want %d", phase, origin, summary.Total, wantByOrigin[origin])
			}
			var grouped int64
			for _, group := range summary.Groups {
				grouped += group.Count
				// Even uids belong to scope:denied and seed as s3; no
				// denied-scope group may leak into the scoped summary.
				if group.ServiceKind == "s3" {
					t.Errorf("%s scoped origin %q leaked denied-scope s3 group %+v", phase, origin, group)
				}
			}
			if grouped != summary.Total {
				t.Errorf("%s scoped origin %q grouped sum = %d, want summary total %d", phase, origin, grouped, summary.Total)
			}
		}
	}

	t.Run("legacy triple groups match oracle", func(t *testing.T) {
		assertPaths(t, false, false)
		summary, err := store.SummarizeCloudResourceTypes(ctx, CloudResourceTypeSummaryFilter{AllScopes: true})
		if err != nil {
			t.Fatalf("SummarizeCloudResourceTypes: %v", err)
		}
		if len(summary.Groups) != len(oracle) {
			t.Fatalf("groups = %d, want oracle %d", len(summary.Groups), len(oracle))
		}
		var total int64
		for _, group := range summary.Groups {
			want, ok := oracle[cloudResourceTypeKey{Provider: group.Provider, ServiceKind: group.ServiceKind, ResourceType: group.ResourceType}]
			if !ok {
				t.Errorf("unexpected group %+v", group)
				continue
			}
			if group.Count != want {
				t.Errorf("group %+v count = %d, want %d", group, group.Count, want)
			}
			total += group.Count
		}
		if total != 20000 {
			t.Errorf("total = %d, want 20000", total)
		}
		if summary.Total != 20000 {
			t.Errorf("summary total = %d, want 20000", summary.Total)
		}
		assertOriginTotals(t, "legacy")
		assertScopedOriginTotals(t, "legacy")
	})

	t.Run("service_kind summary matches oracle", func(t *testing.T) {
		summary, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
			GroupBy:   "service_kind",
			AllScopes: true,
			Limit:     100,
		})
		if err != nil {
			t.Fatalf("SummarizeCloudResources: %v", err)
		}
		want := map[string]int64{}
		for key, count := range oracle {
			want[key.ServiceKind] += count
		}
		if len(summary.Groups) != len(want) {
			t.Fatalf("service groups = %d, want %d (%v)", len(summary.Groups), len(want), summary.Groups)
		}
		for _, group := range summary.Groups {
			if group.Count != want[group.Key] {
				t.Errorf("service %q count = %d, want %d", group.Key, group.Count, want[group.Key])
			}
		}
	})

	t.Run("include_catalog merges then pages", func(t *testing.T) {
		full, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
			GroupBy:   "service_kind",
			AllScopes: true,
			Limit:     cloudResourceTypeSummaryMaxGroups + 1,
		})
		if err != nil {
			t.Fatalf("full summary: %v", err)
		}
		if full.Truncated {
			t.Fatal("corpus unexpectedly hit the internal cap; widen the cap before trusting total_groups")
		}
		merged := mergeCatalogIntoSummaryGroups(full.Groups, "service_kind", "", "", "")
		observedServices := map[string]bool{}
		for _, group := range full.Groups {
			observedServices[group.Key] = true
		}
		wantTotal := len(observedServices)
		for _, entry := range cloudcatalog.AllEntries() {
			if !observedServices[entry.ServiceKind] {
				observedServices[entry.ServiceKind] = true
				wantTotal++
			}
		}
		if len(merged) != wantTotal {
			t.Fatalf("merged groups = %d, want %d (observed + catalog zeros)", len(merged), wantTotal)
		}
		const limit = 1
		offset := len(full.Groups)
		paged := merged[offset:]
		if len(paged) > limit {
			paged = paged[:limit]
		}
		if len(paged) != 1 || paged[0].Count != 0 {
			t.Fatalf("first zero page = %+v, want one catalog zero-count row", paged)
		}
	})

	t.Run("scoped totals unchanged", func(t *testing.T) {
		scoped := CloudResourceSummaryFilter{
			GroupBy:              "service_kind",
			AllScopes:            false,
			AllowedRepositoryIDs: []string{"repository:allowed"},
			AllowedScopeIDs:      []string{"scope:allowed"},
			Limit:                100,
		}
		plain, err := store.SummarizeCloudResources(ctx, scoped)
		if err != nil {
			t.Fatalf("scoped summary: %v", err)
		}
		if plain.Total != 10000 {
			t.Errorf("scoped total = %d, want 10000 (odd/allowed rows)", plain.Total)
		}
		merged := mergeCatalogIntoSummaryGroups(plain.Groups, "service_kind", "", "", "")
		var mergedTotal int64
		for _, group := range merged {
			mergedTotal += group.Count
		}
		if mergedTotal != plain.Total {
			t.Errorf("merged total = %d, want scoped total %d (zeros add nothing)", mergedTotal, plain.Total)
		}
	})

	t.Run("explain service_kind grouping is index-backed", func(t *testing.T) {
		assertPaths(t, false, false)
		filter := CloudResourceTypeSummaryFilter{AllScopes: true, Provider: "aws", ServiceKind: "ec2"}
		query, args := buildCloudResourceTypeSummaryQuery(filter, false, false)
		plan := explainCloudResourceTypesLive(t, ctx, db, query, args)
		t.Logf("service_kind grouping plan (stamped=false originStamped=false):\n%s", plan)
		assertCloudResourceTypesIndexPlan(t, plan)
	})

	markComplete := func(key string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO graph_node_owner_backfill_state (backfill_key, completed_at)
VALUES ($1, now()) ON CONFLICT (backfill_key) DO NOTHING`, key); err != nil {
			t.Fatalf("record backfill marker %q: %v", key, err)
		}
	}

	t.Run("stamped path matches legacy totals", func(t *testing.T) {
		stampCloudResourceTypesLiveOwners(t, ctx, db)
		markComplete(ownerstore.CloudResourceStampBackfillKey)
		assertPaths(t, true, false)
		assertOriginTotals(t, "stamped")
		assertScopedOriginTotals(t, "stamped")

		filter := CloudResourceTypeSummaryFilter{AllScopes: true, Provider: "aws", ServiceKind: "ec2"}
		query, args := buildCloudResourceTypeSummaryQuery(filter, true, false)
		plan := explainCloudResourceTypesLive(t, ctx, db, query, args)
		t.Logf("service_kind grouping plan (stamped=true originStamped=false):\n%s", plan)
		assertCloudResourceTypesIndexPlan(t, plan)
	})

	t.Run("fully stamped path matches legacy totals", func(t *testing.T) {
		markComplete(ownerstore.CloudResourceOriginInputsKey)
		assertPaths(t, true, true)
		assertOriginTotals(t, "fully stamped")
		assertScopedOriginTotals(t, "fully stamped")
	})

	t.Run("include_catalog before/after perf on 20000-owner corpus", func(t *testing.T) {
		// Compare include_catalog=false (page LIMIT 51) vs include_catalog=true
		// (full observed fetch LIMIT 10001 + ~499 catalog merge + Go sort) on the
		// exact same 20,000-owner fully-stamped Postgres corpus.
		const (
			iters      = 15
			stopBudget = 250 * time.Millisecond
		)
		baseFilter := CloudResourceSummaryFilter{GroupBy: "resource_type", AllScopes: true, Limit: 50}
		fullFilter := CloudResourceSummaryFilter{GroupBy: "resource_type", AllScopes: true, Limit: cloudResourceTypeSummaryMaxGroups + 1}
		baseSQL, baseArgs := buildCloudResourceSummaryOriginStampedQueryWithMatches(baseFilter, cloudResourceFactMatches{})
		fullSQL, fullArgs := buildCloudResourceSummaryOriginStampedQueryWithMatches(fullFilter, cloudResourceFactMatches{})
		basePlan := explainCloudResourceTypesLive(t, ctx, db, baseSQL, baseArgs)
		fullPlan := explainCloudResourceTypesLive(t, ctx, db, fullSQL, fullArgs)
		assertCloudResourceTypesIndexPlan(t, basePlan)
		assertCloudResourceTypesIndexPlan(t, fullPlan)
		t.Logf("EXPLAIN include_catalog=false (LIMIT 51):\n%s", basePlan)
		t.Logf("EXPLAIN include_catalog=true (LIMIT %d):\n%s", cloudResourceTypeSummaryMaxGroups+1, fullPlan)

		handler := &InfraHandler{CloudResources: store}
		mux := http.NewServeMux()
		handler.Mount(mux)
		measure := func(path string) (p50, p95 time.Duration, groupCount int) {
			samples := make([]time.Duration, 0, iters)
			for i := 0; i < iters; i++ {
				start := time.Now()
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
				dur := time.Since(start)
				if w.Code != http.StatusOK {
					t.Fatalf("GET %s status=%d body=%s", path, w.Code, w.Body.String())
				}
				if i == 0 {
					body := decodeCloudBody(t, w)
					groups, _ := body["groups"].([]any)
					groupCount = len(groups)
				}
				samples = append(samples, dur)
			}
			sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
			return samples[len(samples)/2], samples[(len(samples)*95)/100], groupCount
		}

		baseP50, baseP95, baseGroups := measure("/api/v0/cloud/resources/summary?group_by=resource_type&limit=50&include_catalog=false")
		catP50, catP95, catGroups := measure("/api/v0/cloud/resources/summary?group_by=resource_type&limit=50&include_catalog=true")
		t.Logf("PERF 20000-owner corpus (iters=%d): include_catalog=false groups=%d p50=%s p95=%s | include_catalog=true groups=%d p50=%s p95=%s (budget p95<=%s)",
			iters, baseGroups, baseP50.Round(time.Microsecond), baseP95.Round(time.Microsecond),
			catGroups, catP50.Round(time.Microsecond), catP95.Round(time.Microsecond), stopBudget)
		if catP95 > stopBudget {
			t.Fatalf("include_catalog=true p95=%s exceeded stop budget %s", catP95, stopBudget)
		}
	})
}

// explainCloudResourceTypesLive runs EXPLAIN (ANALYZE, BUFFERS) with
// sequential scans discouraged on the seeded session, mirroring the sibling
// stamped-scale plan proofs that pin planner choices on disposable corpora.
func explainCloudResourceTypesLive(t *testing.T, ctx context.Context, db *sql.DB, query string, args []any) string {
	t.Helper()
	if _, err := db.ExecContext(ctx, `SET enable_seqscan = off`); err != nil {
		t.Fatalf("disable seqscan: %v", err)
	}
	defer func() {
		if _, err := db.ExecContext(ctx, `SET enable_seqscan = on`); err != nil {
			t.Fatalf("restore seqscan: %v", err)
		}
	}()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN (ANALYZE, BUFFERS): %v", err)
	}
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read plan: %v", err)
	}
	return plan.String()
}

// assertCloudResourceTypesIndexPlan requires an index-backed owner scan and
// forbids a sequential scan of graph_node_owner.
func assertCloudResourceTypesIndexPlan(t *testing.T, plan string) {
	t.Helper()
	if strings.Contains(plan, "Seq Scan on graph_node_owner") {
		t.Errorf("plan sequentially scans graph_node_owner:\n%s", plan)
	}
	indexBacked := false
	for _, line := range strings.Split(plan, "\n") {
		if !strings.Contains(line, "graph_node_owner") {
			continue
		}
		if strings.Contains(line, "Index Scan") || strings.Contains(line, "Index Only Scan") || strings.Contains(line, "Bitmap Index Scan") || strings.Contains(line, "Bitmap Heap Scan") {
			indexBacked = true
		}
	}
	if !indexBacked {
		t.Errorf("plan has no Index Scan/Bitmap Index Scan on graph_node_owner:\n%s", plan)
	}
}
