// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Live proof for issue #11460. It runs only against the disposable PostgreSQL
// named by ESHU_BACKFILL_BOUNDS_PROOF_DSN with
// ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1.
package backfill_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11460 disposable PostgreSQL 18 proof that the keyset-paged anchor load returns the whole matching corpus through bounded pages (EXPLAIN ANALYZE BUFFERS of both page shapes, loader mean/total), stamps the per-commit application_name on the wire, releases every snapshot before the next page, and lets a concurrent CREATE INDEX CONCURRENTLY build — the migration-354 shape — complete while the loader runs; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE ESHU_BACKFILL_BOUNDS_PROOF_DSN

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func backfillBoundsProofDSN(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_BACKFILL_BOUNDS_PROOF_DSN and ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1 to run the #11460 backfill-bounds proofs")
	}
	if os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE") != "1" {
		t.Fatal("ESHU_BACKFILL_BOUNDS_PROOF_DSN is set without ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1")
	}
	return dsn
}

// seedBoundsCorpus writes one 12,000-row matching scope and one 50-row
// non-matching scope, all stamped with one observed_at so the keyset cursor
// advances on fact_id alone.
func seedBoundsCorpus(t *testing.T, ctx context.Context, database *sql.DB) time.Time {
	t.Helper()
	at := time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC)
	for _, scope := range []struct{ id, repo, gen string }{
		{"git:scope-bounds-a", "repo-bounds-a", "gen-bounds-a"},
		{"git:scope-bounds-b", "repo-bounds-b", "gen-bounds-b"},
	} {
		if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'repository', 'git', $1, 'git', $2, $3, $3, 'active', $4)`,
			scope.id, scope.repo, at, scope.gen); err != nil {
			t.Fatalf("seed scope %s: %v", scope.id, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ($1, $2, 'snapshot', $3, $3, 'active')`,
			scope.gen, scope.id, at); err != nil {
			t.Fatalf("seed generation %s: %v", scope.gen, err)
		}
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'seed-fact-' || LPAD(g::text, 6, '0'), 'git:scope-bounds-a', 'gen-bounds-a', 'content',
       fact_domain_family('content'),
       'stable-' || g, 'git', 'src-' || g, $1, $1,
       jsonb_build_object('repo_id', 'repo-other',
                          'content_path', 'svc.tf',
                          'content_body', 'module "x" { source = "./payments-service" }')
FROM generate_series(1, 12000) g`, at); err != nil {
		t.Fatalf("seed matching facts: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'noise-fact-' || LPAD(g::text, 6, '0'), 'git:scope-bounds-b', 'gen-bounds-b', 'content',
       fact_domain_family('content'),
       'noise-stable-' || g, 'git', 'noise-src-' || g, $1, $1,
       jsonb_build_object('repo_id', 'repo-quiet',
                          'content_path', 'notes.txt',
                          'content', 'nothing relevant here')
FROM generate_series(1, 50) g`, at); err != nil {
		t.Fatalf("seed noise facts: %v", err)
	}
	return at
}

func boundsCatalog() []relationships.CatalogEntry {
	return []relationships.CatalogEntry{
		{RepoID: "repo-new", Aliases: []string{"repo-new", "payments-service"}},
		{RepoID: "repo-other", Aliases: []string{"repo-other", "other-service"}},
	}
}

