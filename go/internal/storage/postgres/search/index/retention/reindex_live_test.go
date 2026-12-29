// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package indexretention_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	searchdocs "github.com/eshu-hq/eshu/go/internal/search/docs"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	indexretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention"
)

type reindexLexicalCandidate struct {
	DocumentID string
	Score      float64
}

func runReindexLexicalSearch(
	ctx context.Context,
	queryer db.Queryer,
	scopeID string,
	repoID string,
	query string,
	limit int,
) ([]reindexLexicalCandidate, error) {
	counts := searchdocs.QueryTerms(query)
	if len(counts) == 0 {
		return nil, nil
	}
	terms := make([]string, 0, len(counts))
	for term := range counts {
		terms = append(terms, term)
	}
	sort.Strings(terms)
	termKeys := make([]string, 0, len(terms))
	for _, term := range terms {
		termKeys = append(termKeys, searchdocs.TermKey(term))
	}
	const bm25SQL = `
WITH active_generation AS (
    SELECT active_generation_id AS generation_id
    FROM ingestion_scopes
    WHERE scope_id = $1
      AND active_generation_id IS NOT NULL
),
query_terms AS (
    SELECT term, term_key
    FROM unnest($2::text[], $3::text[]) AS q(term, term_key)
),
matched_terms AS MATERIALIZED (
    SELECT t.scope_id, t.generation_id, t.document_id, t.term_key, t.term, t.term_frequency
    FROM eshu_search_index_terms t
    JOIN active_generation active ON active.generation_id = t.generation_id
    JOIN query_terms q ON q.term_key = t.term_key AND q.term = t.term
    WHERE t.scope_id = $1
),
document_frequency AS MATERIALIZED (
    SELECT t.term_key, t.term, count(*)::float8 AS doc_frequency
    FROM matched_terms t
    GROUP BY t.term_key, t.term
),
search_stats AS MATERIALIZED (
    SELECT stats.document_count, stats.average_document_length
    FROM eshu_search_index_stats stats
    JOIN active_generation active ON active.generation_id = stats.generation_id
    WHERE stats.scope_id = $1
),
scored AS (
    SELECT
        d.document_id,
        SUM(
            LN(1 + ((stats.document_count::float8 - df.doc_frequency + 0.5) / (df.doc_frequency + 0.5))) *
            ((t.term_frequency::float8 * 2.2) /
             (t.term_frequency::float8 + 1.2 * (0.25 + 0.75 * (d.document_length::float8 / NULLIF(stats.average_document_length, 0)))))
            ORDER BY t.term_key, t.term
        ) AS score
    FROM matched_terms t
    JOIN document_frequency df ON df.term_key = t.term_key AND df.term = t.term
    JOIN eshu_search_index_documents d
      ON d.scope_id = t.scope_id
     AND d.generation_id = t.generation_id
     AND d.document_id = t.document_id
    CROSS JOIN search_stats stats
    WHERE d.repo_id = $4
    GROUP BY d.document_id
)
SELECT document_id, score
FROM scored
WHERE score > 0
ORDER BY score DESC, document_id ASC
LIMIT $5`
	rows, err := queryer.QueryContext(ctx, bm25SQL, scopeID, terms, termKeys, repoID, int64(limit))
	if err != nil {
		return nil, fmt.Errorf("run reindex lexical search: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []reindexLexicalCandidate
	for rows.Next() {
		var c reindexLexicalCandidate
		if err := rows.Scan(&c.DocumentID, &c.Score); err != nil {
			return nil, fmt.Errorf("scan reindex lexical candidate: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate reindex lexical candidates: %w", err)
	}
	return out, nil
}

func openReindexLiveFixture(t *testing.T) *liveFixture {
	t.Helper()
	if os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DSN") != "" || os.Getenv("ESHU_POSTGRES_DISPOSABLE") != "" {
		return openLiveFixture(t)
	}
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		return openLiveFixture(t)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse ESHU_POSTGRES_DSN: %v", err)
	}
	if cfg.Database == "" || cfg.Database == "postgres" {
		t.Fatalf("ESHU_POSTGRES_DSN database %q requires ESHU_POSTGRES_DISPOSABLE=1", cfg.Database)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	database.SetMaxOpenConns(8)
	if err := database.PingContext(ctx); err != nil {
		t.Fatalf("ping postgres: %v", err)
	}
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database}); err != nil {
		t.Fatalf("ApplyBootstrap: %v", err)
	}
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	f := &liveFixture{
		ctx: ctx, db: database, database: postgres.SQLDB{DB: database},
		scope:   "scope-11944-" + suffix,
		active:  "gen-active-" + suffix,
		old:     "gen-old-" + suffix,
		pending: "gen-pending-" + suffix,
	}
	f.exec(t, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'repository', 'git', $1, 'git', $1, now(), now(), 'active', '{}'::jsonb)`, f.scope)
	f.exec(t, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, superseded_at)
VALUES ($1, $4, 'snapshot', now(), now(), 'active', NULL),
       ($2, $4, 'snapshot', now() - interval '10 days', now() - interval '10 days', 'superseded', now() - interval '9 days'),
       ($3, $4, 'snapshot', now(), now(), 'pending', NULL)`, f.active, f.old, f.pending, f.scope)
	f.exec(t, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, f.active, f.scope)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		_, _ = database.ExecContext(cleanupCtx, `DELETE FROM eshu_search_index_terms WHERE scope_id = $1`, f.scope)
		_, _ = database.ExecContext(cleanupCtx, `DELETE FROM eshu_search_index_documents WHERE scope_id = $1`, f.scope)
		_, _ = database.ExecContext(cleanupCtx, `DELETE FROM eshu_search_index_stats WHERE scope_id = $1`, f.scope)
	})
	return f
}

