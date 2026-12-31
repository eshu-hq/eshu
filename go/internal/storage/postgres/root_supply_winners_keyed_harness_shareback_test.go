// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	supplyadvisory "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/advisory"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// root_supply_winners_keyed_harness_shareback_test.go holds copies of the
// keyed winners harness helpers that root-retained proofs still share
// after the winners proofs moved to supply/winners; the originals live
// there.

func chunkedDrain(h *keyedHarness) []supplychaincore.SupplyChainImpactWinnersResweep {
	h.t.Helper()
	var ticks []supplychaincore.SupplyChainImpactWinnersResweep
	for range 50 {
		if h.pendingDepth() == 0 {
			return ticks
		}
		ticks = append(ticks, chunkedTick(h))
	}
	h.t.Fatalf("dirty backlog never drained after 50 chunked ticks (depth %d)", h.pendingDepth())
	return ticks
}

func chunkedTick(h *keyedHarness) supplychaincore.SupplyChainImpactWinnersResweep {
	h.t.Helper()
	result, err := h.store.ResweepWinnersKeyed(h.ctx)
	if err != nil || result.Skipped {
		h.t.Fatalf("chunked keyed resweep = %+v, %v", result, err)
	}
	return result
}

func completeKeyPresenceFillMarkerForTop1(t *testing.T, h *keyedHarness) {
	t.Helper()
	h.exec(`INSERT INTO supply_chain_impact_finding_supports_backfill AS b
(marker_name, contract_version, completed_at) VALUES ($1, $2, now())
ON CONFLICT (marker_name) DO UPDATE SET completed_at = EXCLUDED.completed_at,
contract_version = EXCLUDED.contract_version`,
		supplyadvisory.SupplyChainImpactKnownExploitedFillMarker, supplyadvisory.SupplyChainImpactKnownExploitedFillContractVersion)
}

func fullSweepAssertHealed(t *testing.T, h *keyedHarness, label string) {
	t.Helper()
	if f, r, stored, oracle := fullSupportsExceptAll(t, h.ctx, h.db, label); f != 0 || r != 0 || stored != oracle {
		t.Fatalf("%s: supports-minus-stored=%d stored-minus-supports=%d stored=%d oracle=%d, want 0/0 and equal counts",
			label, f, r, stored, oracle)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_materialization WHERE contract_version = $1`,
		winners.SupplyChainImpactWinnersContractVersion); n != 1 {
		t.Fatalf("%s: contract not stamped at version %d", label, winners.SupplyChainImpactWinnersContractVersion)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_full_sweep WHERE s_start IS NOT NULL`); n != 0 {
		t.Fatalf("%s: a sweep is still running after the full", label)
	}
	if n := h.count(`SELECT count(*) FROM supply_chain_impact_winners_full_sweep WHERE last_full_completed_at IS NOT NULL`); n != 1 {
		t.Fatalf("%s: no completed bounded sweep is recorded; the full did not run as the sweep", label)
	}
}

func fullSweepOpenGate(t *testing.T, h *keyedHarness, completedAt time.Time) {
	t.Helper()
	openWinnersSupportsGateLive(t, h.ctx, h.db, completedAt)
	fullSweepRequireGateOpen(t, h)
}

func fullSweepRowState(t *testing.T, h *keyedHarness) (fullID int64, running bool, reason string, batches int64, cursorNull bool) {
	t.Helper()
	if err := h.db.QueryRowContext(h.ctx, `SELECT full_id, s_start IS NOT NULL, COALESCE(reason, ''), batches_done, cursor_package_id IS NULL
FROM supply_chain_impact_winners_full_sweep WHERE singleton = 1`).Scan(&fullID, &running, &reason, &batches, &cursorNull); err != nil {
		t.Fatalf("read sweep row: %v", err)
	}
	return fullID, running, reason, batches, cursorNull
}

