// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Live proof for issue #12010. Runs against disposable PostgreSQL named by
// ESHU_POSTGRES_DSN (or ESHU_BACKFILL_BOUNDS_PROOF_DSN with
// ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1) inside an isolated schema.
package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	anchorTrgmIdxName            = "fact_records_anchor_payload_trgm_idx"
	anchorTrgmPageinspectLockKey = int64(7260012010)
	anchorWriteBatchSize         = 500 // matches postgres.pgshared.FactBatchSize
	anchorWriteBatchCount        = 3
)

var (
	explainExecTimeRe  = regexp.MustCompile(`Execution Time:\s+([0-9.]+)\s+ms`)
	explainSharedHitRe = regexp.MustCompile(`shared\s+(?:hit=(\d+))?(?:\s*read=(\d+))?`)
)

func openAnchorTrgmLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DSN"))
		if dsn == "" {
			t.Skip("set ESHU_POSTGRES_DSN (or ESHU_BACKFILL_BOUNDS_PROOF_DSN with ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1) to run the #12010 anchor trgm fastupdate live proof")
		}
		if os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE") != "1" {
			t.Fatalf("refuse ESHU_BACKFILL_BOUNDS_PROOF_DSN without ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1")
		}
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, "anchor_trgm_fastupdate", applyAnchorTrgmLiveSchema)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return ctx, db
}

func applyAnchorTrgmLiveSchema(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin pageinspect install: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", anchorTrgmPageinspectLockKey); err != nil {
		return fmt.Errorf("lock pageinspect install: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "CREATE EXTENSION IF NOT EXISTS pageinspect WITH SCHEMA public"); err != nil {
		return fmt.Errorf("install pageinspect in public: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit pageinspect install: %w", err)
	}
	if err := execBaselineForTest(ctx, db); err != nil {
		return fmt.Errorf("apply baseline: %w", err)
	}
	// Migration 532i/532k retired fact_records_anchor_payload_trgm_idx before
	// the Wave 2A baseline squash; recreate the historical leaf-local GIN on
	// fact_records_code (with migration 406's fastupdate = off) so this live
	// proof keeps verifying GIN pending-list storm behavior against Postgres 18.
	if _, err := db.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS fact_records_anchor_payload_trgm_idx
    ON fact_records_code USING gin (lower((payload::text)) gin_trgm_ops)
    WHERE fact_kind IN ('content', 'file', 'gcp_cloud_relationship');
ALTER INDEX fact_records_anchor_payload_trgm_idx SET (fastupdate = off);
`); err != nil {
		return fmt.Errorf("apply historical anchor trgm index: %w", err)
	}
	return nil
}

func anchorTrgmFastupdateViolation(relopts string) string {
	if !strings.Contains(relopts, "fastupdate=off") {
		return fmt.Sprintf("%s lacks fastupdate=off (got %q)", anchorTrgmIdxName, relopts)
	}
	return ""
}

func anchorTrgmReloptions(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	var opts string
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(array_to_string(reloptions, ','), '') FROM pg_class WHERE oid = $1::regclass`, anchorTrgmIdxName).Scan(&opts); err != nil {
		t.Fatalf("read reloptions for %s: %v", anchorTrgmIdxName, err)
	}
	return opts
}

func anchorTrgmPendingPages(t *testing.T, ctx context.Context, db *sql.DB) int {
	t.Helper()
	var pages int
	if err := db.QueryRowContext(ctx, `SELECT n_pending_pages FROM gin_metapage_info(get_raw_page(quote_ident(current_schema()) || '.' || $1, 0))`, anchorTrgmIdxName).Scan(&pages); err != nil {
		t.Fatalf("read pending pages for %s: %v", anchorTrgmIdxName, err)
	}
	return pages
}

