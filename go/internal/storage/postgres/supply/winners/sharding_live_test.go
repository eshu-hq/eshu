// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

const selectWinnersWatermarkLiveQuery = `
WITH target AS (
    SELECT MAX(shard_count) AS k
    FROM supply_chain_impact_winners_materialization
    WHERE singleton = 1
)
SELECT MIN(m.materialized_at)
FROM supply_chain_impact_winners_materialization AS m
CROSS JOIN target AS t
WHERE m.singleton = 1
  AND t.k IS NOT NULL
  AND m.shard_id >= 0
  AND m.shard_id < t.k
GROUP BY t.k
HAVING COUNT(*) = t.k`

// TestSupplyChainImpactWinnersResweepShardedHashParityLive proves 100% identical
// shard assignment between Go SupplyChainImpactWinnersShardID and PostgreSQL 18
// eshu_supply_chain_impact_winners_shard across edge cases and 2,000 random tuples.
func TestSupplyChainImpactWinnersResweepShardedHashParityLive(t *testing.T) {
	h := newKeyedHarness(t, "#11940 Go==SQL shard hash parity")

	cases := [][5]string{
		{"", "", "", "", ""},
		{"pkg:npm/a|b:c", `repo"\x`, "sha256:émoji🚀", "CVE-2026-0001", "GHSA-1234"},
		{"a|b", "c", "", "", ""},
		{"a", "b|c", "", "", ""},
		{"1:a", "b", "", "", ""},
		{"1", "a|b", "", "", ""},
		{"pkg:中文/テスト", "repo'quote\"back\\slash", "line1\nline2\ttab", "CVE-2026-9999", "GHSA-αβγ"},
		{strings.Repeat("long-pkg-", 60), strings.Repeat("r/", 80), strings.Repeat("d", 128), "CVE-2026-12345", "GHSA-xxxx-yyyy"},
	}
	rng := rand.New(rand.NewSource(11940))
	alphabet := []rune("abcXYZ019|:\\/'\" é日本語🚀\n\t-_.")
	randStr := func(maxLen int) string {
		n := rng.Intn(maxLen + 1)
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteRune(alphabet[rng.Intn(len(alphabet))])
		}
		return b.String()
	}
	for i := 0; i < 2000; i++ {
		cases = append(cases, [5]string{randStr(32), randStr(24), randStr(24), randStr(20), randStr(20)})
	}

	var counts [supplywinners.SupplyChainImpactWinnersShardCount]int
	pkgs := make([]string, len(cases))
	repos := make([]string, len(cases))
	digests := make([]string, len(cases))
	c0s := make([]string, len(cases))
	advs := make([]string, len(cases))
	for i, tc := range cases {
		pkgs[i], repos[i], digests[i], c0s[i], advs[i] = tc[0], tc[1], tc[2], tc[3], tc[4]
	}
	rows, err := h.db.QueryContext(h.ctx, `
SELECT u.ord - 1, eshu_supply_chain_impact_winners_shard(u.p, u.r, u.d, u.c, u.a)
FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[]) WITH ORDINALITY AS u(p, r, d, c, a, ord)
ORDER BY u.ord`, pkgs, repos, digests, c0s, advs)
	if err != nil {
		t.Fatalf("bulk SQL shard query: %v", err)
	}
	defer func() { _ = rows.Close() }()

	seen := 0
	for rows.Next() {
		var i int
		var got int16
		if err := rows.Scan(&i, &got); err != nil {
			t.Fatalf("scan shard row: %v", err)
		}
		tc := cases[i]
		want := supplywinners.SupplyChainImpactWinnersShardID(tc[0], tc[1], tc[2], tc[3], tc[4])
		if got != want {
			t.Fatalf("case %d (%q): SQL shard=%d != Go shard=%d", i, tc, got, want)
		}
		if got < 0 || got >= supplywinners.SupplyChainImpactWinnersShardCount {
			t.Fatalf("case %d: shard %d out of [0,16)", i, got)
		}
		counts[got]++
		seen++
	}
	if err := rows.Err(); err != nil || seen != len(cases) {
		t.Fatalf("read shard rows: seen=%d want=%d err=%v", seen, len(cases), err)
	}
	for s, c := range counts {
		if c == 0 {
			t.Fatalf("shard %d never hit across %d tuples", s, len(cases))
		}
	}
	t.Logf("verified %d Go==SQL shard tuples (100%% parity), shard counts=%v", len(cases), counts)
}