func keyedFinding(cve, pkg string, priority int) supplychaincore.SupplyChainImpactFinding {
	return supplychaincore.SupplyChainImpactFinding{
		CVEID: cve, PackageID: pkg, Ecosystem: "npm", ObservedVersion: "1.0.0",
		MatchReason: "npm_semver_affected_range", Status: supplychaincore.SupplyChainImpactAffectedExact,
		Confidence: "exact", RepositoryID: "repo-9805", PriorityScore: priority, CanonicalWrites: 1,
		EvidenceFactIDs: []string{"cve-evidence"},
	}
}

func keyedHarnessStore(db *sql.DB) winners.SupplyChainImpactWinnersStore {
	store := winners.NewSupplyChainImpactWinnersStore(postgres.SQLDB{DB: db})
	store.MaxKeyFraction = 1000
	return store
}

var keyedNow = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)

func newKeyedHarness(t *testing.T, proof string) *keyedHarness {
	t.Helper()
	_ = supplyChainImpactLiveDSN(t, proof)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	db := openAdvisorySuppressionIsolatedDB(t)
	return &keyedHarness{
		t: t, ctx: ctx, db: db,
		store: keyedHarnessStore(db),
		writer: supplychaincore.PostgresSupplyChainImpactWriter{
			DB:  winners.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}},
			Now: func() time.Time { return keyedNow },
		},
		clock: keyedNow,
	}
}

const scannedBudgetScannedPerIdent = 2 * scannedBudgetKeptPerIdent

func seedScannedBudgetBacklog(h *keyedHarness, keys int) (kept, scanned int64) {
	h.t.Helper()
	for j := 0; j < keys; j++ {
		cve := fmt.Sprintf("CVE-2026-BUDGET-%03d", j)
		pkg := fmt.Sprintf("pkg:npm/budget-%03d", j)
		for i := 0; i < scannedBudgetKeptPerIdent; i++ {
			scope := fmt.Sprintf("vuln-intel://budget/%03d/%03d", j, i)
			gen0, gen1 := scope+"/g0", scope+"/g1"
			h.seedScope(scope, gen0)
			h.write(scope, gen0, keyedFinding(cve, pkg, i))
			h.addGeneration(scope, gen1, "pending")
			h.activate(scope, gen0, gen1)
			h.write(scope, gen1, keyedFinding(cve, pkg, i))
		}
	}
	// The operator arm rides the differential: its payload carries no
	// package keys, so its dirty row expands to the NULL-tuple identifier.
	// Under the strict probe that identifier matched zero rows; under the
	// ruled #11691 leniency the operator row matches its own NULL-tuple
	// identifier (missing keys read as ''), so the drain keeps and scans
	// exactly one copy more. The budget itself is unchanged: every tick
	// still holds at or under it, only the drain totals move by one.
	h.seedOperator("scanned-budget-op-g0", "", map[string]map[string]any{
		"scanned-budget-op-1": {"action": "suppress", "cve_id": "CVE-2026-BUDGET-000"},
	})
	perKey := int64(scannedBudgetKeptPerIdent)
	return perKey*int64(keys) + 1, 2*perKey*int64(keys) + 1
}