func (f *liveFixture) probeTermsLeaf(t *testing.T, scopeID string) (leaf string, pkName string) {
	t.Helper()
	f.exec(t, `INSERT INTO eshu_search_index_terms (scope_id, generation_id, document_id, term_key, term, term_frequency)
VALUES ($1, $2, 'probe-doc', 'probe-tk', 'probe-term', 1) ON CONFLICT DO NOTHING`, scopeID, f.active)
	if err := f.db.QueryRowContext(f.ctx, `SELECT tableoid::regclass::text
FROM eshu_search_index_terms
WHERE scope_id = $1 AND generation_id = $2 AND document_id = 'probe-doc'
LIMIT 1`, scopeID, f.active).Scan(&leaf); err != nil {
		t.Fatalf("resolve leaf for scope %s: %v", scopeID, err)
	}
	f.exec(t, `DELETE FROM eshu_search_index_terms WHERE scope_id = $1 AND generation_id = $2 AND document_id = 'probe-doc'`, scopeID, f.active)

	shortLeaf := strings.TrimPrefix(leaf, "public.")
	if err := f.db.QueryRowContext(f.ctx, `SELECT idx_cls.relname
FROM pg_inherits AS inh
JOIN pg_class AS leaf_cls ON leaf_cls.oid = inh.inhrelid
JOIN pg_index AS idx ON idx.indrelid = leaf_cls.oid
JOIN pg_class AS idx_cls ON idx_cls.oid = idx.indexrelid
WHERE inh.inhparent = to_regclass('eshu_search_index_terms')
  AND leaf_cls.relname = $1
  AND idx.indisprimary AND idx.indisvalid
LIMIT 1`, shortLeaf).Scan(&pkName); err != nil {
		t.Fatalf("resolve pk for leaf %s: %v", leaf, err)
	}
	return leaf, pkName
}

func (f *liveFixture) pkRelationBytesAndNode(t *testing.T, pkName string) (bytes int64, relfilenode int64) {
	t.Helper()
	if err := f.db.QueryRowContext(f.ctx, `SELECT pg_relation_size(c.oid), c.relfilenode::bigint
FROM pg_class AS c
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relname = $1`, pkName).Scan(&bytes, &relfilenode); err != nil {
		t.Fatalf("read pk size/relfilenode %s: %v", pkName, err)
	}
	return bytes, relfilenode
}

func (f *liveFixture) invalidReindexIndexCount(t *testing.T, shortLeaf string) int {
	t.Helper()
	var count int
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*)
FROM pg_index AS idx
JOIN pg_class AS leaf_cls ON leaf_cls.oid = idx.indrelid
JOIN pg_namespace AS leaf_ns ON leaf_ns.oid = leaf_cls.relnamespace
JOIN pg_class AS idx_cls ON idx_cls.oid = idx.indexrelid
WHERE leaf_ns.nspname = 'public'
  AND leaf_cls.relname = $1
  AND NOT idx.indisprimary
  AND NOT idx.indisvalid
  AND (idx_cls.relname LIKE '%\_ccnew%' ESCAPE '\' OR idx_cls.relname LIKE '%\_ccold%' ESCAPE '\')`,
		strings.TrimPrefix(shortLeaf, "public.")).Scan(&count); err != nil {
		t.Fatalf("count invalid indexes on %s: %v", shortLeaf, err)
	}
	return count
}