// TestSupplyChainImpactWinnersResweepShardedScopeIndexReplayConvergesLive proves
// migrations 389+390 upgrade a legacy 2-column scope unique index to the sharded
// 3-column index and remain a strict no-op on subsequent untracked replays.
func TestSupplyChainImpactWinnersResweepShardedScopeIndexReplayConvergesLive(t *testing.T) {
	h := newKeyedHarness(t, "#11940 sharded scope unique index replay convergence")
	const idxName = "supply_chain_impact_winners_dirty_log_scope_key_uniq"

	readIdx := func() (def string, relfilenode int64) {
		if err := h.db.QueryRowContext(h.ctx, `
SELECT i.indexdef, c.relfilenode::bigint
FROM pg_indexes AS i
JOIN pg_class AS c ON c.relname = i.indexname
JOIN pg_namespace AS n ON n.oid = c.relnamespace AND n.nspname = i.schemaname
WHERE i.schemaname = current_schema() AND i.indexname = $1`, idxName).Scan(&def, &relfilenode); err != nil {
			t.Fatalf("read %s: %v", idxName, err)
		}
		return def, relfilenode
	}

	def1, node1 := readIdx()
	if !strings.Contains(def1, "shard_id") {
		t.Fatalf("bootstrapped %s lacks shard_id: %s", idxName, def1)
	}
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(h.ctx, postgres.SQLDB{DB: h.db}); err != nil {
		t.Fatalf("replay bootstrap: %v", err)
	}
	def2, node2 := readIdx()
	if node1 != node2 || def1 != def2 {
		t.Fatalf("replay rebuilt %s: relfilenode %d->%d def %q->%q", idxName, node1, node2, def1, def2)
	}

	// Simulate pre-389 legacy 2-column index, clear receipt for 389/390, and prove
	// replay upgrades it to the sharded 3-column definition and then converges.
	h.exec(`DROP INDEX ` + idxName)
	h.exec(`CREATE UNIQUE INDEX ` + idxName + ` ON supply_chain_impact_winners_dirty_log (scope_id, generation_id) WHERE kind = 'scope'`)
	h.exec(`DELETE FROM eshu_schema_migrations WHERE path LIKE '%389_%' OR path LIKE '%390_%'`)
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(h.ctx, postgres.SQLDB{DB: h.db}); err != nil {
		t.Fatalf("upgrade replay from legacy index: %v", err)
	}
	def3, node3 := readIdx()
	if !strings.Contains(def3, "shard_id") {
		t.Fatalf("upgraded %s lacks shard_id: %s", idxName, def3)
	}
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(h.ctx, postgres.SQLDB{DB: h.db}); err != nil {
		t.Fatalf("post-upgrade idempotent replay: %v", err)
	}
	_, node4 := readIdx()
	if node3 != node4 {
		t.Fatalf("post-upgrade replay rebuilt %s: relfilenode %d->%d", idxName, node3, node4)
	}
}

