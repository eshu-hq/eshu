// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// Soak wave helpers for TestSupplyChainImpactWinnersStagingAutovacuumSoakLive
// (see that test's header for the frozen bounds and RED/GREEN invocations).

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// soakReadVacuumStats samples depth, heap, dead tuples, and the daemon's own
// counters for the staging table. It never fails the test itself; the caller
// grades the series against the pre-registered bounds.
func soakReadVacuumStats(t *testing.T, ctx context.Context, database *sql.DB, start time.Time) soakVacuumStats {
	t.Helper()
	var s soakVacuumStats
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_winners_dirty_staging`).Scan(&s.depth); err != nil {
		t.Fatalf("soak read staging depth: %v", err)
	}
	if err := database.QueryRowContext(ctx, `SELECT pg_total_relation_size('supply_chain_impact_winners_dirty_staging')`).Scan(&s.heapBytes); err != nil {
		t.Fatalf("soak read staging heap: %v", err)
	}
	if err := database.QueryRowContext(ctx, `SELECT n_dead_tup, last_autovacuum, autovacuum_count FROM pg_stat_user_tables WHERE relname = 'supply_chain_impact_winners_dirty_staging'`).Scan(&s.deadTup, &s.lastVacuum, &s.vacCount); err != nil {
		t.Fatalf("soak read vacuum stats: %v", err)
	}
	s.elapsed = time.Since(start)
	return s
}

// soakSetupScope creates one conflict domain (scope, generation, claimed work
// item) for a wave. Scope rows carry a NULL active generation so the
// activation capture trigger stages nothing.
func soakSetupScope(t *testing.T, ctx context.Context, database *sql.DB, wave, scope int) (scopeID, genID, itemID string, claimedAt time.Time) {
	t.Helper()
	scopeID = fmt.Sprintf("scope:soak:%d:%d", wave, scope)
	genID = fmt.Sprintf("gen:soak:%d:%d", wave, scope)
	itemID = fmt.Sprintf("item:soak:%d:%d", wave, scope)
	claimedAt = time.Now().UTC()
	if _, err := database.ExecContext(ctx, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1, 'test', 'test', 'test', 'test', 'test', now(), now(), 'active', NULL, '{}')`, scopeID); err != nil {
		t.Fatalf("soak setup scope %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		VALUES ($1, $2, 'test', now(), now(), 'active', '{}')`, genID, scopeID); err != nil {
		t.Fatalf("soak setup generation %s: %v", genID, err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO fact_work_items
		(work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, lease_owner, claim_until, last_attempt_at, created_at, updated_at, payload)
		VALUES ($1, $2, $3, 'reducer', 'supply_chain_impact', 'claimed', 1, 'soak', now() + interval '10 minutes', $4, now(), now(), '{}')`,
		itemID, scopeID, genID, claimedAt); err != nil {
		t.Fatalf("soak setup work item %s: %v", itemID, err)
	}
	return scopeID, genID, itemID, claimedAt
}

// soakPayloadFor builds the finding payload the production writer stores.
func soakPayloadFor(t *testing.T, pkg string) string {
	t.Helper()
	doc, err := json.Marshal(map[string]string{
		"package_id": pkg, "repository_id": "repo:soak",
		"subject_digest": "digest:soak", "cve_id": "CVE-2026-1110", "advisory_id": "CVE-2026-1110",
	})
	if err != nil {
		t.Fatalf("soak marshal finding payload: %v", err)
	}
	return string(doc)
}

// soakRunPass executes one production-shape writer transaction: conflict-domain
// lock, finding upsert, capture, owed marker, replace-set retract. No retry:
// any error, including 40P01, fails the gate loudly. It returns the staged
// mark count (fact_upsert captures plus fact_retract marks).
func soakRunPass(t *testing.T, ctx context.Context, database *sql.DB, failed *atomic.Int64, w int, token int64, scopeID, genID, itemID string, claimedAt time.Time, hot []string, tail []string) int64 {
	t.Helper()
	isDeadlock := func(err error) bool {
		return err != nil && (strings.Contains(err.Error(), "40P01") ||
			strings.Contains(err.Error(), "deadlock detected"))
	}
	abort := func(step string, err error) int64 {
		if isDeadlock(err) {
			t.Errorf("soak writer txn hit a lock-order cycle (40P01) at %s: %v", step, err)
		}
		failed.Add(1)
		return 0
	}
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return abort("begin", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	lockKey := facts.ReducerSupplyChainImpactFindingFactKind + "\x1f" + scopeID + "\x1f" + genID
	if _, err := tx.ExecContext(ctx, landingInterleaveLockSQL, lockKey); err != nil {
		return abort("conflict-domain lock", err)
	}
	now := time.Now().UTC()
	pkgs := append(append([]string{}, hot...), tail...)
	rows := make([]factwrite.VersionedRow, 0, len(pkgs))
	keep := make([]string, 0, len(pkgs))
	for i, pkg := range pkgs {
		factID := fmt.Sprintf("fact:soak:%s:%d:%d", scopeID, token, i)
		keep = append(keep, factID)
		rows = append(rows, factwrite.VersionedRow{
			FactID: factID, ScopeID: scopeID, GenerationID: genID,
			FactKind:      facts.ReducerSupplyChainImpactFindingFactKind,
			StableFactKey: factID, SchemaVersion: facts.ReducerDerivedSchemaVersionV1,
			CollectorKind: "test", SourceConfidence: "high", SourceSystem: "test",
			SourceFactKey: factID, ObservedAt: now, IngestedAt: now,
			IsTombstone: false, Payload: soakPayloadFor(t, pkg), FencingToken: token,
		})
	}
	if err := factwrite.BatchInsertVersionedFacts(ctx, tx, rows); err != nil {
		return abort("finding upsert", err)
	}
	repos := make([]string, len(pkgs))
	digests := make([]string, len(pkgs))
	cves := make([]string, len(pkgs))
	for i := range pkgs {
		repos[i], digests[i], cves[i] = "repo:soak", "digest:soak", "CVE-2026-1110"
	}
	res, err := tx.ExecContext(ctx, captureWinnersDirtyFactsSQL, pkgs, repos, digests, cves, cves)
	if err != nil {
		return abort("capture", err)
	}
	upsertMarks, err := res.RowsAffected()
	if err != nil {
		return abort("count capture", err)
	}
	owed, err := tx.ExecContext(ctx, supplyfanout.MarkSupplyChainImpactFanOutOwedQuery, itemID, "soak", claimedAt)
	if err != nil {
		return abort("publish owed marker", err)
	}
	if n, err := owed.RowsAffected(); err != nil || n != 1 {
		return abort("publish owed marker", fmt.Errorf("owed marker touched %d rows, err %v", n, err))
	}
	// The retract CTE returns (tombstoned, marked); only the staged marks
	// feed conservation.
	var tombstoned, retractMarks int64
	if err := tx.QueryRowContext(ctx, landingInterleaveRetractSQL,
		facts.ReducerSupplyChainImpactFindingFactKind, scopeID, genID, keep, token).Scan(&tombstoned, &retractMarks); err != nil {
		return abort("retract", err)
	}
	_ = tombstoned
	if err := tx.Commit(); err != nil {
		if isDeadlock(err) {
			t.Errorf("soak writer txn commit hit a lock-order cycle (40P01): %v", err)
		}
		failed.Add(1)
		return 0
	}
	committed = true
	return upsertMarks + retractMarks
}

// soakDrainWave collapses staging until the worker reports no rows, bounded
// by soakDrainLimit. Any leftover row after the bound KILLs the soak.
func soakDrainWave(t *testing.T, ctx context.Context, database *sql.DB, wave int) {
	t.Helper()
	for i := 0; i < soakDrainLimit; i++ {
		tx, err := (SQLDB{DB: database}).Begin(ctx)
		if err != nil {
			t.Fatalf("soak wave %d begin drain: %v", wave, err)
		}
		outcome, err := collapseWinnersStaging(ctx, tx, 0)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("soak wave %d drain: %v", wave, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("soak wave %d commit drain: %v", wave, err)
		}
		if !outcome.Split && outcome.Rows == 0 {
			return
		}
	}
	t.Fatalf("soak wave %d: staging did not drain after %d collapses", wave, soakDrainLimit)
}

// soakCanary runs the unchanged-code contended-upsert cell the quiet lane
// uses: 4 writers sharing 162 hot keys. It returns the 4-writer p95.
func soakCanary(t *testing.T, ctx context.Context, database *sql.DB) time.Duration {
	t.Helper()
	const writers, iters = 4, 25
	keys := make([]string, 0, hotkeyShimHotKeys)
	for g := 0; g < hotkeyShimHotKeys; g++ {
		keys = append(keys, fmt.Sprintf("pkg:soak-canary:%03d", g))
	}
	repos := make([]string, len(keys))
	digests := make([]string, len(keys))
	cves := make([]string, len(keys))
	for i := range keys {
		repos[i], digests[i], cves[i] = "repo:soak-canary", "digest:soak-canary", "CVE-2026-1111"
	}
	var mu sync.Mutex
	var durs []time.Duration
	var failed atomic.Int64
	var workers sync.WaitGroup
	start := make(chan struct{})
	for w := 0; w < writers; w++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			for i := -2; i < iters; i++ {
				begin := time.Now()
				_, err := database.ExecContext(ctx, hotkeyShimDirectUpsertSQL, keys, repos, digests, cves, cves)
				elapsed := time.Since(begin)
				if err != nil {
					failed.Add(1)
					return
				}
				if i >= 0 {
					mu.Lock()
					durs = append(durs, elapsed)
					mu.Unlock()
				}
			}
		}()
	}
	close(start)
	workers.Wait()
	if failed.Load() != 0 {
		t.Fatalf("soak canary VOID: %d accessor(s) failed; the host or database is unfit, no numbers published", failed.Load())
	}
	return winnersDirtyLatencyPercentile(durs, 0.95)
}

const (
	hotkeyShimHotKeys   = 162
	hotkeyShimTailKeys  = 18
	hotkeyShimStmtKeys  = hotkeyShimHotKeys + hotkeyShimTailKeys
	hotkeyShimWaveMarks = 150

	// hotkeyShimCollapseStatementsPerWave is the amortization denominator:
	// one wave (162 keys x 150 marks) is the staged output of 150
	// full-statement mark rounds, so each statement carries
	// collapseP95/150 of collapse cost.
	hotkeyShimCollapseStatementsPerWave = 150
	hotkeyShimCollapseSamples           = 11

	hotkeyShimMaxStagingToUpsertRatio = 0.80
	hotkeyShimStagingEnvelope         = 3410 * time.Microsecond
)

// hotkeyShimStagingDDL is session scratch, not production DDL: a TEMP table
// with no constraints and no indexes, so inserts take no row locks and never
// wait on each other. Created once per pinned session (database/sql Conn).
// IF NOT EXISTS plus an explicit TRUNCATE after creation: database/sql
// Conn.Close returns the session to the pool without ending it, so a reused
// pooled session may already carry this table (with rows) from an earlier
// stratum; bare CREATE would fail with 42P07 and stale rows would pollute
// the sample.
const hotkeyShimStagingDDL = `
CREATE TEMPORARY TABLE IF NOT EXISTS winners_staging_shim_hotkey (
    kind TEXT NOT NULL,
    source TEXT NOT NULL,
    package_id TEXT,
    repository_id TEXT,
    subject_digest TEXT,
    c0 TEXT,
    advisory_id TEXT,
    captured_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
)
`

// hotkeyShimStagingInsertSQL mirrors the shipped capture statement's unnest
// shape (same caller arrays, same row width) minus everything that makes the
// capture wait: no ORDER BY (heap order is irrelevant without locks), no
// ON CONFLICT (no arbiter, no version bump).
const hotkeyShimStagingInsertSQL = `
INSERT INTO winners_staging_shim_hotkey
    (kind, source, package_id, repository_id, subject_digest, c0, advisory_id)
SELECT 'fact', 'fact_upsert', package_id, repository_id, subject_digest, c0, advisory_id
FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[])
     AS ident(package_id, repository_id, subject_digest, c0, advisory_id)
`

// hotkeyShimDirectUpsertSQL is the frozen pre-#10837-direction-C capture
// statement: the K-ordered versioned upsert the "upsert" cell times as the
// contended baseline. Production no longer ships it (every capture owner
// stages now), but the freeze keeps the shim's theory comparison — staging
// plain INSERT vs contended upsert over the same shared hot-key shape —
// re-runnable on one host in one run. It targets the versioned log the
// direction-C collapse merges into, and it must stay byte-identical to the
// retired statement: a drift here silently redefines the baseline.
const hotkeyShimDirectUpsertSQL = `
INSERT INTO supply_chain_impact_winners_dirty_log
    (kind, source, package_id, repository_id, subject_digest, c0, advisory_id)
SELECT 'fact', 'fact_upsert', package_id, repository_id, subject_digest, c0, advisory_id
FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[])
     AS ident(package_id, repository_id, subject_digest, c0, advisory_id)
ORDER BY package_id, repository_id, subject_digest, c0, advisory_id
ON CONFLICT (package_id, repository_id, subject_digest, c0, advisory_id) WHERE kind = 'fact'
DO UPDATE SET dirty_version = supply_chain_impact_winners_dirty_log.dirty_version + 1
`

// hotkeyShimCollapseSQL is the collapse operator the theory needs: one pass
// over the staged wave, key-ordered (the merge into the dirty log keeps the
// shipped K order), carrying the conservation inputs per key (mark count for
// dirty_version += count, earliest stamp for captured_at preservation).
const hotkeyShimCollapseSQL = `
SELECT package_id, repository_id, subject_digest, c0, advisory_id,
       count(*)::bigint AS marks, min(captured_at) AS first_mark
FROM winners_staging_shim_hotkey
GROUP BY package_id, repository_id, subject_digest, c0, advisory_id
ORDER BY package_id, repository_id, subject_digest, c0, advisory_id
`

// hotkeyShimSeedSQL plants the shared hot shape: 162 hot keys every writer
// marks plus each writer's private tail, so the upsert cell measures
// steady-state version bumps with no insert/update mix variance.
const hotkeyShimSeedSQL = `
INSERT INTO supply_chain_impact_winners_dirty_log
    (kind, source, package_id, repository_id, subject_digest, c0, advisory_id)
SELECT 'fact', 'fact_upsert', 'pkg:hotkey:' || lpad(g::text, 3, '0'),
    'repo:hotkey', 'digest:hotkey', 'CVE-2026-0001', 'CVE-2026-0001'
FROM generate_series(0, 161) AS g
`

const landingInterleaveRetractSQL = `
WITH retracted AS (
    UPDATE fact_records
    SET is_tombstone = TRUE,
        fencing_token = $5
    WHERE fact_kind = $1
      AND scope_id = $2
      AND generation_id = $3
      AND is_tombstone = FALSE
      AND fact_id NOT IN (SELECT unnest($4::text[]))
      AND fencing_token <= $5
    RETURNING
        COALESCE(payload->>'package_id', '') AS package_id,
        COALESCE(payload->>'repository_id', '') AS repository_id,
        COALESCE(payload->>'subject_digest', '') AS subject_digest,
        COALESCE(NULLIF(payload->>'cve_id', ''), NULLIF(payload->>'advisory_id', ''), '') AS c0,
        COALESCE(payload->>'advisory_id', '') AS advisory_id
),
ordered AS (
    SELECT DISTINCT package_id, repository_id, subject_digest, c0, advisory_id
    FROM retracted
    ORDER BY package_id, repository_id, subject_digest, c0, advisory_id
),
upserted AS (
    INSERT INTO supply_chain_impact_winners_dirty_staging
        (kind, source, package_id, repository_id, subject_digest, c0, advisory_id)
    SELECT 'fact', 'fact_retract', package_id, repository_id, subject_digest, c0, advisory_id
    FROM ordered
    RETURNING 1
)
SELECT (SELECT count(*) FROM retracted) AS tombstoned,
       (SELECT count(*) FROM upserted) AS marked
`

const landingInterleaveLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`

func winnersStagingDepthOf(t *testing.T, ctx context.Context, q *sql.DB) int64 {
	t.Helper()
	var n int64
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_winners_dirty_staging`).Scan(&n); err != nil {
		t.Fatalf("read staging depth: %v", err)
	}
	return n
}

func winnersLogVersionsOf(t *testing.T, ctx context.Context, q *sql.DB) (versions, depth int64) {
	t.Helper()
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(sum(dirty_version), 0), count(*) FROM supply_chain_impact_winners_dirty_log`).Scan(&versions, &depth); err != nil {
		t.Fatalf("read log versions: %v", err)
	}
	return versions, depth
}

func winnersSettleGateDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()

	if os.Getenv("ESHU_POSTGRES_TEST_DSN") == "" {
		if os.Getenv("ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF") == "1" {
			t.Fatal("ESHU_POSTGRES_TEST_DSN is unset with ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF=1: the #10827 settle gate would skip")
		}
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the #10827 settle deadlock gate on a disposable database")
	}
	ctx, database := postgresproof.OpenDisposableDatabase(t,
		os.Getenv("ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN"),
		os.Getenv("ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE"),
		10*time.Minute)
	if err := ApplyBootstrap(ctx, SQLDB{DB: database}); err != nil {
		t.Fatalf("ApplyBootstrap(): %v", err)
	}
	for _, shim := range []string{
		winnersR2SettleShimColumnSQL,
		winnersR2SettleShimFactKeySQL,
		winnersR2SettleShimScopeKeySQL,
	} {
		if _, err := database.ExecContext(ctx, shim); err != nil {
			t.Fatalf("R2 schema shim: %v\n%s", err, shim)
		}
	}
	return ctx, database
}

func winnersDirtyLatencyPercentile(durs []time.Duration, p float64) time.Duration {
	if len(durs) == 0 {
		return 0
	}
	cp := append([]time.Duration(nil), durs...)
	slices.Sort(cp)
	i := int(math.Ceil(p*float64(len(cp)))) - 1
	if i < 0 {
		i = 0
	}
	if i >= len(cp) {
		i = len(cp) - 1
	}
	return cp[i]
}

const winnersR2SettleShimColumnSQL = `
ALTER TABLE supply_chain_impact_winners_dirty_log
    ADD COLUMN IF NOT EXISTS dirty_version BIGINT NOT NULL DEFAULT 1
`

const winnersR2SettleShimFactKeySQL = `
CREATE UNIQUE INDEX IF NOT EXISTS supply_chain_impact_winners_dirty_log_fact_key_uniq
    ON supply_chain_impact_winners_dirty_log (package_id, repository_id, subject_digest, c0, advisory_id)
    WHERE kind = 'fact'
`

const winnersR2SettleShimScopeKeySQL = `
CREATE UNIQUE INDEX IF NOT EXISTS supply_chain_impact_winners_dirty_log_scope_key_uniq
    ON supply_chain_impact_winners_dirty_log (scope_id, generation_id)
    WHERE kind = 'scope'
`