func (f *liveFixture) seedLexicalActiveCorpus(t *testing.T, docs int) []string {
	t.Helper()
	symbols := []string{"AlphaTokenHandler", "BetaLedgerVerifier", "GammaQueueClaimer"}
	for i := 0; i < docs; i++ {
		docID := fmt.Sprintf("active-doc-%04d", i)
		sym := symbols[i%len(symbols)]
		doc := searchdocs.Document{
			ID:          docID,
			RepoID:      f.scope,
			SourceKind:  searchdocs.SourceKindCodeEntity,
			Title:       fmt.Sprintf("%s %s %d", sym, "service", i),
			Path:        fmt.Sprintf("pkg/%s/file_%d.go", strings.ToLower(sym), i),
			ContextText: "payment ledger verification index",
			UpdatedAt:   time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			TruthScope:  searchdocs.TruthScope{Level: searchdocs.TruthLevelDerived, Basis: searchdocs.TruthBasisReadModel},
			Freshness:   searchdocs.Freshness{State: searchdocs.FreshnessFresh},
			AccessScope: searchdocs.AccessScope{RepoID: f.scope},
			GraphHandles: []searchdocs.GraphHandle{
				{Kind: "repository", ID: f.scope},
			},
		}
		payload, err := json.Marshal(doc)
		if err != nil {
			t.Fatalf("marshal doc: %v", err)
		}
		f.exec(t, `INSERT INTO eshu_search_index_documents (scope_id, generation_id, document_id, fact_id, repo_id, source_kind, document, document_length, updated_at)
VALUES ($1, $2, $3, $4, $1, $5, $6::jsonb, 6, now())`,
			f.scope, f.active, docID, "fact-"+docID, string(searchdocs.SourceKindCodeEntity), string(payload))
		for _, term := range []string{strings.ToLower(sym), "service", "payment", "ledger"} {
			f.exec(t, `INSERT INTO eshu_search_index_terms (scope_id, generation_id, document_id, term_key, term, term_frequency)
VALUES ($1, $2, $3, $4, $5, 1)`, f.scope, f.active, docID, searchdocs.TermKey(term), term)
		}
	}
	f.exec(t, `INSERT INTO eshu_search_index_stats (scope_id, generation_id, document_count, average_document_length, updated_at)
VALUES ($1, $2, $3, 6.0, now())`, f.scope, f.active, docs)
	return symbols
}