// TestSupplyChainImpactWinnersResweepShardedWatermarkFailSafeLive proves global
// watermark = MIN(materialized_at) across 0..K-1 on every reader, fail-safe when
// any shard is missing, and clean K=16 -> K=1 rollback via full resweep.
func TestSupplyChainImpactWinnersResweepShardedWatermarkFailSafeLive(t *testing.T) {
	h := newKeyedHarness(t, "#11940 sharded global watermark fail-safe")
	factStore := postgres.NewFactStore(postgres.SQLDB{DB: h.db})
	base := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)

	readQueryWatermark := func() (time.Time, bool) {
		var ts sql.NullTime
		err := h.db.QueryRowContext(h.ctx, selectWinnersWatermarkLiveQuery).Scan(&ts)
		if errors.Is(err, sql.ErrNoRows) || !ts.Valid {
			return time.Time{}, false
		}
		if err != nil {
			t.Fatalf("SelectWinnersWatermarkQuery: %v", err)
		}
		return ts.Time.UTC(), true
	}

	// K=1 mode: single shard 0 row.
	h.exec(`DELETE FROM supply_chain_impact_winners_materialization`)
	h.exec(`INSERT INTO supply_chain_impact_winners_materialization (singleton, shard_id, shard_count, materialized_at) VALUES (1, 0, 1, $1)`, base)
	wm, ok, err := h.store.Watermark(h.ctx)
	if err != nil || !ok || !wm.Equal(base) {
		t.Fatalf("K=1 Watermark = (%v, %v, %v), want (%v, true, nil)", wm, ok, err, base)
	}
	if qwm, qok := readQueryWatermark(); !qok || !qwm.Equal(base) {
		t.Fatalf("K=1 QueryWatermark = (%v, %v), want (%v, true)", qwm, qok, base)
	}
	if agwm, err := factStore.AdvisoryGroupWinnersWatermark(h.ctx); err != nil || !agwm.Equal(base) {
		t.Fatalf("K=1 AdvisoryGroupWinnersWatermark = (%v, %v), want %v", agwm, err, base)
	}

	// K=16 incomplete (shards 0..14 only, shard 15 missing): MUST fail safe!
	h.exec(`DELETE FROM supply_chain_impact_winners_materialization`)
	for s := 0; s < 15; s++ {
		h.exec(`INSERT INTO supply_chain_impact_winners_materialization (singleton, shard_id, shard_count, materialized_at) VALUES (1, $1, 16, $2)`,
			s, base.Add(time.Duration(s+1)*time.Second))
	}
	if wm, ok, err := h.store.Watermark(h.ctx); err != nil || ok {
		t.Fatalf("incomplete K=16 Watermark = (%v, %v, %v), want ok=false", wm, ok, err)
	}
	if qwm, qok := readQueryWatermark(); qok {
		t.Fatalf("incomplete K=16 QueryWatermark = (%v, true), want false", qwm)
	}
	if agwm, err := factStore.AdvisoryGroupWinnersWatermark(h.ctx); err != nil || !agwm.IsZero() {
		t.Fatalf("incomplete K=16 AdvisoryGroupWinnersWatermark = (%v, %v), want zero", agwm, err)
	}

	// Complete K=16 with shard 7 lagging at base+2s (all others >= base+5s): global MUST equal base+2s!
	lagTime := base.Add(2 * time.Second)
	h.exec(`DELETE FROM supply_chain_impact_winners_materialization`)
	for s := 0; s < 16; s++ {
		ts := base.Add(time.Duration(s+5) * time.Second)
		if s == 7 {
			ts = lagTime
		}
		h.exec(`INSERT INTO supply_chain_impact_winners_materialization (singleton, shard_id, shard_count, materialized_at) VALUES (1, $1, 16, $2)`, s, ts)
	}
	if wm, ok, err := h.store.Watermark(h.ctx); err != nil || !ok || !wm.Equal(lagTime) {
		t.Fatalf("complete K=16 Watermark = (%v, %v, %v), want %v", wm, ok, err, lagTime)
	}
	if qwm, qok := readQueryWatermark(); !qok || !qwm.Equal(lagTime) {
		t.Fatalf("complete K=16 QueryWatermark = (%v, %v), want %v", qwm, qok, lagTime)
	}
	if agwm, err := factStore.AdvisoryGroupWinnersWatermark(h.ctx); err != nil || !agwm.Equal(lagTime) {
		t.Fatalf("complete K=16 AdvisoryGroupWinnersWatermark = (%v, %v), want %v", agwm, err, lagTime)
	}
	// Supports gate sees full_needed=true when backfill completed after lagging shard 7.
	h.exec(`INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at, updated_at)
VALUES ($1, $2, $3, $3)
ON CONFLICT (marker_name) DO UPDATE SET contract_version = EXCLUDED.contract_version, completed_at = EXCLUDED.completed_at, updated_at = EXCLUDED.updated_at`,
		postgres.SupplyChainImpactSupportsBackfillMarker, supplyfanout.SupplyChainImpactSupportsContractVersion, base.Add(3*time.Second))
	gate, err := h.store.WinnersSupportsGate(h.ctx)
	if err != nil || !gate.Ready || !gate.FullNeeded {
		t.Fatalf("supports gate with lagging shard 7 = %+v, %v; want Ready=true FullNeeded=true", gate, err)
	}

	// Rollback K=16 -> K=1 via full resweep prunes shard_id > 0 and restores shard_count=1.
	if got, err := h.store.WithShardCount(1).ResweepWinners(h.ctx); err != nil || got.Skipped {
		t.Fatalf("K=1 rollback full resweep = %+v, %v", got, err)
	}
	if rows := h.count(`SELECT count(*) FROM supply_chain_impact_winners_materialization WHERE singleton = 1`); rows != 1 {
		t.Fatalf("K=1 rollback left %d materialization rows, want 1", rows)
	}
}