// buildToastedAnchorPayload produces a ~24 KB deterministic JSONB payload from
// {a..g}: high entropy forces external TOAST, while 7 letters bound distinct
// trigrams (~400/row) so a 500-row batch builds hundreds of pending pages
// without containing any probe-anchor character.
func buildToastedAnchorPayload(seed uint64) string {
	const alphabet, words, wordLen = "abcdefg", 2800, 8
	buf := make([]byte, 0, words*(wordLen+1)+32)
	buf = append(buf, `{"content":"`...)
	state := seed*0x9e3779b97f4a7c15 + 0xbf58476d1ce4e5b9
	for w := range words {
		if w > 0 {
			buf = append(buf, ' ')
		}
		state ^= state >> 30
		state *= 0xbf58476d1ce4e5b9
		state ^= state >> 27
		state *= 0x94d049bb133111eb
		state ^= state >> 31
		for c, v := 0, state; c < wordLen; c, v = c+1, v/7 {
			buf = append(buf, alphabet[v%7])
		}
	}
	return string(append(buf, `"}`...))
}

func insertToastedAnchorBatch(t *testing.T, ctx context.Context, db *sql.DB, prefix string, batchIdx int, at time.Time) time.Duration {
	t.Helper()
	const cols = 10
	var sb strings.Builder
	sb.WriteString(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES `)
	args := make([]any, 0, anchorWriteBatchSize*cols)
	for i := 0; i < anchorWriteBatchSize; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		b := i*cols + 1
		fmt.Fprintf(&sb, "($%d,$%d,$%d,$%d,'code',$%d,$%d,$%d,$%d,$%d,$%d::jsonb)", b, b+1, b+2, b+3, b+4, b+5, b+6, b+7, b+8, b+9)
		seq := batchIdx*anchorWriteBatchSize + i
		scopeNum := (seq % 100) + 1
		kind := "content"
		if i%2 == 1 {
			kind = "file"
		}
		factID := fmt.Sprintf("%s-b%02d-r%04d", prefix, batchIdx, i)
		args = append(args, factID, fmt.Sprintf("git:scope-anchor-%03d", scopeNum), fmt.Sprintf("gen-anchor-%03d", scopeNum),
			kind, "sk-"+factID, "git", "sfk-"+factID, at, at,
			buildToastedAnchorPayload(uint64(seq+1)+uint64(len(prefix))*100000))
	}
	start := time.Now()
	if _, err := db.ExecContext(ctx, sb.String(), args...); err != nil {
		t.Fatalf("insert toasted batch %s[%d]: %v", prefix, batchIdx, err)
	}
	return time.Since(start)
}

func assertBatchExternallyToasted(t *testing.T, ctx context.Context, db *sql.DB, prefix string, wantRows int) {
	t.Helper()
	var total, toasted int
	if err := db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE pg_column_toast_chunk_id(payload) IS NOT NULL) FROM fact_records WHERE fact_id LIKE $1`, prefix+"%").Scan(&total, &toasted); err != nil {
		t.Fatalf("verify external TOAST for %s: %v", prefix, err)
	}
	if total != wantRows || toasted != wantRows {
		t.Fatalf("prefix %s: total=%d toasted=%d, want %d/%d externally TOASTed rows", prefix, total, toasted, wantRows, wantRows)
	}
}

type explainMetrics struct {
	execMS                             float64
	sharedHit, sharedRead, sharedTotal int64
	plan                               string
}