func TestReindexLiveShrinksBloatedPKPreservesParityAndLexicalSearch(t *testing.T) {
	f := openReindexLiveFixture(t)
	leaf, pkName := f.probeTermsLeaf(t, f.scope)
	shortLeaf := strings.TrimPrefix(leaf, "public.")

	// Seed 125,000 superseded rows (non-multiple of BatchRows) to bloat the leaf PK, plus 150 active lexical docs.
	f.seedIndex(t, f.old, 12500, 10)
	symbols := f.seedLexicalActiveCorpus(t, 150)

	report, err := indexretention.Drain(f.ctx, f.database, f.generation(f.old), unbounded())
	if err != nil {
		t.Fatalf("Drain() error = %v", err)
	}
	if !report.Drained() || report.TermsDeleted != 125000 {
		t.Fatalf("Drain() = %+v, want 125000 terms drained", report)
	}
	f.exec(t, fmt.Sprintf(`VACUUM ANALYZE "public"."%s"`, shortLeaf))

	beforePKBytes, beforeNode := f.pkRelationBytesAndNode(t, pkName)
	beforeParity, err := indexretention.TakePartitionParitySnapshot(f.ctx, f.database, leaf)
	if err != nil {
		t.Fatalf("TakePartitionParitySnapshot(before) error = %v", err)
	}

	type querySnapshot struct {
		ids       []string
		scores    []float64
		durations []time.Duration
	}
	runQueries := func() map[string]querySnapshot {
		out := make(map[string]querySnapshot, len(symbols))
		for _, sym := range symbols {
			snap := querySnapshot{}
			for iter := 0; iter < 10; iter++ {
				start := time.Now()
				candidates, err := runReindexLexicalSearch(f.ctx, f.database, f.scope, f.scope, sym, 50)
				elapsed := time.Since(start)
				if err != nil {
					t.Fatalf("Search(%s) error = %v", sym, err)
				}
				snap.durations = append(snap.durations, elapsed)
				if iter == 0 {
					for _, c := range candidates {
						snap.ids = append(snap.ids, c.DocumentID)
						snap.scores = append(snap.scores, c.Score)
					}
				}
			}
			out[sym] = snap
		}
		return out
	}

	beforeQueries := runQueries()

	reindexReport, err := indexretention.ReindexPartition(f.ctx, f.database, indexretention.ReindexRequest{
		Leaf:          leaf,
		EstimatedRows: beforeParity.Rows,
		Timeout:       2 * time.Minute,
	})
	if err != nil {
		t.Fatalf("ReindexPartition() error = %v", err)
	}
	if reindexReport.Outcome != indexretention.ReindexOutcomeReindexed {
		t.Fatalf("Outcome = %q, want %q", reindexReport.Outcome, indexretention.ReindexOutcomeReindexed)
	}

	afterPKBytes, afterNode := f.pkRelationBytesAndNode(t, pkName)
	if afterNode == beforeNode {
		t.Fatalf("expected relfilenode to change after REINDEX INDEX CONCURRENTLY (stayed %d)", afterNode)
	}
	if afterPKBytes >= beforePKBytes/5 {
		t.Fatalf("expected >=5x PK shrinkage: before=%d after=%d", beforePKBytes, afterPKBytes)
	}
	if reindexReport.IndexBytesBefore != beforePKBytes || reindexReport.IndexBytesAfter != afterPKBytes {
		t.Fatalf("report sizes (%d -> %d) != pg_relation_size (%d -> %d)",
			reindexReport.IndexBytesBefore, reindexReport.IndexBytesAfter, beforePKBytes, afterPKBytes)
	}
	if got := f.invalidReindexIndexCount(t, shortLeaf); got != 0 {
		t.Fatalf("invalid indexes remaining = %d, want 0", got)
	}

	afterParity, err := indexretention.TakePartitionParitySnapshot(f.ctx, f.database, leaf)
	if err != nil {
		t.Fatalf("TakePartitionParitySnapshot(after) error = %v", err)
	}
	if err := indexretention.ComparePartitionParity(beforeParity, afterParity); err != nil {
		t.Fatalf("ComparePartitionParity mismatch: %v", err)
	}

	afterQueries := runQueries()
	for _, sym := range symbols {
		b := beforeQueries[sym]
		a := afterQueries[sym]
		if !slices.Equal(b.ids, a.ids) {
			t.Fatalf("recall mismatch for %s: before=%v after=%v", sym, b.ids, a.ids)
		}
		for i := range b.scores {
			if math.Abs(b.scores[i]-a.scores[i]) > 1e-12 {
				t.Fatalf("score mismatch for %s[%d]: before=%v after=%v", sym, i, b.scores[i], a.scores[i])
			}
		}
		slices.Sort(b.durations)
		slices.Sort(a.durations)
		bMed := b.durations[len(b.durations)/2]
		aMed := a.durations[len(a.durations)/2]
		if aMed > bMed*3+10*time.Millisecond {
			t.Fatalf("lexical latency regressed for %s: before_median=%s after_median=%s", sym, bMed, aMed)
		}
		t.Logf("symbol=%s docs=%d before_median=%s after_median=%s", sym, len(a.ids), bMed, aMed)
	}
	t.Logf("leaf=%s pk=%s before_bytes=%d after_bytes=%d reclaimed_bytes=%d shrink_ratio=%.2fx parity_rows=%d",
		leaf, pkName, beforePKBytes, afterPKBytes, reindexReport.BytesReclaimed,
		float64(beforePKBytes)/float64(afterPKBytes), afterParity.Rows)
}

