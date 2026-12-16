// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// cutoverRaceRow builds one production-writer row for the concurrent
// upsert proof: the writer resolves domain_family from kind itself.
func cutoverRaceRow(factID, kind string, now time.Time, payload string) factwrite.Row {
	return factwrite.Row{
		FactID:           factID,
		ScopeID:          "scope-race",
		GenerationID:     "gen-race",
		FactKind:         kind,
		StableFactKey:    factID,
		CollectorKind:    "git",
		SourceConfidence: "high",
		SourceSystem:     "git",
		SourceFactKey:    factID,
		ObservedAt:       now,
		IngestedAt:       now,
		Payload:          payload,
	}
}

func TestFactRecordsPartitionCutoverConcurrentUpsertLive(t *testing.T) {
	ctx, db, _ := openCutoverLiveDB(t, "part_cut_race", applyCutoverFullBootstrap)
	seedPartitionShadowScopeGen(t, ctx, db, "scope-race", "gen-race")
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	const workers, iters = 16, 5
	var wg sync.WaitGroup
	errs := make(chan error, workers*iters)
	start := make(chan struct{})
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			for i := 0; i < iters; i++ {
				rows := make([]factwrite.Row, 0, 16)
				for _, family := range partitionShadowFamilies {
					kind := partitionShadowSeedKinds[family]
					// Colliding: every worker upserts the same 8
					// fact_ids, racing on the new arbiter.
					rows = append(rows, cutoverRaceRow("race-shared-"+family, kind, now,
						fmt.Sprintf(`{"w":%d,"i":%d}`, w, i)))
					// Distinct: per-worker ids that must all land.
					rows = append(rows, cutoverRaceRow(
						fmt.Sprintf("race-w%02d-%s-%d", w, family, i), kind, now, `{"own":true}`))
				}
				if err := factwrite.BatchInsertFacts(ctx, db, rows); err != nil {
					errs <- fmt.Errorf("worker %d iter %d: %w", w, i, err)
				} else {
					errs <- nil
				}
			}
		}(w)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err == nil {
			continue
		}
		msg := err.Error()
		if strings.Contains(msg, "23505") || strings.Contains(msg, "42P10") {
			t.Fatalf("arbiter violation: %v", err)
		}
		t.Fatalf("concurrent upsert: %v", err)
	}
	if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM fact_records WHERE fact_id LIKE 'race-shared-%'`); got != 8 {
		t.Fatalf("shared rows = %d, want 8 converged", got)
	}
	if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM fact_records WHERE fact_id LIKE 'race-w%'`); got != workers*8*iters {
		t.Fatalf("distinct rows = %d, want %d", got, workers*8*iters)
	}
	if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(DISTINCT domain_family) FROM fact_records WHERE fact_id LIKE 'race-%'`); got != 8 {
		t.Fatalf("race families = %d, want 8", got)
	}
}

// cutoverExplainLeaves runs EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) and
// returns the set of fact_records leaf relations the plan scanned.
func cutoverExplainLeaves(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) map[string]bool {
	t.Helper()
	var raw string
	if err := db.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) `+query, args...).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN %q: %v", query, err)
	}
	var plans []struct {
		Plan map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode EXPLAIN JSON: %v", err)
	}
	scanned := map[string]bool{}
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		if rel, ok := node["Relation Name"].(string); ok && strings.HasPrefix(rel, "fact_records_") {
			scanned[rel] = true
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if next, ok := child.(map[string]any); ok {
					walk(next)
				}
			}
		}
	}
	walk(plans[0].Plan)
	if len(scanned) == 0 {
		t.Fatalf("EXPLAIN scanned no fact_records leaves for %q", query)
	}
	return scanned
}

// assertCutoverPrunesToOneLeaf fails unless the plan scanned exactly the
// one owning leaf, proving 7 of 8 partitions pruned away.
func assertCutoverPrunesToOneLeaf(t *testing.T, ctx context.Context, db *sql.DB, query, wantLeaf string, args ...any) {
	t.Helper()
	scanned := cutoverExplainLeaves(t, ctx, db, query, args...)
	if len(scanned) != 1 || !scanned[wantLeaf] {
		t.Fatalf("plan scanned leaves %v, want exactly [%s]", scanned, wantLeaf)
	}
	t.Logf("pruned to %s", wantLeaf)
}

func TestFactRecordsPartitionCutoverPruningLive(t *testing.T) {
	ctx, db, _ := openCutoverLiveDB(t, "part_cut_prune", applyCutoverFullBootstrap)
	seedPartitionShadowScopeGen(t, ctx, db, "scope-prune", "gen-prune")
	for _, family := range partitionShadowFamilies {
		for i := 0; i < 20; i++ {
			insertPartitionShadowFactRow(t, ctx, db, "scope-prune", "gen-prune",
				fmt.Sprintf("prune-%s-%02d", family, i), partitionShadowSeedKinds[family], "")
		}
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("ANALYZE: %v", err)
	}
	loaded, err := postgres.NewFactStore(postgres.SQLDB{DB: db}).ListFactsByKind(ctx, "scope-prune", "gen-prune", []string{"file"})
	if err != nil {
		t.Fatalf("ListFactsByKind: %v", err)
	}
	if len(loaded) != 20 {
		t.Fatalf("ListFactsByKind(file) = %d rows, want 20", len(loaded))
	}
	// Reader-shaped predicate mirroring listFactsByKindQuery: one scope,
	// one generation, a single-family ANY, and a single-kind ANY.
	assertCutoverPrunesToOneLeaf(t, ctx, db, `
SELECT fact_id FROM fact_records
WHERE scope_id = 'scope-prune' AND generation_id = 'gen-prune'
  AND domain_family = ANY (ARRAY['code'])
  AND fact_kind = ANY (ARRAY['file'])`, "fact_records_code")
	// Retention-shaped predicate mirroring the prune probes: literal
	// domain_family equality must prune identically.
	assertCutoverPrunesToOneLeaf(t, ctx, db, `
SELECT fact_id FROM fact_records
WHERE scope_id = 'scope-prune' AND domain_family = 'operations'
  AND fact_kind = 'incident.record' AND is_tombstone = FALSE`, "fact_records_operations")
}