func explainAnchorProbe(t *testing.T, ctx context.Context, conn *sql.Conn, stmtName, cacheMode, termsLiteral string) explainMetrics {
	t.Helper()
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PREPARE %s (text[], int) AS %s", stmtName, backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery)); err != nil {
		t.Fatalf("prepare %s: %v", stmtName, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+cacheMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", cacheMode, err)
	}
	rows, err := conn.QueryContext(ctx, fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s(%s, 5000)", stmtName, termsLiteral))
	if err != nil {
		t.Fatalf("explain %s (%s): %v", stmtName, cacheMode, err)
	}
	defer func() { _ = rows.Close() }()
	var sb strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan line: %v", err)
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	plan := sb.String()
	if !strings.Contains(plan, anchorTrgmIdxName) {
		t.Fatalf("%s (%s) did not use %s:\n%s", stmtName, cacheMode, anchorTrgmIdxName, plan)
	}
	m := explainMetrics{plan: plan}
	if match := explainExecTimeRe.FindStringSubmatch(plan); len(match) == 2 {
		m.execMS, _ = strconv.ParseFloat(match[1], 64)
	}
	// First Buffers: line belongs to the top-level plan node (cumulative total).
	for _, line := range strings.Split(plan, "\n") {
		if !strings.Contains(line, "Buffers:") {
			continue
		}
		if match := explainSharedHitRe.FindStringSubmatch(line); len(match) == 3 {
			m.sharedHit, _ = strconv.ParseInt(match[1], 10, 64)
			m.sharedRead, _ = strconv.ParseInt(match[2], 10, 64)
			m.sharedTotal = m.sharedHit + m.sharedRead
			break
		}
	}
	return m
}

func runAnchorProbeIDs(t *testing.T, ctx context.Context, db *sql.DB, terms []string) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery, array.StringArray(terms), 5000)
	if err != nil {
		t.Fatalf("run anchor probe: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		env, err := backfill.ScanFactEnvelope(rows)
		if err != nil {
			t.Fatalf("scan anchor probe row: %v", err)
		}
		ids = append(ids, env.FactID)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("anchor probe rows: %v", err)
	}
	return ids
}

func assertExceptAllZeroIDs(t *testing.T, ctx context.Context, db *sql.DB, label string, before, after []string) {
	t.Helper()
	if !slices.Equal(before, after) {
		t.Fatalf("%s mismatch: fastupdate=on=%v fastupdate=off=%v", label, before, after)
	}
	var diffA, diffB int
	if err := db.QueryRowContext(ctx, `
SELECT
  (SELECT count(*) FROM (SELECT unnest($1::text[]) EXCEPT ALL SELECT unnest($2::text[])) a),
  (SELECT count(*) FROM (SELECT unnest($2::text[]) EXCEPT ALL SELECT unnest($1::text[])) b)`,
		array.StringArray(before), array.StringArray(after)).Scan(&diffA, &diffB); err != nil {
		t.Fatalf("%s EXCEPT ALL check: %v", label, err)
	}
	if diffA != 0 || diffB != 0 {
		t.Fatalf("%s EXCEPT ALL = %d/%d, want 0/0", label, diffA, diffB)
	}
}