func fullSupportsExceptAll(t *testing.T, ctx context.Context, db *sql.DB, label string) (forward, reverse, stored, oracle int64) {
	t.Helper()
	// One materialization per call: a phase that asserts twice in a row
	// must not see the previous call's table (same session, same name).
	if _, err := db.ExecContext(ctx, `DROP TABLE IF EXISTS supports_now`); err != nil {
		t.Fatalf("%s drop stale supports winners: %v", label, err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TEMP TABLE supports_now AS `+WinnerSelectFromSupportsSQLForTest); err != nil {
		t.Fatalf("%s materialize supports winners: %v", label, err)
	}
	defer func() {
		if _, err := db.ExecContext(ctx, `DROP TABLE supports_now`); err != nil {
			t.Fatalf("%s drop supports_now: %v", label, err)
		}
	}()
	count := func(query string) int64 {
		t.Helper()
		var n int64
		if err := db.QueryRowContext(ctx, query).Scan(&n); err != nil {
			t.Fatalf("%s count: %v", label, err)
		}
		return n
	}
	cols := fullDiffTextList("supports_now")
	storedCols := fullDiffTextList("supply_chain_impact_canonical_winners")
	forward = count(`SELECT count(*) FROM ((SELECT ` + cols + ` FROM supports_now) EXCEPT ALL (SELECT ` + storedCols + ` FROM supply_chain_impact_canonical_winners)) AS d`)
	reverse = count(`SELECT count(*) FROM ((SELECT ` + storedCols + ` FROM supply_chain_impact_canonical_winners) EXCEPT ALL (SELECT ` + cols + ` FROM supports_now)) AS d`)
	stored = count(`SELECT count(*) FROM supply_chain_impact_canonical_winners`)
	oracle = count(`SELECT count(*) FROM supports_now`)
	t.Logf("%s differential: supports-minus-stored=%d stored-minus-supports=%d stored=%d supports=%d",
		label, forward, reverse, stored, oracle)
	return forward, reverse, stored, oracle
}

func fullSweepRequireGateOpen(t *testing.T, h *keyedHarness) {
	t.Helper()
	gate, err := h.store.WinnersSupportsGate(h.ctx)
	if err != nil || !gate.Ready {
		t.Fatalf("supports gate = %+v, %v; the sweep fixture needs it open", gate, err)
	}
}

type keyedHarness struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	store  winners.SupplyChainImpactWinnersStore
	writer supplychaincore.PostgresSupplyChainImpactWriter
	clock  time.Time
}

func openWinnersSupportsGateLive(t *testing.T, ctx context.Context, database *sql.DB, completedAt time.Time) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at)
VALUES ($1, $2, $3)
ON CONFLICT (marker_name) DO UPDATE SET completed_at = EXCLUDED.completed_at, contract_version = EXCLUDED.contract_version`,
		supplyimpact.SupplyChainImpactSupportsBackfillMarker, fanout.SupplyChainImpactSupportsContractVersion, completedAt); err != nil {
		t.Fatalf("complete the supports marker: %v", err)
	}
}

const scannedBudgetKeptPerIdent = 120

func winnersLiveExec(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) {
	t.Helper()
	run := func() {
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec %q: %v", query, err)
		}
	}
	// A raw write of a finding fact is a plant of frozen history; the trigger is disabled
	// for that statement only (the code under test, the writer and the maintainer, runs armed).
	if winnersLiveFactWrite.MatchString(query) {
		postgresproof.SeedFindingFacts(t, db, run)
	} else {
		run()
	}
	if strings.Contains(query, "fact_records") {
		winnersLiveSyncSupports(t, ctx, db)
	}
}

func (h *keyedHarness) exec(query string, args ...any) {
	h.t.Helper()
	winnersLiveExec(h.t, h.ctx, h.db, query, args...)
}

func (h *keyedHarness) syncSupports() {
	h.t.Helper()
	if err := ProofSyncSupportsFromFacts(h.ctx, postgres.SQLDB{DB: h.db}); err != nil {
		h.t.Fatalf("sync supports from facts: %v", err)
	}
}