func TestReindexLiveAllowsConcurrentReadsAndWritesAndSkipsLockedOrBusy(t *testing.T) {
	f := openReindexLiveFixture(t)
	leaf, _ := f.probeTermsLeaf(t, f.scope)
	shortLeaf := strings.TrimPrefix(leaf, "public.")
	f.seedLexicalActiveCorpus(t, 20)

	// 1. Advisory busy skip from another session holding lock (7427, hashtext('reindex:' || canonicalLeaf)).
	advisoryConn, err := f.db.Conn(f.ctx)
	if err != nil {
		t.Fatalf("open advisory conn: %v", err)
	}
	var gotAdvisory bool
	if err := advisoryConn.QueryRowContext(f.ctx,
		`SELECT pg_try_advisory_lock(7427, hashtext('reindex:' || $1::text))`,
		"public."+shortLeaf).Scan(&gotAdvisory); err != nil || !gotAdvisory {
		_ = advisoryConn.Close()
		t.Fatalf("hold advisory lock: err=%v got=%v", err, gotAdvisory)
	}
	busyReport, err := indexretention.ReindexPartition(f.ctx, f.database, indexretention.ReindexRequest{
		Leaf: leaf, EstimatedRows: 80, Timeout: time.Minute,
	})
	if err != nil {
		_ = advisoryConn.Close()
		t.Fatalf("ReindexPartition(advisory busy) err = %v", err)
	}
	if busyReport.Outcome != indexretention.ReindexOutcomeSkippedAdvisoryBusy {
		_ = advisoryConn.Close()
		t.Fatalf("Outcome = %q, want %q", busyReport.Outcome, indexretention.ReindexOutcomeSkippedAdvisoryBusy)
	}
	_, _ = advisoryConn.ExecContext(f.ctx, `SELECT pg_advisory_unlock(7427, hashtext('reindex:' || $1::text))`, "public."+shortLeaf)
	_ = advisoryConn.Close()

	// 2. pg_locks ShareUpdateExclusiveLock skip (non-blocking).
	ddlConn, err := f.db.Conn(f.ctx)
	if err != nil {
		t.Fatalf("open ddl conn: %v", err)
	}
	ddlTx, err := ddlConn.BeginTx(f.ctx, nil)
	if err != nil {
		_ = ddlConn.Close()
		t.Fatalf("begin ddl tx: %v", err)
	}
	if _, err := ddlTx.ExecContext(f.ctx, fmt.Sprintf(`LOCK TABLE "public"."%s" IN SHARE UPDATE EXCLUSIVE MODE`, shortLeaf)); err != nil {
		_ = ddlTx.Rollback()
		_ = ddlConn.Close()
		t.Fatalf("lock table: %v", err)
	}
	lockHeldReport, err := indexretention.ReindexPartition(f.ctx, f.database, indexretention.ReindexRequest{
		Leaf: leaf, EstimatedRows: 80, Timeout: time.Minute,
	})
	_ = ddlTx.Rollback()
	_ = ddlConn.Close()
	if err != nil {
		t.Fatalf("ReindexPartition(lock held) err = %v", err)
	}
	if lockHeldReport.Outcome != indexretention.ReindexOutcomeSkippedLockHeld {
		t.Fatalf("Outcome = %q, want %q", lockHeldReport.Outcome, indexretention.ReindexOutcomeSkippedLockHeld)
	}

	// 3. Open writer snapshot forces VirtualXactLock wait during REINDEX INDEX CONCURRENTLY;
	// verify lock_timeout='0' does NOT abort and concurrent reads+writes complete unblocked!
	holderConn, err := f.db.Conn(f.ctx)
	if err != nil {
		t.Fatalf("open holder conn: %v", err)
	}
	defer func() { _ = holderConn.Close() }()
	holderTx, err := holderConn.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatalf("begin holder tx: %v", err)
	}
	if _, err := holderTx.ExecContext(f.ctx, `INSERT INTO eshu_search_index_terms (scope_id, generation_id, document_id, term_key, term, term_frequency)
VALUES ($1, $2, 'holder-doc', 'tk-holder', 'holder', 1)`, f.scope, f.active); err != nil {
		_ = holderTx.Rollback()
		t.Fatalf("holder insert: %v", err)
	}

	type reindexResult struct {
		report indexretention.ReindexReport
		err    error
	}
	doneCh := make(chan reindexResult, 1)
	go func() {
		r, rErr := indexretention.ReindexPartition(f.ctx, f.database, indexretention.ReindexRequest{
			Leaf:          leaf,
			EstimatedRows: 80,
			Timeout:       time.Minute,
		})
		doneCh <- reindexResult{report: r, err: rErr}
	}()

	// Wait until REINDEX INDEX CONCURRENTLY is actively waiting on VirtualXactLock.
	waitDeadline := time.Now().Add(15 * time.Second)
	for {
		var waiting int
		if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database()
  AND pid <> pg_backend_pid()
  AND state = 'active'
  AND query LIKE 'REINDEX INDEX CONCURRENTLY%'
  AND wait_event_type = 'Lock'
  AND wait_event IN ('virtualxid', 'VirtualXactLock')`).Scan(&waiting); err != nil {
			_ = holderTx.Rollback()
			t.Fatalf("poll pg_stat_activity: %v", err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(waitDeadline) {
			_ = holderTx.Rollback()
			t.Fatal("timed out waiting for REINDEX INDEX CONCURRENTLY to hit VirtualXactLock wait")
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Perform concurrent read + insert + delete on the SAME leaf while REINDEX is mid-flight!
	rwCtx, rwCancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer rwCancel()
	if _, err := f.db.ExecContext(rwCtx, `INSERT INTO eshu_search_index_terms (scope_id, generation_id, document_id, term_key, term, term_frequency)
VALUES ($1, $2, 'concurrent-doc', 'tk-concurrent', 'concurrent', 1)`, f.scope, f.active); err != nil {
		_ = holderTx.Rollback()
		t.Fatalf("concurrent insert during REINDEX failed: %v", err)
	}
	candidates, err := runReindexLexicalSearch(rwCtx, f.database, f.scope, f.scope, "AlphaTokenHandler", 10)
	if err != nil || len(candidates) == 0 {
		_ = holderTx.Rollback()
		t.Fatalf("concurrent lexical read during REINDEX failed: err=%v candidates=%d", err, len(candidates))
	}
	if _, err := f.db.ExecContext(rwCtx, `DELETE FROM eshu_search_index_terms WHERE scope_id = $1 AND generation_id = $2 AND document_id = 'concurrent-doc'`, f.scope, f.active); err != nil {
		_ = holderTx.Rollback()
		t.Fatalf("concurrent delete during REINDEX failed: %v", err)
	}

	if err := holderTx.Commit(); err != nil {
		t.Fatalf("commit holder tx: %v", err)
	}
	got := <-doneCh
	if got.err != nil {
		t.Fatalf("ReindexPartition() after concurrent holder commit failed: %v", got.err)
	}
	if got.report.Outcome != indexretention.ReindexOutcomeReindexed {
		t.Fatalf("Outcome = %q, want %q", got.report.Outcome, indexretention.ReindexOutcomeReindexed)
	}
}

func TestReindexLiveCleansPreExistingAndMidFlightInvalidIndexes(t *testing.T) {
	f := openReindexLiveFixture(t)
	leaf, pkName := f.probeTermsLeaf(t, f.scope)
	shortLeaf := strings.TrimPrefix(leaf, "public.")
	f.seedIndex(t, f.active, 20, 5)

	// Part A: Plant real PG18 invalid _ccnew (canceled REINDEX INDEX CONCURRENTLY)
	// and real PG18 invalid _ccold (duplicate-violating CREATE UNIQUE INDEX CONCURRENTLY).
	holderConn, err := f.db.Conn(f.ctx)
	if err != nil {
		t.Fatalf("open holder conn: %v", err)
	}
	holderTx, err := holderConn.BeginTx(f.ctx, nil)
	if err != nil {
		_ = holderConn.Close()
		t.Fatalf("begin holder tx: %v", err)
	}
	if _, err := holderTx.ExecContext(f.ctx, `INSERT INTO eshu_search_index_terms (scope_id, generation_id, document_id, term_key, term, term_frequency)
VALUES ($1, $2, 'holder-plant-doc', 'tk-plant', 'plant', 1)`, f.scope, f.active); err != nil {
		_ = holderTx.Rollback()
		_ = holderConn.Close()
		t.Fatalf("holder insert: %v", err)
	}

	cancelConn, err := f.db.Conn(f.ctx)
	if err != nil {
		_ = holderTx.Rollback()
		_ = holderConn.Close()
		t.Fatalf("open cancel conn: %v", err)
	}
	_, _ = cancelConn.ExecContext(f.ctx, `SET statement_timeout = '300ms'`)
	_, reindexPlantErr := cancelConn.ExecContext(f.ctx, fmt.Sprintf(`REINDEX INDEX CONCURRENTLY "public"."%s"`, pkName))
	_, _ = cancelConn.ExecContext(f.ctx, `SET statement_timeout = '0'`)
	_ = cancelConn.Close()
	if reindexPlantErr == nil {
		_ = holderTx.Rollback()
		_ = holderConn.Close()
		t.Fatal("expected planted REINDEX INDEX CONCURRENTLY to time out and leave _ccnew")
	}
	_ = holderTx.Rollback()
	_ = holderConn.Close()

	// Also plant an invalid _ccold index (CREATE UNIQUE INDEX CONCURRENTLY on duplicate term column).
	_, dupErr := f.db.ExecContext(f.ctx, fmt.Sprintf(`CREATE UNIQUE INDEX CONCURRENTLY "%s_ccold" ON "public"."%s" (scope_id, generation_id, term)`, pkName, shortLeaf))
	if dupErr == nil {
		t.Fatal("expected duplicate unique index build to fail and leave invalid _ccold")
	}
	if got := f.invalidReindexIndexCount(t, shortLeaf); got != 2 {
		t.Fatalf("planted invalid index count = %d, want 2 (_ccnew and _ccold)", got)
	}

	// ReindexPartition must drop BOTH pre-existing invalid indexes and rebuild PK cleanly.
	report, err := indexretention.ReindexPartition(f.ctx, f.database, indexretention.ReindexRequest{
		Leaf: leaf, EstimatedRows: 100, Timeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("ReindexPartition(pre-existing invalid) error = %v", err)
	}
	if report.Outcome != indexretention.ReindexOutcomeReindexed {
		t.Fatalf("Outcome = %q, want %q", report.Outcome, indexretention.ReindexOutcomeReindexed)
	}
	if got := f.invalidReindexIndexCount(t, shortLeaf); got != 0 {
		t.Fatalf("invalid indexes remaining after recovery = %d, want 0", got)
	}

	// Part B: Mid-flight statement_timeout cancellation on ReindexPartition itself.
	holder2Conn, err := f.db.Conn(f.ctx)
	if err != nil {
		t.Fatalf("open holder2 conn: %v", err)
	}
	holder2Tx, err := holder2Conn.BeginTx(f.ctx, nil)
	if err != nil {
		_ = holder2Conn.Close()
		t.Fatalf("begin holder2 tx: %v", err)
	}
	if _, err := holder2Tx.ExecContext(f.ctx, `INSERT INTO eshu_search_index_terms (scope_id, generation_id, document_id, term_key, term, term_frequency)
VALUES ($1, $2, 'holder2-doc', 'tk-h2', 'holder2', 1)`, f.scope, f.active); err != nil {
		_ = holder2Tx.Rollback()
		_ = holder2Conn.Close()
		t.Fatalf("holder2 insert: %v", err)
	}
	type partBResult struct {
		report indexretention.ReindexReport
		err    error
	}
	partBCh := make(chan partBResult, 1)
	go func() {
		r, rErr := indexretention.ReindexPartition(f.ctx, f.database, indexretention.ReindexRequest{
			Leaf: leaf, EstimatedRows: 100, Timeout: 250 * time.Millisecond,
		})
		partBCh <- partBResult{report: r, err: rErr}
	}()
	// Wait until cleanup DROP INDEX CONCURRENTLY starts (meaning REINDEX timed out), then release holder2Tx.
	dropWaitDeadline := time.Now().Add(10 * time.Second)
	for {
		var dropping int
		if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND pid <> pg_backend_pid() AND state = 'active'
  AND query LIKE 'DROP INDEX CONCURRENTLY%'`).Scan(&dropping); err != nil {
			_ = holder2Tx.Rollback()
			_ = holder2Conn.Close()
			t.Fatalf("poll pg_stat_activity for DROP INDEX CONCURRENTLY: %v", err)
		}
		if dropping > 0 || time.Now().After(dropWaitDeadline) {
			break
		}
		select {
		case res := <-partBCh:
			partBCh <- res
			goto releasedHolder2
		default:
		}
		time.Sleep(25 * time.Millisecond)
	}