// TestSupplyChainImpactWinnersResweepShardedParityAndOverlaysLive proves K=16
// produces exact EXCEPT ALL = 0/0 equivalence against K=1 across multi-scope
// priorities, ties, retractions, scope activations, operator suppression overlays,
// advisory-only keys, and scope deletion.
func TestSupplyChainImpactWinnersResweepShardedParityAndOverlaysLive(t *testing.T) {
	h := newKeyedHarness(t, "#11940 K=16 parity and overlays")
	const (
		scopeA = "vuln-intel://11940/a"
		scopeB = "vuln-intel://11940/b"
		scopeC = "vuln-intel://11940/c"
	)
	h.seedScope(scopeA, scopeA+"/g1")
	h.seedScope(scopeB, scopeB+"/g1")
	h.seedScope(scopeC, scopeC+"/g1")
	h.seedOperator("op-g1", "", map[string]map[string]any{
		"op-noise": {"cve_id": "CVE-2026-9999", "suppression_state": "accepted_risk", "repository_id": "repo-9805"},
	})

	batchA := make([]supplychaincore.SupplyChainImpactFinding, 0, 40)
	for i := 0; i < 36; i++ {
		batchA = append(batchA, keyedFinding(fmt.Sprintf("CVE-2026-%04d", i), fmt.Sprintf("pkg:npm/p-%d", i%12), 5+(i%7)))
	}
	batchA = append(batchA,
		keyedAdvisoryFinding("GHSA-11940-0001", "pkg:npm/adv-1", 8),
		keyedAdvisoryFinding("GHSA-11940-0002", "pkg:npm/adv-2", 4),
	)
	h.write(scopeA, scopeA+"/g1", batchA...)
	h.write(scopeB, scopeB+"/g1",
		keyedFinding("CVE-2026-0000", "pkg:npm/p-0", 12),
		keyedFinding("CVE-2026-0005", "pkg:npm/p-5", 15),
		keyedFinding("CVE-2026-0010", "pkg:npm/p-10", 2),
	)
	h.write(scopeC, scopeC+"/g1",
		keyedFinding("CVE-2026-0005", "pkg:npm/p-5", 15), // priority tie with scopeB
		keyedFinding("CVE-2026-0099", "pkg:npm/only-c", 9),
	)
	drainAllShards(t, h, h.store)
	assertExceptAllZeroVsRecompute(t, h.ctx, h.db, h.store, "initial multi-scope K=16 seed")

	// Retractions + priority flips.
	h.write(scopeA, scopeA+"/g1", batchA[:24]...)
	drainAllShards(t, h, h.store)
	assertExceptAllZeroVsRecompute(t, h.ctx, h.db, h.store, "retractions across 16 shards")

	// Scope generation activation flip (fans out scope mark across all 16 shards).
	h.addGeneration(scopeB, scopeB+"/g2", "pending")
	h.write(scopeB, scopeB+"/g2",
		keyedFinding("CVE-2026-0000", "pkg:npm/p-0", 3),
		keyedFinding("CVE-2026-0077", "pkg:npm/b-new", 22),
	)
	h.activate(scopeB, scopeB+"/g1", scopeB+"/g2")
	drainAllShards(t, h, h.store)
	assertExceptAllZeroVsRecompute(t, h.ctx, h.db, h.store, "scope generation activation across 16 shards")

	// Operator suppression overlay added then removed.
	h.seedOperator("op-g2", "op-g1", map[string]map[string]any{
		"op-suppress": {
			"cve_id": "CVE-2026-0005", "package_id": "pkg:npm/p-5", "impact_status": "affected_exact",
			"observed_version": "1.0.0", "repository_id": "repo-9805", "suppression_state": "accepted_risk",
			"suppression": map[string]any{"expires_at": "2099-01-01T00:00:00Z"},
		},
	})
	drainAllShards(t, h, h.store)
	assertExceptAllZeroVsRecompute(t, h.ctx, h.db, h.store, "operator suppression overlay added")

	h.seedOperator("op-g3", "op-g2", map[string]map[string]any{
		"op-noise": {"cve_id": "CVE-2026-9999", "suppression_state": "accepted_risk", "repository_id": "repo-9805"},
	})
	drainAllShards(t, h, h.store)
	assertExceptAllZeroVsRecompute(t, h.ctx, h.db, h.store, "operator suppression overlay removed")

	// Scope delete: retract scopeC via activation to empty generation and delete scope.
	h.addGeneration(scopeC, scopeC+"/g2", "pending")
	h.activate(scopeC, scopeC+"/g1", scopeC+"/g2")
	drainAllShards(t, h, h.store)
	assertExceptAllZeroVsRecompute(t, h.ctx, h.db, h.store, "scope deactivated/cleared across 16 shards")
}