func seedAnchorBaseCorpus(t *testing.T, ctx context.Context, db *sql.DB, baseAt time.Time) {
	t.Helper()
	exec := func(label, q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}
	// 100 active git scopes + 2,000 non-repo vulnerability_intelligence scopes
	// plus 40,000 non-indexed content_entity rows establish realistic table and
	// scope-count mass so both force_custom_plan and force_generic_plan pick
	// fact_records_anchor_payload_trgm_idx even with 400+ GIN pending pages.
	exec("repo scopes", `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'git:scope-anchor-' || LPAD(s::text, 3, '0'), 'repository', 'git', 'git:scope-anchor-' || LPAD(s::text, 3, '0'), 'git', 'repo-anchor-' || s, $1, $1, 'active', 'gen-anchor-' || LPAD(s::text, 3, '0') FROM generate_series(1, 100) s`, baseAt)
	exec("repo gens", `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-anchor-' || LPAD(s::text, 3, '0'), 'git:scope-anchor-' || LPAD(s::text, 3, '0'), 'snapshot', $1, $1, 'active' FROM generate_series(1, 100) s`, baseAt)
	exec("vuln scopes", `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'vulnerability_intelligence:cve-' || s, 'vulnerability_intelligence', 'vulnerability_intelligence', 'cve-' || s, 'vulnerability_intelligence', 'p0', $1, $1, 'active', 'gen-vuln-' || s FROM generate_series(1, 2000) s`, baseAt)
	exec("vuln gens", `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-vuln-' || s, 'vulnerability_intelligence:cve-' || s, 'snapshot', $1, $1, 'active' FROM generate_series(1, 2000) s`, baseAt)
	exec("entity facts", `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'base-entity-' || LPAD(i::text, 6, '0'), 'git:scope-anchor-' || LPAD(((i % 100) + 1)::text, 3, '0'), 'gen-anchor-' || LPAD(((i % 100) + 1)::text, 3, '0'),
       'content_entity', 'code', 'sk-ent-' || i, 'git', 'sfk-ent-' || i, $1, $1, jsonb_build_object('entity_id', 'ent-' || i, 'body', repeat(md5(i::text), 18))
FROM generate_series(1, 40000) i`, baseAt)
	exec("base noise", `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'base-noise-' || LPAD(i::text, 5, '0'), 'git:scope-anchor-' || LPAD(((i % 100) + 1)::text, 3, '0'), 'gen-anchor-' || LPAD(((i % 100) + 1)::text, 3, '0'),
       CASE WHEN i % 2 = 0 THEN 'content' ELSE 'file' END, 'code', 'sk-base-' || i, 'git', 'sfk-base-' || i, $1, $1,
       jsonb_build_object('content', 'baseline noise row ' || i || ' ' || md5(i::text))
FROM generate_series(1, 2000) i`, baseAt)
	matching := []struct {
		id, kind, payload string
		offset            time.Duration
	}{
		{"match-alias-1", "content", `{"content":"source = \"./new-payments-svc\""}`, 1 * time.Minute},
		{"match-alias-2", "file", `{"content":"module ref new-payments-svc"}`, 2 * time.Minute},
		{"match-marker-app", "content", `{"content":"apiVersion: argoproj.io/v1alpha1\nkind: Application"}`, 3 * time.Minute},
		{"match-marker-argo", "content", `{"artifact_type":"argocd","content":"argo manifest"}`, 4 * time.Minute},
		{"match-marker-flux", "file", `{"parsed_file_data":{"flux_git_repositories":[{"url":"https://example.invalid/r"}]}}`, 5 * time.Minute},
	}
	for i, m := range matching {
		at := baseAt.Add(m.offset)
		exec("matching "+m.id, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, $4, 'code', $1, 'git', $1, $5, $5, $6::jsonb)`,
			m.id, fmt.Sprintf("git:scope-anchor-%03d", i+1), fmt.Sprintf("gen-anchor-%03d", i+1), m.kind, at, m.payload)
	}
	exec("analyze", `ANALYZE fact_records, ingestion_scopes, scope_generations`)
}

// TestAnchorTrgmFastupdatePendingListStormLiveProof proves migration 406
// (#12010) against disposable PostgreSQL 18:
//  1. Migrated schema sets fastupdate=off on fact_records_anchor_payload_trgm_idx.
//  2. RED (fastupdate=on): inserting 500-row batches of externally TOASTed
//     multi-KB content/file JSONB rows with autovacuum disabled accumulates
//     pending GIN pages (n_pending_pages > 0) and forces zero-match and matching
//     anchor lookups to linearly scan and detoast pending-list rows.
//  3. GREEN (fastupdate=off): identical 500-row TOASTed batches leave
//     n_pending_pages == 0, eliminate the pending-list TOAST buffer storm under
//     both force_custom_plan and force_generic_plan, preserve 0/0 EXCEPT ALL
//     result equivalence, and record 500-row batch write-tax latencies.
func TestAnchorTrgmFastupdatePendingListStormLiveProof(t *testing.T) {
	ctx, database := openAnchorTrgmLiveDB(t)

	// 1. Verify migration 406 reloptions on migrated schema + seeded violation guard.
	if v := anchorTrgmFastupdateViolation(anchorTrgmReloptions(t, ctx, database)); v != "" {
		t.Fatalf("migrated schema violation: %s", v)
	}
	if anchorTrgmFastupdateViolation("") == "" || anchorTrgmFastupdateViolation("fastupdate=on") == "" {
		t.Fatal("seeded violation accepted: anchorTrgmFastupdateViolation failed to reject missing/on fastupdate")
	}

	if _, err := database.ExecContext(ctx, `ALTER TABLE fact_records_code SET (autovacuum_enabled = false)`); err != nil {
		t.Fatalf("disable autovacuum on fact_records_code: %v", err)
	}

	baseAt := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	seedAnchorBaseCorpus(t, ctx, database, baseAt)
	if pages := anchorTrgmPendingPages(t, ctx, database); pages != 0 {
		t.Fatalf("post-seed pending pages under fastupdate=off = %d, want 0", pages)
	}

	zeroTerms := []string{"%nonexistent-zz-anchor-99999%"}
	matchTerms := []string{
		"%new-payments-svc%", "%kind: application%",
		`%"artifact_type": "argocd"%`, `%"flux_git_repositories": [{%`,
	}
	const (
		zeroArgSQL  = `ARRAY['%nonexistent-zz-anchor-99999%']::text[]`
		matchArgSQL = `ARRAY['%new-payments-svc%','%kind: application%','%"artifact_type": "argocd"%','%"flux_git_repositories": [{%']::text[]`
	)

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	type probeKey struct{ probe, mode string }
	probes := []struct{ name, argSQL string }{
		{"zero_match", zeroArgSQL},
		{"matching", matchArgSQL},
	}
	modes := []string{"force_custom_plan", "force_generic_plan"}
	runProbes := func(stage string, pending int) map[probeKey]explainMetrics {
		out := make(map[probeKey]explainMetrics, 4)
		for _, p := range probes {
			for _, mode := range modes {
				m := explainAnchorProbe(t, ctx, conn, stage+"_"+p.name, mode, p.argSQL)
				out[probeKey{p.name, mode}] = m
				t.Logf("%-5s probe=%-10s mode=%-18s pending_pages=%d exec_ms=%.3f shared_hit=%d shared_read=%d shared_total=%d",
					stage, p.name, mode, pending, m.execMS, m.sharedHit, m.sharedRead, m.sharedTotal)
			}
		}
		return out
	}

	// 2. RED (fastupdate = on): reset fastupdate, insert 3x500 TOASTed rows with
	// NO VACUUM, measure write-tax, pending pages, and EXPLAIN metrics.
	if _, err := database.ExecContext(ctx, `ALTER INDEX `+anchorTrgmIdxName+` RESET (fastupdate)`); err != nil {
		t.Fatalf("reset fastupdate on %s: %v", anchorTrgmIdxName, err)
	}
	if opts := anchorTrgmReloptions(t, ctx, database); strings.Contains(opts, "fastupdate=off") {
		t.Fatalf("RED setup failed: reloptions still contains fastupdate=off (%q)", opts)
	}
	onBatchDur := make([]time.Duration, 0, anchorWriteBatchCount)
	onBatchPages := make([]int, 0, anchorWriteBatchCount)
	for b := 0; b < anchorWriteBatchCount; b++ {
		d := insertToastedAnchorBatch(t, ctx, database, "red-on", b, baseAt.Add(time.Duration(10+b)*time.Minute))
		p := anchorTrgmPendingPages(t, ctx, database)
		onBatchDur, onBatchPages = append(onBatchDur, d), append(onBatchPages, p)
		t.Logf("WRITE fastupdate=on  batch=%d rows=%d dur=%s n_pending_pages=%d", b+1, anchorWriteBatchSize, d.Round(time.Millisecond), p)
	}
	assertBatchExternallyToasted(t, ctx, database, "red-on", anchorWriteBatchCount*anchorWriteBatchSize)
	redPending := anchorTrgmPendingPages(t, ctx, database)
	if redPending <= 0 {
		t.Fatalf("RED not reproduced: n_pending_pages = %d after %d TOASTed rows under fastupdate=on, want > 0",
			redPending, anchorWriteBatchCount*anchorWriteBatchSize)
	}
	redMetrics := runProbes("red", redPending)
	redZeroIDs := runAnchorProbeIDs(t, ctx, database, zeroTerms)
	redMatchIDs := runAnchorProbeIDs(t, ctx, database, matchTerms)
	if len(redZeroIDs) != 0 {
		t.Fatalf("RED zero-match returned %d rows (%v), want 0", len(redZeroIDs), redZeroIDs)
	}
	wantMatchIDs := []string{"match-alias-1", "match-alias-2", "match-marker-app", "match-marker-argo", "match-marker-flux"}
	if !slices.Equal(redMatchIDs, wantMatchIDs) {
		t.Fatalf("RED matching returned %v, want %v", redMatchIDs, wantMatchIDs)
	}

	// 3. GREEN (fastupdate = off, migration 406): set fastupdate=off, drain the
	// pending list, insert matching 3x500 TOASTed batches, assert n_pending_pages=0,
	// re-run all 4 probes, and prove 0/0 EXCEPT ALL equivalence.
	if _, err := database.ExecContext(ctx, `ALTER INDEX fact_records_anchor_payload_trgm_idx SET (fastupdate = off)`); err != nil {
		t.Fatalf("apply migration 406: %v", err)
	}
	cleanStart := time.Now()
	if _, err := database.ExecContext(ctx, `SELECT gin_clean_pending_list($1::regclass)`, anchorTrgmIdxName); err != nil {
		t.Fatalf("clean pending list: %v", err)
	}
	cleanDur := time.Since(cleanStart)
	t.Logf("CLEAN gin_clean_pending_list(%s) flushed %d pending pages in %s", anchorTrgmIdxName, redPending, cleanDur.Round(time.Millisecond))
	if v := anchorTrgmFastupdateViolation(anchorTrgmReloptions(t, ctx, database)); v != "" {
		t.Fatalf("GREEN reloptions check failed: %s", v)
	}
	if pages := anchorTrgmPendingPages(t, ctx, database); pages != 0 {
		t.Fatalf("GREEN pending pages after gin_clean_pending_list = %d, want 0", pages)
	}
	offBatchDur := make([]time.Duration, 0, anchorWriteBatchCount)
	for b := 0; b < anchorWriteBatchCount; b++ {
		d := insertToastedAnchorBatch(t, ctx, database, "green-off", b, baseAt.Add(time.Duration(20+b)*time.Minute))
		p := anchorTrgmPendingPages(t, ctx, database)
		if p != 0 {
			t.Fatalf("GREEN batch %d left n_pending_pages=%d under fastupdate=off, want 0", b+1, p)
		}
		offBatchDur = append(offBatchDur, d)
		t.Logf("WRITE fastupdate=off batch=%d rows=%d dur=%s n_pending_pages=%d", b+1, anchorWriteBatchSize, d.Round(time.Millisecond), p)
	}
	assertBatchExternallyToasted(t, ctx, database, "green-off", anchorWriteBatchCount*anchorWriteBatchSize)
	greenMetrics := runProbes("green", 0)

	for _, p := range probes {
		for _, mode := range modes {
			rm, gm := redMetrics[probeKey{p.name, mode}], greenMetrics[probeKey{p.name, mode}]
			if gm.sharedTotal >= rm.sharedTotal {
				t.Fatalf("%s (%s) did not reduce shared buffers: green=%d red=%d\nRED:\n%s\nGREEN:\n%s",
					p.name, mode, gm.sharedTotal, rm.sharedTotal, rm.plan, gm.plan)
			}
		}
	}
	assertExceptAllZeroIDs(t, ctx, database, "zero_match", redZeroIDs, runAnchorProbeIDs(t, ctx, database, zeroTerms))
	assertExceptAllZeroIDs(t, ctx, database, "matching", redMatchIDs, runAnchorProbeIDs(t, ctx, database, matchTerms))

	var onTotal, offTotal time.Duration
	for i := range anchorWriteBatchCount {
		onTotal += onBatchDur[i]
		offTotal += offBatchDur[i]
	}
	t.Logf("SUMMARY write_tax (%dx%d TOASTed rows): fastupdate=on insert_total=%s (mean=%s, +clean=%s total=%s) pending_after_batch=%v | fastupdate=off total=%s (mean=%s)",
		anchorWriteBatchCount, anchorWriteBatchSize,
		onTotal.Round(time.Millisecond), (onTotal / anchorWriteBatchCount).Round(time.Millisecond),
		cleanDur.Round(time.Millisecond), (onTotal + cleanDur).Round(time.Millisecond), onBatchPages,
		offTotal.Round(time.Millisecond), (offTotal / anchorWriteBatchCount).Round(time.Millisecond))
}
