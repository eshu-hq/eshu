// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill_test

import (
	"context"
	"database/sql"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// partitionStreamCorpusSQL seeds the #12941 60-scope corpus: 60 active
// repository scopes (half named with '_' and half with '-' so COLLATE "C"
// ordering differs from a locale collation), 100 anchor facts and 4 um_*
// marker facts per scope, tombstones in scope 1, 5 superseded generations,
// 10 sidecar orphans, and 25,000 unrelated background sidecar rows. Every
// statement takes the corpus timestamp as $1.
var partitionStreamCorpusSQL = []string{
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
}

// noiseScopeCorpusSQL adds 400 relationship-eligible scopes whose sidecar rows
// match neither the um_* markers nor the shared-platform token, so a key scan
// that resolves active generations for every ingestion_scopes row (instead of
// only the matched scopes) shows up as scope_generations probe loops > 60.
var noiseScopeCorpusSQL = []string{
	`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'git:noise-' || LPAD(n::text, 4, '0'), 'repository', 'git', 'noise-src-' || n, 'git', 'noise-repo-' || n, $1::timestamptz, $1::timestamptz, 'active', 'noise-gen-' || LPAD(n::text, 4, '0')
FROM generate_series(1, 400) n`,
	`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'noise-gen-' || LPAD(n::text, 4, '0'), 'git:noise-' || LPAD(n::text, 4, '0'), 'snapshot', $1::timestamptz, $1::timestamptz, 'active'
FROM generate_series(1, 400) n`,
	`INSERT INTO relationship_reference_candidate_keys (fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version, um_kind_application, reference_tokens)
SELECT 'noise-' || LPAD(n::text, 4, '0') || '-' || LPAD(k::text, 2, '0'), 'git:noise-' || LPAD(n::text, 4, '0'), 'noise-gen-' || LPAD(n::text, 4, '0'), 'noise-repo-' || n,
       '|noise-' || n || '|', 3, FALSE, ARRAY['noise-' || n]::text[]
FROM generate_series(1, 400) n, generate_series(1, 10) k WHERE $1::timestamptz IS NOT NULL`,
}

// seedPartitionStreamCorpus seeds the 60-scope corpus (plus the noise scopes
// when withNoise is set), stamps the v3 sidecar marker, and refreshes planner
// statistics so the EXPLAIN shapes reflect a settled table.
func seedPartitionStreamCorpus(t *testing.T, ctx context.Context, database *sql.DB, withNoise bool) {
	t.Helper()
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	statements := partitionStreamCorpusSQL
	if withNoise {
		statements = append(append([]string(nil), partitionStreamCorpusSQL...), noiseScopeCorpusSQL...)
	}
	for _, seedSQL := range statements {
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
}

// queryCountingDB wraps the production InstrumentedDB and counts every
// statement by exact text. It forwards OpenBackfillPageConn, so the bounded
// page runner still takes the dedicated-connection leg with its SET LOCAL
// guards; a plain Queryer wrapper would silently drop those guards.
type queryCountingDB struct {
	inner *postgres.InstrumentedDB

	mu     sync.Mutex
	counts map[string]int
}

func newQueryCountingDB(database *sql.DB) *queryCountingDB {
	return &queryCountingDB{
		inner:  &postgres.InstrumentedDB{Inner: postgres.SQLDB{DB: database}, StoreName: "reducer"},
		counts: make(map[string]int),
	}
}

func (d *queryCountingDB) record(query string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.counts[query]++
}

func (d *queryCountingDB) count(query string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.counts[query]
}

func (d *queryCountingDB) total() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, c := range d.counts {
		n += c
	}
	return n
}

func (d *queryCountingDB) reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.counts = make(map[string]int)
}

func (d *queryCountingDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	d.record(query)
	return d.inner.QueryContext(ctx, query, args...)
}

func (d *queryCountingDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.inner.ExecContext(ctx, query, args...)
}

func (d *queryCountingDB) OpenBackfillPageConn(ctx context.Context) (backfill.PageConn, error) {
	conn, err := d.inner.OpenBackfillPageConn(ctx)
	if err != nil {
		return nil, err
	}
	return &countingPageConn{PageConn: conn, counter: d}, nil
}

type countingPageConn struct {
	backfill.PageConn
	counter *queryCountingDB
}

func (c *countingPageConn) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	c.counter.record(query)
	return c.PageConn.QueryContext(ctx, query, args...)
}

func (c *countingPageConn) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := c.PageConn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &countingTx{Transaction: tx, counter: c.counter}, nil
}

type countingTx struct {
	db.Transaction
	counter *queryCountingDB
}

func (t *countingTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	t.counter.record(query)
	return t.Transaction.QueryContext(ctx, query, args...)
}

var scopeGenerationsProbeLoopsPattern = regexp.MustCompile(`Index (?:Only )?Scan(?: Backward)? using scope_generations_scope_latest_lookup_idx[^\n]*loops=(\d+)`)

// maxScopeGenerationsProbeLoops returns the largest loops= count on any
// scope_generations_scope_latest_lookup_idx probe in plan, failing when the
// plan never probes that index.
func maxScopeGenerationsProbeLoops(t *testing.T, label, plan string) int {
	t.Helper()
	matches := scopeGenerationsProbeLoopsPattern.FindAllStringSubmatch(plan, -1)
	if len(matches) == 0 {
		t.Fatalf("%s never probed scope_generations_scope_latest_lookup_idx:\n%s", label, plan)
	}
	maxSeen := 0
	for _, m := range matches {
		loops, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("%s parse loops %q: %v", label, m[1], err)
		}
		maxSeen = max(maxSeen, loops)
	}
	return maxSeen
}