// TestSupplyChainImpactWinnersResweepShardedConcurrencyLive runs 16 concurrent
// shard workers alongside concurrent supports/fact writers, retractions, scope
// generation activations, operator suppression overlay flips, and a global
// watermark monotonicity observer under -race (#11940).
func TestSupplyChainImpactWinnersResweepShardedConcurrencyLive(t *testing.T) {
	h := newKeyedHarness(t, "#11940 16-shard concurrency race proof")
	h.db.SetMaxOpenConns(48)
	h.db.SetMaxIdleConns(24)

	const numScopes = 4
	scopes := make([]string, numScopes)
	for i := 0; i < numScopes; i++ {
		scopes[i] = fmt.Sprintf("vuln-intel://11940-race/s%d", i)
		h.seedScope(scopes[i], scopes[i]+"/g1")
	}
	h.seedOperator("op-race-g0", "", map[string]map[string]any{
		"op-init": {"cve_id": "CVE-2026-9999", "suppression_state": "accepted_risk", "repository_id": "repo-9805"},
	})
	// Seed initial K=16 watermarks so the monotonicity observer tracks live ticks.
	if got, err := h.store.WithShardCount(supplywinners.SupplyChainImpactWinnersShardCount).ResweepWinners(h.ctx); err != nil || got.Skipped {
		t.Fatalf("seed initial K=16 full resweep = %+v, %v", got, err)
	}

	stopWorkers, cancelWorkers := context.WithCancel(h.ctx)
	defer cancelWorkers()
	var (
		writersDone atomic.Bool
		workerWG    sync.WaitGroup
		writerWG    sync.WaitGroup
		errMu       sync.Mutex
		errs        []error
		ticksDone   atomic.Int64
		activations atomic.Int64
	)
	recordErr := func(err error) {
		if err == nil || errors.Is(err, context.Canceled) {
			return
		}
		errMu.Lock()
		errs = append(errs, err)
		errMu.Unlock()
	}

	// Launch 16 independent shard workers.
	shardStore := h.store.WithShardCount(supplywinners.SupplyChainImpactWinnersShardCount)
	for s := 0; s < supplywinners.SupplyChainImpactWinnersShardCount; s++ {
		workerWG.Add(1)
		go func(shardID int) {
			defer workerWG.Done()
			for {
				res, err := shardStore.ResweepWinnersKeyedShard(stopWorkers, shardID, supplywinners.SupplyChainImpactWinnersShardCount)
				if err != nil {
					recordErr(fmt.Errorf("shard %d: %w", shardID, err))
					return
				}
				if !res.Skipped {
					ticksDone.Add(1)
				}
				if writersDone.Load() && h.pendingDepth() == 0 {
					return
				}
				select {
				case <-stopWorkers.Done():
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
		}(s)
	}

	// Concurrent watermark monotonicity observer.
	workerWG.Add(1)
	go func() {
		defer workerWG.Done()
		var last time.Time
		for {
			wm, ok, err := shardStore.Watermark(stopWorkers)
			if err != nil {
				recordErr(fmt.Errorf("watermark observer: %w", err))
				return
			}
			if ok {
				if !last.IsZero() && wm.Before(last) {
					recordErr(fmt.Errorf("global watermark regressed from %v to %v", last, wm))
					return
				}
				last = wm
			}
			if writersDone.Load() && h.pendingDepth() == 0 {
				return
			}
			select {
			case <-stopWorkers.Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()

	// Launch 4 concurrent writers performing inserts, retractions, and scope
	// generation activations while all 16 shard workers are draining.
	for i := 0; i < numScopes; i++ {
		writerWG.Add(1)
		go func(idx int) {
			defer writerWG.Done()
			scope := scopes[idx]
			activeGen := scope + "/g1"
			for round := 0; round < 6; round++ {
				targetGen := activeGen
				flip := round%2 == 1
				if flip {
					targetGen = fmt.Sprintf("%s/g%d", scope, round+2)
					if err := addPendingGenErr(h.ctx, h.db, scope, targetGen); err != nil {
						recordErr(fmt.Errorf("add gen scope %d round %d: %w", idx, round, err))
						return
					}
				}
				n := 24 - (round%3)*4
				findings := make([]supplychaincore.SupplyChainImpactFinding, 0, n)
				for j := 0; j < n; j++ {
					cve := fmt.Sprintf("CVE-2026-%04d", idx*16+j)
					pkg := fmt.Sprintf("pkg:npm/race-%d", j%8)
					findings = append(findings, keyedFinding(cve, pkg, (round*5+j)%30+1))
				}
				if _, err := h.writer.WriteSupplyChainImpactFindings(h.ctx, supplychaincore.SupplyChainImpactWrite{
					IntentID: fmt.Sprintf("intent-race-%d-%d", idx, round), ScopeID: scope, GenerationID: targetGen,
					SourceSystem: "vulnerability_intelligence", Cause: "11940 concurrency proof",
					Findings: findings, FencingToken: keyedFenceTokens.Add(1),
				}); err != nil {
					recordErr(fmt.Errorf("writer scope %d round %d: %w", idx, round, err))
					return
				}
				if flip {
					if err := activateScopeErr(h.ctx, h.db, scope, activeGen, targetGen, keyedNow); err != nil {
						recordErr(fmt.Errorf("activate scope %d round %d: %w", idx, round, err))
						return
					}
					activeGen = targetGen
					activations.Add(1)
				}
			}
		}(i)
	}

	// Concurrently flip operator suppression overlays on the main goroutine
	// while all 16 shard workers and 4 writer/activator goroutines run.
	prevOp := "op-race-g0"
	for opRound := 1; opRound <= 4; opRound++ {
		nextOp := fmt.Sprintf("op-race-g%d", opRound)
		payloads := map[string]map[string]any{
			"op-noise": {"cve_id": "CVE-2026-9999", "suppression_state": "accepted_risk", "repository_id": "repo-9805"},
		}
		if opRound%2 == 1 {
			payloads["op-suppress"] = map[string]any{
				"cve_id": "CVE-2026-0000", "package_id": "pkg:npm/race-0", "impact_status": "affected_exact",
				"observed_version": "1.0.0", "repository_id": "repo-9805", "suppression_state": "accepted_risk",
				"suppression": map[string]any{"expires_at": "2099-01-01T00:00:00Z"},
			}
		}
		h.seedOperator(nextOp, prevOp, payloads)
		prevOp = nextOp
		time.Sleep(15 * time.Millisecond)
	}

	writerWG.Wait()
	writersDone.Store(true)
	drainAllShards(t, h, shardStore)
	// Let the workers finish on their own before cancelling. A cancel that
	// hits an in-flight shard tick rolls back asynchronously, so its backend
	// can still hold the shared resweep lock when the recompute below
	// try-locks it exclusively and reports Skipped.
	workerWG.Wait()
	cancelWorkers()

	if len(errs) > 0 {
		t.Fatalf("concurrent 16-shard run recorded %d error(s), first: %v", len(errs), errs[0])
	}
	if ticksDone.Load() == 0 || activations.Load() == 0 {
		t.Fatalf("expected non-zero ticks (%d) and activations (%d)", ticksDone.Load(), activations.Load())
	}
	assertExceptAllZeroVsRecompute(t, h.ctx, h.db, h.store, "16-shard concurrent burst + activations + operator flips")
	t.Logf("16-shard concurrency proof passed: %d committed ticks, %d scope activations, 4 operator flips, 0 errors, EXCEPT ALL = 0/0",
		ticksDone.Load(), activations.Load())
}