// explainBoundsShape runs EXPLAIN (ANALYZE, BUFFERS) for one page shape and
// returns the plan text. The shape must carry the LIMIT into the plan; the
// buffer and timing lines are the evidence, logged by the caller.
func explainBoundsShape(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("explain page shape: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan line: %v", err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	return plan.String()
}

// TestBackfillBoundsLiveProof is the live half of the #11460 evidence: the
// paged shape against a real planner and heap, the loader's mean/total over
// the seeded corpus, the per-commit application_name on the wire, and a
// concurrent CREATE INDEX CONCURRENTLY build completing while the loader
// runs — the migration-354 wait-for-old-snapshots shape that stalled for
// 3h37m under the old unbounded read.
func TestBackfillBoundsLiveProof(t *testing.T) {
	dsn := backfillBoundsProofDSN(t)
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t, dsn, os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE"), 10*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		},
	)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	at := seedBoundsCorpus(t, ctx, database)
	// Production shape (issue #11470): the ingester wraps postgres.SQLDB in
	// *InstrumentedDB, and the page guards only hold on the provider leg. The
	// proof must run through that wrapper or it cannot catch a guard-skipping
	// regression in the wiring production actually uses.
	adapter := &postgres.InstrumentedDB{Inner: postgres.SQLDB{DB: database}, StoreName: "ingester"}

	likeTerms := []string{"%payments-service%", "%other-service%"}
	firstPlan := explainBoundsShape(t, ctx, database,
		backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery, likeTerms, 5000)
	if !strings.Contains(firstPlan, "Limit") {
		t.Fatalf("first-page plan carries no Limit:\n%s", firstPlan)
	}
	t.Logf("first-page plan:\n%s", firstPlan)

	cursorPlan := explainBoundsShape(t, ctx, database,
		backfill.ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery,
		likeTerms, at, "seed-fact-006000", 5000)
	if !strings.Contains(cursorPlan, "Limit") {
		t.Fatalf("cursor-page plan carries no Limit:\n%s", cursorPlan)
	}
	t.Logf("cursor-page plan:\n%s", cursorPlan)

	// Loader mean/total over three full passes, asserting the whole matching
	// corpus comes back exactly once with no noise row admitted.
	var total time.Duration
	for i := 0; i < 3; i++ {
		start := time.Now()
		loaded, stats, err := backfill.LoadAnchorScopedRelationshipFactsBudget(
			ctx, adapter, boundsCatalog(), boundsCatalog(), backfill.RelationshipFactLoadBudget{},
		)
		elapsed := time.Since(start)
		total += elapsed
		if err != nil {
			t.Fatalf("paged anchor load pass %d: %v", i, err)
		}
		if len(loaded) != 12000 {
			t.Fatalf("pass %d loaded %d facts, want 12000", i, len(loaded))
		}
		seen := make(map[string]struct{}, len(loaded))
		for _, envelope := range loaded {
			if !strings.HasPrefix(envelope.FactID, "seed-fact-") {
				t.Fatalf("pass %d admitted non-matching fact %q", i, envelope.FactID)
			}
			if _, dup := seen[envelope.FactID]; dup {
				t.Fatalf("pass %d loaded %q twice", i, envelope.FactID)
			}
			seen[envelope.FactID] = struct{}{}
		}
		t.Logf("pass %d: facts=%d rows=%d bytes=%d total_s=%.2f", i, len(loaded), stats.Rows, stats.Bytes, elapsed.Seconds())
	}
	t.Logf("loader mean_s=%.2f total_s=%.2f over 3 passes of 12000 facts", (total / 3).Seconds(), total.Seconds())

	// The per-commit application_name must reach the wire: sample
	// pg_stat_activity while the loader runs. SET LOCAL reverts at page
	// commit, so sampling after the load would see nothing by design.
	seenApp := make(map[string]struct{})
	probeStop := make(chan struct{})
	probeDone := make(chan error, 1)
	go func() {
		defer close(probeDone)
		for {
			select {
			case <-probeStop:
				probeDone <- nil
				return
			default:
			}
			if _, _, err := backfill.LoadAnchorScopedRelationshipFactsBudget(
				ctx, adapter, boundsCatalog(), boundsCatalog(), backfill.RelationshipFactLoadBudget{},
			); err != nil {
				probeDone <- err
				return
			}
		}
	}()
	probeDeadline := time.Now().Add(60 * time.Second)
	for {
		if _, ok := seenApp[backfill.BackfillApplicationNamePerCommit]; ok {
			break
		}
		if time.Now().After(probeDeadline) {
			break
		}
		rows, err := database.QueryContext(ctx,
			`SELECT DISTINCT application_name FROM pg_stat_activity WHERE application_name LIKE 'eshu-backfill%'`)
		if err != nil {
			t.Fatalf("sample pg_stat_activity: %v", err)
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				_ = rows.Close()
				t.Fatalf("scan application_name: %v", err)
			}
			seenApp[name] = struct{}{}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatalf("application_name rows: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(probeStop)
	if err := <-probeDone; err != nil {
		t.Fatalf("application_name probe load: %v", err)
	}
	if _, ok := seenApp[backfill.BackfillApplicationNamePerCommit]; !ok {
		t.Fatalf("per-commit application_name never observed on the wire, saw %v", seenApp)
	}
	t.Logf("application_names observed: %v", seenApp)
	var lingering int
	if err := database.QueryRowContext(ctx,
		`SELECT count(*) FROM pg_stat_activity WHERE application_name LIKE 'eshu-backfill%' AND state <> 'idle'`).Scan(&lingering); err != nil {
		t.Fatalf("count lingering backfill backends: %v", err)
	}
	if lingering != 0 {
		t.Fatalf("%d backfill backends still working after the loads returned", lingering)
	}

	// The migration-354 shape: a concurrent index build must complete while
	// the loader keeps running. Under the old unbounded read the build
	// waited for the loader's single old snapshot; with per-page short
	// transactions there is never an old snapshot to wait for.
	loaderStop := make(chan struct{})
	loaderDone := make(chan error, 1)
	go func() {
		defer close(loaderDone)
		for {
			select {
			case <-loaderStop:
				loaderDone <- nil
				return
			default:
			}
			if _, _, err := backfill.LoadAnchorScopedRelationshipFactsBudget(
				ctx, adapter, boundsCatalog(), boundsCatalog(), backfill.RelationshipFactLoadBudget{},
			); err != nil {
				loaderDone <- err
				return
			}
		}
	}()
	buildStart := time.Now()
	_, buildErr := database.ExecContext(ctx,
		`CREATE INDEX CONCURRENTLY IF NOT EXISTS bounds_proof_cic_idx ON fact_records ((payload->>'repo_id'))`)
	buildElapsed := time.Since(buildStart)
	close(loaderStop)
	if err := <-loaderDone; err != nil {
		t.Fatalf("loader failed during concurrent build: %v", err)
	}
	if buildErr != nil {
		t.Fatalf("concurrent index build failed while the loader ran: %v", buildErr)
	}
	t.Logf("concurrent CREATE INDEX CONCURRENTLY completed in %.2fs while the loader ran", buildElapsed.Seconds())
	if _, err := database.ExecContext(ctx, `DROP INDEX IF EXISTS bounds_proof_cic_idx`); err != nil {
		t.Fatalf("drop proof index: %v", err)
	}
}

var pkeyLoopsPattern = regexp.MustCompile(`Index Scan using fact_records(?:_[a-z0-9_]+)?_pkey[^\n]*loops=(\d+)`)

func assertFactRecordsPkeyLoopsBounded(t *testing.T, label, plan string, maxLoops int) int {
	t.Helper()
	matches := pkeyLoopsPattern.FindAllStringSubmatch(plan, -1)
	if len(matches) == 0 {
		t.Fatalf("%s did not probe fact_records*_pkey:\n%s", label, plan)
	}
	maxSeen := 0
	for _, m := range matches {
		loops, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("%s parse loops %q: %v", label, m[1], err)
		}
		if loops > maxSeen {
			maxSeen = loops
		}
	}
	if maxSeen > maxLoops {
		t.Fatalf("%s probed fact_records*_pkey %d times (want <= %d):\n%s", label, maxSeen, maxLoops, plan)
	}
	return maxSeen
}

func explainPreparedPlan(t *testing.T, ctx context.Context, conn *sql.Conn, name, query, mode, argTypes, execArgs string) string {
	t.Helper()
	stmtName := name + "_" + mode
	for _, stmt := range []string{"SET plan_cache_mode = " + mode, fmt.Sprintf("PREPARE %s (%s) AS %s", stmtName, argTypes, query)} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s (%s): %v", name, mode, err)
		}
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()
	rows, err := conn.QueryContext(ctx, fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s (%s)", stmtName, execArgs))
	if err != nil {
		t.Fatalf("explain %s (%s): %v", name, mode, err)
	}
	defer func() { _ = rows.Close() }()
	var out strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		out.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	return out.String()
}

// TestBackfillPartitionStreamParityAndExplainLiveProof is the live PG18 proof
// for #12941: verifies row parity across 60 scopes (6,000+ rows, overlapping
// um_* markers, tombstones, orphans, superseded generations), per-partition
// budget streaming vs fleet-wide cap, and EXPLAIN (ANALYZE, BUFFERS) under auto
// and force_generic_plan proving page 1 and page 20 probe fact_records*_pkey
// at most pageSize (100) times instead of all 6,000 rows.
func TestBackfillPartitionStreamParityAndExplainLiveProof(t *testing.T) {
	dsn := backfillBoundsProofDSN(t)
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t, dsn, os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE"), 10*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		},
	)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	for _, seedSQL := range []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT CASE WHEN s % 2 = 0 THEN 'git:scope_' ELSE 'git:scope-' END || LPAD(s::text, 3, '0'),
       'repository', 'git', 'src-' || s, 'git', 'repo-' || s, $1::timestamptz, $1::timestamptz, 'active', 'gen-' || LPAD(s::text, 3, '0')
FROM generate_series(1, 60) s`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-' || LPAD(s::text, 3, '0'), CASE WHEN s % 2 = 0 THEN 'git:scope_' ELSE 'git:scope-' END || LPAD(s::text, 3, '0'), 'snapshot', $1::timestamptz, $1::timestamptz, 'active' FROM generate_series(1, 60) s
UNION ALL
SELECT 'gen-old-' || LPAD(s::text, 3, '0'), CASE WHEN s % 2 = 0 THEN 'git:scope_' ELSE 'git:scope-' END || LPAD(s::text, 3, '0'), 'snapshot', $1::timestamptz - INTERVAL '1 hour', $1::timestamptz - INTERVAL '1 hour', 'superseded' FROM generate_series(1, 5) s`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'anc-' || LPAD(s::text, 3, '0') || '-' || LPAD(k::text, 4, '0'), CASE WHEN s % 2 = 0 THEN 'git:scope_' ELSE 'git:scope-' END || LPAD(s::text, 3, '0'), 'gen-' || LPAD(s::text, 3, '0'),
       'content', fact_domain_family('content'), 'st-anc-' || s || '-' || k, 'git', 'sf-anc-' || s || '-' || k, $1::timestamptz + (k || ' milliseconds')::interval, $1::timestamptz, (s = 1 AND k > 95),
       CASE WHEN k = 1 THEN jsonb_build_object('repo_id','repo-'||s,'content_path','app.yaml','content','kind: Application shared-platform')
            ELSE jsonb_build_object('repo_id','repo-'||s,'content_path','ci.yaml','content','uses: acme/shared-platform@main') END
FROM generate_series(1, 60) s, generate_series(1, 100) k
UNION ALL
SELECT 'um-' || LPAD(s::text, 3, '0') || '-' || LPAD(k::text, 2, '0'), CASE WHEN s % 2 = 0 THEN 'git:scope_' ELSE 'git:scope-' END || LPAD(s::text, 3, '0'), 'gen-' || LPAD(s::text, 3, '0'),
       'content', fact_domain_family('content'), 'st-um-' || s || '-' || k, 'git', 'sf-um-' || s || '-' || k, $1::timestamptz + (k || ' seconds')::interval, $1::timestamptz, FALSE,
       jsonb_build_object('repo_id','repo-'||s,'content_path','argocd.yaml','content','kind: Application')
FROM generate_series(1, 60) s, generate_series(1, 4) k
UNION ALL
SELECT 'old-' || LPAD(s::text, 3, '0') || '-' || LPAD(k::text, 2, '0'), CASE WHEN s % 2 = 0 THEN 'git:scope_' ELSE 'git:scope-' END || LPAD(s::text, 3, '0'), 'gen-old-' || LPAD(s::text, 3, '0'),
       'content', fact_domain_family('content'), 'st-old-' || s || '-' || k, 'git', 'sf-old-' || s || '-' || k, $1::timestamptz - INTERVAL '1 hour', $1::timestamptz - INTERVAL '1 hour', FALSE,
       jsonb_build_object('repo_id','repo-'||s,'content_path','old.yaml','content','shared-platform')
FROM generate_series(1, 5) s, generate_series(1, 10) k`,
		`INSERT INTO relationship_reference_candidate_keys (fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version, um_kind_application, reference_tokens)
SELECT f.fact_id, f.scope_id, f.generation_id, COALESCE(f.payload->>'repo_id',''), '|shared-platform|', 3,
       (f.fact_id LIKE 'um-%' OR f.fact_id LIKE '%-0001'),
       CASE WHEN f.fact_id LIKE 'um-%' THEN '{}'::text[] ELSE ARRAY['shared-platform']::text[] END
FROM fact_records f
UNION ALL
SELECT 'orphan-' || LPAD(o::text, 3, '0'), 'git:scope-001', 'gen-001', 'repo-1', '|shared-platform|', 3, TRUE, ARRAY['shared-platform']::text[]
FROM generate_series(1, 10) o WHERE $1::timestamptz IS NOT NULL
UNION ALL
SELECT 'bg-' || LPAD(b::text, 5, '0'), 'git:scope-001', 'gen-001', 'repo-1', '|unrelated-' || (b % 500) || '|', 3, FALSE, ARRAY['unrelated-' || (b % 500)]::text[]
FROM generate_series(1, 25000) b WHERE $1::timestamptz IS NOT NULL`,
	} {
		if _, err := database.ExecContext(ctx, seedSQL, at); err != nil {
			t.Fatalf("seed corpus: %v", err)
		}
	}
	adapter := &postgres.InstrumentedDB{Inner: postgres.SQLDB{DB: database}, StoreName: "reducer"}
	if err := backfill.MarkRelationshipReferenceCandidateKeysReady(ctx, adapter); err != nil {
		t.Fatalf("mark v3 ready: %v", err)
	}
	if _, err := database.ExecContext(ctx, `VACUUM ANALYZE fact_records, relationship_reference_candidate_keys, ingestion_scopes, scope_generations`); err != nil {
		t.Fatalf("vacuum analyze: %v", err)
	}

	catalog := []relationships.CatalogEntry{{RepoID: "repo-shared", Aliases: []string{"repo-shared", "shared-platform"}}}
	bufStart := time.Now()
	wantEnvs, wantStats, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(ctx, adapter, catalog, catalog, backfill.RelationshipFactLoadBudget{}, 500)
	bufDur := time.Since(bufStart)
	if err != nil || len(wantEnvs) != 6235 {
		t.Fatalf("reference load got (%d, %v), want (6235, nil)", len(wantEnvs), err)
	}
	perPartBudget := backfill.RelationshipFactLoadBudget{MaxBytes: wantStats.Bytes / 10}
	if _, _, bufErr := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(ctx, adapter, catalog, catalog, perPartBudget, 500); !errors.Is(bufErr, backfill.ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("buffered control err = %v, want ErrRelationshipFactLoadBudgetExceeded", bufErr)
	}

	var gotParts []backfill.ScopeGenerationPartition
	var gotEnvs []facts.Envelope
	maxPartRows, seenParts := 0, make(map[backfill.ScopeGenerationPartition]struct{})
	streamStart := time.Now()
	gotStats, err := backfill.StreamAnchorScopedRelationshipFactsByPartitionPaged(ctx, adapter, catalog, perPartBudget, 100,
		func(_ context.Context, part backfill.ScopeGenerationPartition, group []facts.Envelope) error {
			if _, dup := seenParts[part]; dup {
				t.Fatalf("partition %+v delivered more than once", part)
			}
			seenParts[part] = struct{}{}
			maxPartRows = max(maxPartRows, len(group))
			gotParts, gotEnvs = append(gotParts, part), append(gotEnvs, group...)
			return nil
		})
	streamDur := time.Since(streamStart)
	if err != nil || len(gotParts) != 60 || gotStats != wantStats {
		t.Fatalf("stream got (parts=%d, stats=%+v, err=%v), want (60, %+v, nil)", len(gotParts), gotStats, err, wantStats)
	}
	t.Logf("60-scope corpus comparison: buffered_unbounded=%s (held_rows=%d held_bytes=%d) buffered_at_budget(%dB)=ErrRelationshipFactLoadBudgetExceeded streaming_at_budget=%s (parts=%d max_part_rows=%d total_rows=%d total_bytes=%d)", bufDur.Round(time.Millisecond), len(wantEnvs), wantStats.Bytes, perPartBudget.MaxBytes, streamDur.Round(time.Millisecond), len(gotParts), maxPartRows, gotStats.Rows, gotStats.Bytes)
	for i := 1; i < len(gotParts); i++ {
		if gotParts[i-1].ScopeID >= gotParts[i].ScopeID {
			t.Fatalf("partitions out of COLLATE C order: %q >= %q", gotParts[i-1].ScopeID, gotParts[i].ScopeID)
		}
	}
	sort.Slice(gotEnvs, func(i, j int) bool {
		if !gotEnvs[i].ObservedAt.Equal(gotEnvs[j].ObservedAt) {
			return gotEnvs[i].ObservedAt.Before(gotEnvs[j].ObservedAt)
		}
		return gotEnvs[i].FactID < gotEnvs[j].FactID
	})
	if !reflect.DeepEqual(gotEnvs, wantEnvs) {
		t.Fatalf("streaming vs buffered parity mismatch: got=%d want=%d", len(gotEnvs), len(wantEnvs))
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open explain conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	tokenArg := "ARRAY['shared-platform']::text[]"
	for _, mode := range []string{"auto", "force_generic_plan"} {
		qaFirst := explainPreparedPlan(t, ctx, conn, "qa_p_first", backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionFirstPageQuery, mode, "int", "100")
		qaCursor := explainPreparedPlan(t, ctx, conn, "qa_p_cursor", backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionCursorPageQuery, mode, "text, text, text, int", "'git:scope-025', 'gen-025', 'um-025-02', 100")
		qbFirst := explainPreparedPlan(t, ctx, conn, "qb_p_first", backfill.ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionFirstPageQuery, mode, "text[], int", tokenArg+", 100")
		qbCursor := explainPreparedPlan(t, ctx, conn, "qb_p_cursor", backfill.ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionCursorPageQuery, mode, "text[], text, text, text, int", tokenArg+", 'git:scope-039', 'gen-039', 'anc-039-0050', 100")
		for label, plan := range map[string]string{"qa_first": qaFirst, "qa_cursor": qaCursor} {
			if !strings.Contains(plan, "relationship_reference_candidate_keys_unconditional_markers_idx") {
				t.Fatalf("%s (%s) missing _unconditional_markers_idx:\n%s", label, mode, plan)
			}
			loops := assertFactRecordsPkeyLoopsBounded(t, label+"("+mode+")", plan, 100)
			t.Logf("%s (%s) fact_records*_pkey max loops=%d:\n%s", label, mode, loops, plan)
		}
		for label, plan := range map[string]string{"qb_first": qbFirst, "qb_cursor": qbCursor} {
			if !strings.Contains(plan, "relationship_reference_candidate_keys_tokens_gin_idx") {
				t.Fatalf("%s (%s) missing _tokens_gin_idx:\n%s", label, mode, plan)
			}
			loops := assertFactRecordsPkeyLoopsBounded(t, label+"("+mode+")", plan, 100)
			t.Logf("%s (%s) fact_records*_pkey max loops=%d:\n%s", label, mode, loops, plan)
		}
	}
	oldPlan := explainPreparedPlan(t, ctx, conn, "qb_old_cursor", backfill.ListKeyedCatalogAnchorRelationshipFactRecordsCursorPageQuery, "auto", "text[], timestamptz, text, int", tokenArg+", '2026-12-01T00:00:00.050Z'::timestamptz, 'anc-020-0050', 100")
	t.Logf("OLD Query B cursor page (unbounded CTE before fact_records probe):\n%s", oldPlan)
}