func (h *keyedHarness) count(query string, args ...any) int {
	h.t.Helper()
	var n int
	if err := h.db.QueryRowContext(h.ctx, query, args...).Scan(&n); err != nil {
		h.t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func (h *keyedHarness) dirtyDepth() int {
	h.t.Helper()
	return h.count(`SELECT count(*) FROM supply_chain_impact_winners_dirty_log`)
}

func (h *keyedHarness) stagingDepth() int {
	h.t.Helper()
	return h.count(`SELECT count(*) FROM supply_chain_impact_winners_dirty_staging`)
}

func (h *keyedHarness) pendingDepth() int {
	h.t.Helper()
	return h.dirtyDepth() + h.stagingDepth()
}

func (h *keyedHarness) seedScope(scope, generation string) {
	h.t.Helper()
	h.exec(`
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload, active_generation_id)
VALUES ($1, 'vulnerability_intelligence', 'synthetic', $1, 'synthetic', $1, $2, $2, 'active', '{}'::jsonb, NULL)`, scope, keyedNow)
	h.addGeneration(scope, generation, "active")
	h.exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scope, generation)
}

func (h *keyedHarness) addGeneration(scope, generation, status string) {
	h.t.Helper()
	h.exec(`
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3::timestamptz, $3::timestamptz, $4::text, CASE WHEN $4::text = 'pending' THEN NULL ELSE $3::timestamptz END, '{}'::jsonb)`,
		generation, scope, keyedNow, status)
}

func (h *keyedHarness) activate(scope, from, to string) {
	h.t.Helper()
	h.flip(scope, from, to, ActivationPointerMoveSQLForTest)
}

func (h *keyedHarness) flip(scope, from, to, pointerSQL string) {
	h.t.Helper()
	tx, err := h.db.BeginTx(h.ctx, nil)
	if err != nil {
		h.t.Fatalf("begin activation: %v", err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE scope_generations SET status = 'superseded', superseded_at = now() WHERE scope_id = $1 AND generation_id = $2`, []any{scope, from}},
		{`UPDATE scope_generations SET status = 'active', activated_at = now() WHERE scope_id = $1 AND generation_id = $2`, []any{scope, to}},
		{pointerSQL, []any{h.clock, scope, to}},
	} {
		if _, err := tx.ExecContext(h.ctx, q.sql, q.args...); err != nil {
			_ = tx.Rollback()
			h.t.Fatalf("activation statement %q: %v", q.sql, err)
		}
	}
	if err := tx.Commit(); err != nil {
		h.t.Fatalf("commit activation: %v", err)
	}
}

func (h *keyedHarness) write(scope, generation string, findings ...supplychaincore.SupplyChainImpactFinding) supplychaincore.SupplyChainImpactWriteResult {
	h.t.Helper()
	result, err := h.writer.WriteSupplyChainImpactFindings(h.ctx, supplychaincore.SupplyChainImpactWrite{
		IntentID: "intent-9805", ScopeID: scope, GenerationID: generation,
		SourceSystem: "vulnerability_intelligence", Cause: "9805 live proof",
		Findings: findings, FencingToken: keyedFenceTokens.Add(1),
	})
	if err != nil {
		h.t.Fatalf("write %s/%s: %v", scope, generation, err)
	}
	return result
}

func (h *keyedHarness) seedOperator(generation string, from string, payloads map[string]map[string]any) {
	h.t.Helper()
	h.writeOperator(generation, from, payloads)
}

func (h *keyedHarness) writeOperator(generation string, from string, payloads map[string]map[string]any) {
	h.t.Helper()
	if from == "" {
		h.exec(`
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload, active_generation_id)
VALUES ($1, 'vulnerability_suppression', 'eshu_policy', $1, 'vulnerability_intelligence', $1, $2, $2, 'active', '{}'::jsonb, NULL)`,
			keyedOperatorScope, keyedNow)
		h.addGeneration(keyedOperatorScope, generation, "active")
	} else {
		h.addGeneration(keyedOperatorScope, generation, "pending")
	}
	for id, payload := range payloads {
		body, err := json.Marshal(payload)
		if err != nil {
			h.t.Fatalf("marshal operator payload: %v", err)
		}
		h.exec(`
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, '1.0.0', 'eshu_policy', $1, now(), now(), false, $5::jsonb)`,
			id+"/"+generation, keyedOperatorScope, generation, facts.ReducerSupplyChainImpactFindingFactKind, string(body))
	}
	// The impact writer writes an operator finding with its support in one
	// transaction; the raw inserts above stand in for that write.
	h.syncSupports()
	if from == "" {
		h.exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, keyedOperatorScope, generation)
		return
	}
	h.activate(keyedOperatorScope, from, generation)
}

func (h *keyedHarness) keyed() supplychaincore.SupplyChainImpactWinnersResweep {
	h.t.Helper()
	result, err := h.store.ResweepWinnersKeyed(h.ctx)
	// A cancelled tick's rollback runs on database/sql's own goroutine and can
	// still hold the single-flight lock for a moment; retry a skip briefly.
	for retry := 0; err == nil && result.Skipped && retry < 100; retry++ {
		time.Sleep(50 * time.Millisecond)
		result, err = h.store.ResweepWinnersKeyed(h.ctx)
	}
	if err != nil || result.Skipped {
		h.t.Fatalf("keyed resweep = %+v, %v", result, err)
	}
	if result.Path != telemetry.SupplyChainImpactWinnersPathKeyed {
		h.t.Fatalf("keyed resweep ran on path %q, want %q (result %+v)", result.Path, telemetry.SupplyChainImpactWinnersPathKeyed, result)
	}
	if depth := h.dirtyDepth(); depth != 0 {
		h.t.Fatalf("dirty log depth after a keyed tick = %d, want 0", depth)
	}
	if staged := h.stagingDepth(); staged != 0 {
		h.t.Fatalf("staging depth after a keyed tick = %d, want the collapse to have drained the queue", staged)
	}
	return result
}

func (h *keyedHarness) assertParity(label string) {
	h.t.Helper()
	before := h.t.Failed()
	winnersLiveAssertEqualsRecompute(h.t, h.ctx, h.db, h.store)
	if !before && h.t.Failed() {
		h.t.Fatalf("%s: the keyed table differs from a fresh recompute", label)
	}
}

var WinnerSelectFromSupportsSQLForTest = winners.SupplyChainImpactWinnerSelectSQL

func fullDiffTextList(alias string) string {
	cols := make([]string, len(fullDiffWinnerColumns))
	for i, c := range fullDiffWinnerColumns {
		cols[i] = alias + `."` + c + `"::text`
	}
	return strings.Join(cols, ", ")
}

var winnersLiveFactWrite = regexp.MustCompile(`(?i)(INSERT\s+INTO|UPDATE)\s+fact_records\b`)

func winnersLiveSyncSupports(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if err := ProofSyncSupportsFromFacts(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("sync supports from facts: %v", err)
	}
}

var ActivationPointerMoveSQLForTest = projectorqueue.UpdateProjectorScopeGenerationQuery

func ProofSyncSupportsFromFacts(ctx context.Context, database db.ExecQueryer) error {
	beginner, ok := database.(db.Beginner)
	if !ok {
		return errors.New("proof support sync requires a transaction beginner")
	}
	rows, err := database.QueryContext(ctx, supplyChainImpactSupportsProofPairsSQL)
	if err != nil {
		return fmt.Errorf("list scope generations to sync supports for: %w", err)
	}
	type pair struct{ scope, generation string }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.scope, &p.generation); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan scope generation: %w", err)
		}
		pairs = append(pairs, p)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range pairs {
		if err := proofSyncPair(ctx, beginner, p.scope, p.generation); err != nil {
			return err
		}
	}
	return nil
}

var fullDiffWinnerColumns = []string{
	"canonical_key",
	"winner_fact_id", "winner_scope_id", "finding_id", "priority_score",
	"source_count", "impact_status", "ecosystem", "severity_bucket", "repository_id",
	"cve_id", "advisory_id", "package_id", "subject_digest", "image_ref", "priority_bucket",
	"detection_profile", "observed_version", "match_reason", "suppression_state", "suppression_expires_at",
	"service_ids", "workload_ids", "environments", "payload", "source_confidence", "owner_scope_id",
}

var keyedFenceTokens atomic.Int64

const keyedOperatorScope = "operator:vulnerability_suppressions"

func winnersLiveAssertEqualsRecompute(t *testing.T, ctx context.Context, db *sql.DB, store winners.SupplyChainImpactWinnersStore) {
	t.Helper()
	incremental := winnersLiveRead(t, ctx, db)
	winnersLiveExec(t, ctx, db, `DELETE FROM supply_chain_impact_canonical_winners`)
	if got, err := store.ResweepWinners(ctx); err != nil || got.Skipped {
		t.Fatalf("recompute resweep = %+v, %v", got, err)
	}
	fresh := winnersLiveRead(t, ctx, db)
	if len(fresh) != len(incremental) {
		t.Fatalf("fresh recompute has %d winners, incremental table had %d", len(fresh), len(incremental))
	}
	for key, row := range incremental {
		if got, ok := fresh[key]; !ok || got.content != row.content {
			t.Errorf("winner %s differs from a fresh recompute:\nincremental %s\nfresh       %s", key, row.content, got.content)
		}
	}
}

func proofSyncPair(ctx context.Context, beginner db.Beginner, scope, generation string) error {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin proof support sync: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, supplychaincore.SupplyChainImpactConflictDomainLockQuery,
		supplychaincore.SupplyChainImpactConflictDomainKey(scope, generation)); err != nil {
		return fmt.Errorf("lock supply chain impact conflict domain: %w", err)
	}
	if _, err := deleteRetractedSupports(ctx, tx, scope, generation); err != nil {
		return err
	}
	after := ""
	for {
		ids, err := pgshared.QueryBackfillFactIDs(ctx, tx, supplyChainImpactSupportsProofChunkSQL, scope, generation, after, supplyChainImpactSupportsProofChunkSize)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		if _, err := upsertSupports(ctx, tx, ids); err != nil {
			return err
		}
		after = ids[len(ids)-1]
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit proof support sync: %w", err)
	}
	return nil
}

const supplyChainImpactSupportsProofPairsSQL = `
SELECT scope_id, generation_id FROM fact_records
WHERE fact_kind = '` + facts.ReducerSupplyChainImpactFindingFactKind + `'
UNION
SELECT scope_id, generation_id FROM supply_chain_impact_finding_supports
ORDER BY 1, 2`

func winnersLiveRead(t *testing.T, ctx context.Context, db *sql.DB) map[string]winnersLiveRow {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT canonical_key, xmin::text, materialized_at, (to_jsonb(w) - 'materialized_at')::text
FROM supply_chain_impact_canonical_winners AS w`)
	if err != nil {
		t.Fatalf("read winners: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]winnersLiveRow{}
	for rows.Next() {
		var key string
		var row winnersLiveRow
		if err := rows.Scan(&key, &row.xmin, &row.writtenAt, &row.content); err != nil {
			t.Fatalf("scan winner: %v", err)
		}
		out[key] = row
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read winners: %v", err)
	}
	return out
}

func deleteRetractedSupports(ctx context.Context, tx db.Transaction, scopeID, generationID string) (int64, error) {
	return newSupplyChainImpactTxForTest(tx, nil).DeleteRetractedImpactSupports(ctx, scopeID, generationID)
}

const supplyChainImpactSupportsProofChunkSQL = `
SELECT fact_id
FROM fact_records
WHERE scope_id = $1 AND generation_id = $2
  AND fact_kind = '` + facts.ReducerSupplyChainImpactFindingFactKind + `'
  AND is_tombstone = FALSE
  AND fact_id > $3
ORDER BY fact_id
LIMIT $4`

const supplyChainImpactSupportsProofChunkSize = 500

func upsertSupports(ctx context.Context, tx db.Transaction, factIDs []string) (supplychaincore.SupplyChainImpactSupportsWrite, error) {
	return newSupplyChainImpactTxForTest(tx, nil).UpsertImpactSupports(ctx, factIDs)
}

type winnersLiveRow struct {
	xmin, content string
	writtenAt     time.Time
}

func newSupplyChainImpactTxForTest(tx db.Transaction, instruments *telemetry.Instruments) *winners.SupplyChainImpactTx {
	return winners.NewSupplyChainImpactTx(fanout.ViewSupplyChainImpactTx(tx, instruments, nil, nil, 0, 0))
}