releasedHolder2:
	_ = holder2Tx.Rollback()
	_ = holder2Conn.Close()
	partBRes := <-partBCh
	failReport, failErr := partBRes.report, partBRes.err
	if failErr == nil {
		t.Fatal("expected mid-flight statement_timeout error")
	}
	if failReport.Outcome != indexretention.ReindexOutcomeFailed {
		t.Fatalf("Outcome = %q, want %q", failReport.Outcome, indexretention.ReindexOutcomeFailed)
	}
	if got := f.invalidReindexIndexCount(t, shortLeaf); got != 0 {
		t.Fatalf("mid-flight timeout left %d invalid indexes behind (double-write bug!)", got)
	}

	// Part C: Mid-flight Go context cancellation while REINDEX waits on virtualxid lock.
	holder3Conn, err := f.db.Conn(f.ctx)
	if err != nil {
		t.Fatalf("open holder3 conn: %v", err)
	}
	holder3Tx, err := holder3Conn.BeginTx(f.ctx, nil)
	if err != nil {
		_ = holder3Conn.Close()
		t.Fatalf("begin holder3 tx: %v", err)
	}
	if _, err := holder3Tx.ExecContext(f.ctx, `INSERT INTO eshu_search_index_terms (scope_id, generation_id, document_id, term_key, term, term_frequency)
VALUES ($1, $2, 'holder3-doc', 'tk-h3', 'holder3', 1)`, f.scope, f.active); err != nil {
		_ = holder3Tx.Rollback()
		_ = holder3Conn.Close()
		t.Fatalf("holder3 insert: %v", err)
	}

	cancelCtx, cancelFn := context.WithCancel(f.ctx)
	errCh := make(chan error, 1)
	go func() {
		_, rErr := indexretention.ReindexPartition(cancelCtx, f.database, indexretention.ReindexRequest{
			Leaf: leaf, EstimatedRows: 100, Timeout: time.Minute,
		})
		errCh <- rErr
	}()
	waitDeadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND pid <> pg_backend_pid() AND state = 'active'
  AND query LIKE 'REINDEX INDEX CONCURRENTLY%' AND wait_event_type = 'Lock'
  AND wait_event IN ('virtualxid', 'VirtualXactLock')`).Scan(&waiting); err != nil {
			cancelFn()
			_ = holder3Tx.Rollback()
			_ = holder3Conn.Close()
			t.Fatalf("poll pg_stat_activity for REINDEX VirtualXactLock: %v", err)
		}
		if waiting > 0 || time.Now().After(waitDeadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancelFn()
	// Release holder3 so any cleanup DROP INDEX CONCURRENTLY can complete immediately.
	_ = holder3Tx.Rollback()
	_ = holder3Conn.Close()
	if cErr := <-errCh; cErr == nil {
		t.Fatal("expected canceled REINDEX error")
	}
	if got := f.invalidReindexIndexCount(t, shortLeaf); got != 0 {
		t.Fatalf("context cancellation left %d invalid indexes behind (double-write bug!)", got)
	}
	// Verify advisory lock and session timeouts were cleaned up properly: immediate follow-up succeeds!
	afterCancelReport, err := indexretention.ReindexPartition(f.ctx, f.database, indexretention.ReindexRequest{
		Leaf: leaf, EstimatedRows: 100, Timeout: time.Minute,
	})
	if err != nil || afterCancelReport.Outcome != indexretention.ReindexOutcomeReindexed {
		t.Fatalf("follow-up ReindexPartition after cancel = (%+v, %v), want reindexed", afterCancelReport, err)
	}
}

func TestReindexLiveZeroRowEmptyVsStaleStatsNonEmpty(t *testing.T) {
	f := openReindexLiveFixture(t)
	leaf, pkName := f.probeTermsLeaf(t, f.scope)
	shortLeaf := strings.TrimPrefix(leaf, "public.")

	// 1. Stale stats on non-empty leaf (EstimatedRows == 0 passed while rows exist): must skip.
	f.seedIndex(t, f.old, 500, 5)
	beforeSize, beforeNode := f.pkRelationBytesAndNode(t, pkName)
	staleReport, err := indexretention.ReindexPartition(f.ctx, f.database, indexretention.ReindexRequest{
		Leaf: leaf, EstimatedRows: 0, Timeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("ReindexPartition(stale stats) error = %v", err)
	}
	if staleReport.Outcome != indexretention.ReindexOutcomeSkippedStaleStats {
		t.Fatalf("Outcome = %q, want %q", staleReport.Outcome, indexretention.ReindexOutcomeSkippedStaleStats)
	}
	afterStaleSize, afterStaleNode := f.pkRelationBytesAndNode(t, pkName)
	if afterStaleNode != beforeNode || afterStaleSize != beforeSize {
		t.Fatalf("stale-stats skip touched PK: node %d->%d size %d->%d", beforeNode, afterStaleNode, beforeSize, afterStaleSize)
	}

	// 2. Truly empty bloated leaf (EstimatedRows == 0 and 0 rows): drain existing rows first, then bloat and re-drain.
	if _, err := indexretention.Drain(f.ctx, f.database, f.generation(f.old), unbounded()); err != nil {
		t.Fatalf("Drain(part1) error = %v", err)
	}
	f.seedIndex(t, f.old, 6050, 10)
	if _, err := indexretention.Drain(f.ctx, f.database, f.generation(f.old), unbounded()); err != nil {
		t.Fatalf("Drain() error = %v", err)
	}
	f.exec(t, fmt.Sprintf(`VACUUM ANALYZE "public"."%s"`, shortLeaf))

	bloatedEmptySize, bloatedEmptyNode := f.pkRelationBytesAndNode(t, pkName)
	beforeEmptyParity, err := indexretention.TakePartitionParitySnapshot(f.ctx, f.database, leaf)
	if err != nil {
		t.Fatalf("parity(before empty) error = %v", err)
	}
	if beforeEmptyParity.Rows != 0 {
		t.Fatalf("expected 0 rows in empty leaf, got %d", beforeEmptyParity.Rows)
	}
	emptyReport, err := indexretention.ReindexPartition(f.ctx, f.database, indexretention.ReindexRequest{
		Leaf: leaf, EstimatedRows: 0, Timeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("ReindexPartition(empty bloated) error = %v", err)
	}
	if emptyReport.Outcome != indexretention.ReindexOutcomeReindexed {
		t.Fatalf("Outcome = %q, want %q", emptyReport.Outcome, indexretention.ReindexOutcomeReindexed)
	}
	shrunkEmptySize, shrunkEmptyNode := f.pkRelationBytesAndNode(t, pkName)
	if shrunkEmptyNode == bloatedEmptyNode || shrunkEmptySize >= bloatedEmptySize/5 {
		t.Fatalf("expected empty bloated PK to shrink: node %d->%d size %d->%d",
			bloatedEmptyNode, shrunkEmptyNode, bloatedEmptySize, shrunkEmptySize)
	}
	afterEmptyParity, err := indexretention.TakePartitionParitySnapshot(f.ctx, f.database, leaf)
	if err != nil {
		t.Fatalf("parity(after empty) error = %v", err)
	}
	if err := indexretention.ComparePartitionParity(beforeEmptyParity, afterEmptyParity); err != nil {
		t.Fatalf("empty parity mismatch: %v", err)
	}
	t.Logf("empty bloated leaf=%s before_bytes=%d after_bytes=%d", leaf, bloatedEmptySize, shrunkEmptySize)
}
