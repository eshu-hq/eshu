// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

func seedGatePrecomputeFixture(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()
	seedGateScope(t, ctx, db, "scope-gate-diff", "gen-fair", now)
	seedGateScope(t, ctx, db, "scope-gate-proj", "gen-proj", now)

	insert := func(item reducerFairnessWorkItem) {
		t.Helper()
		insertReducerFairnessWorkItem(t, ctx, db, item)
	}

	// Plain pending rows on distinct conflict keys (baseline representatives).
	for i := 0; i < 4; i++ {
		insert(reducerFairnessWorkItem{
			workItemID: fmt.Sprintf("gate-plain-%02d", i), scopeID: "scope-gate-diff", generationID: "gen-fair",
			domain: "supply_chain_impact", conflictDomain: reducerConflictDomainScope, conflictKey: fmt.Sprintf("gate-plain-key-%02d", i),
			updatedAt: now.Add(time.Duration(i) * time.Minute),
		})
	}

	// Expired-holder key: the holder lease (claim_until now+3h) is live at
	// clockA and expired at clockB; the older pending sibling must never jump
	// the fence while the holder is live, and the holder is the
	// representative once its lease expires.
	insert(reducerFairnessWorkItem{
		workItemID: "gate-older-pending", scopeID: "scope-gate-diff", generationID: "gen-fair",
		domain: "supply_chain_impact", conflictDomain: reducerConflictDomainScope, conflictKey: "gate-holder-key",
		updatedAt: now.Add(-time.Hour),
	})
	insert(reducerFairnessWorkItem{
		workItemID: "gate-holder", scopeID: "scope-gate-diff", generationID: "gen-fair",
		domain: "supply_chain_impact", conflictDomain: reducerConflictDomainScope, conflictKey: "gate-holder-key",
		updatedAt: now.Add(-30 * time.Minute),
	})
	mustExecGateArgs(t, ctx, db, `UPDATE fact_work_items SET status='claimed', lease_owner='gate-holder', claim_until=$1 WHERE work_item_id='gate-holder'`, now.Add(3*time.Hour))

	// Projector-fenced scope: live projector work on scope-gate-proj fences
	// that scope's reducer rows while $5 is on. The domain is deliberately
	// not source_local (#10565 F2): projector_live_scopes is domain-agnostic
	// so the fence still bites, but semantic_scalars.proj_any_live stays
	// false so the semantic done-count, inflight, and rank clauses decide
	// rows instead of clause 1 short-circuiting every semantic cell.
	mustExecGateArgs(t, ctx, db, `INSERT INTO fact_work_items (
	    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
	    conflict_key, status, attempt_count, payload, created_at, updated_at
	) VALUES ('gate-projector-live', 'scope-gate-proj', 'gen-proj', 'projector', 'code_call_materialization', 'scope',
	    'scope-gate-proj', 'pending', 0,
	    jsonb_build_object('entity_key', 'gate-projector-live'), $1, $1)`, now)
	for i := 0; i < 2; i++ {
		insert(reducerFairnessWorkItem{
			workItemID: fmt.Sprintf("gate-proj-fenced-%02d", i), scopeID: "scope-gate-proj", generationID: "gen-proj",
			domain: "supply_chain_impact", conflictDomain: reducerConflictDomainScope, conflictKey: fmt.Sprintf("gate-proj-key-%02d", i),
			updatedAt: now.Add(time.Duration(i) * time.Minute),
		})
	}
	// Succeeded source-local projector rows feeding the $6 count.
	for i := 0; i < 2; i++ {
		mustExecGateArgs(t, ctx, db, `INSERT INTO fact_work_items (
		    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
		    conflict_key, status, attempt_count, payload, created_at, updated_at
		) VALUES ($1, 'scope-gate-diff', 'gen-fair', 'projector', 'source_local', 'scope',
		    'scope-gate-diff', 'succeeded', 1,
		    jsonb_build_object('entity_key', $1::text), $2, $2)`, fmt.Sprintf("gate-projector-done-%02d", i), now)
	}

	// Semantic rows: four pending plus two live-inflight leases that expire
	// at now+3h (live at clockA, gone at clockB — the empty-set edge).
	for i := 0; i < 4; i++ {
		insert(reducerFairnessWorkItem{
			workItemID: fmt.Sprintf("gate-sem-%02d", i), scopeID: "scope-gate-diff", generationID: "gen-fair",
			domain: "semantic_entity_materialization", conflictDomain: reducerConflictDomainScope, conflictKey: fmt.Sprintf("gate-sem-key-%02d", i),
			updatedAt: now.Add(time.Duration(20+i) * time.Minute),
		})
	}
	// Tie pair (#10565 F2): equal updated_at between gate-sem-01 and
	// gate-sem-02, so the (updated_at, work_item_id) tiebreak decides which
	// of the two the rank cap admits. Distinct conflict keys keep both
	// representatives; the rank threshold splits them.
	for _, id := range []string{"gate-sem-tie-a", "gate-sem-tie-b"} {
		insert(reducerFairnessWorkItem{
			workItemID: id, scopeID: "scope-gate-diff", generationID: "gen-fair",
			domain: "semantic_entity_materialization", conflictDomain: reducerConflictDomainScope, conflictKey: id + "-key",
			updatedAt: now.Add(21*time.Minute + 30*time.Second),
		})
	}
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("gate-sem-live-%02d", i)
		insert(reducerFairnessWorkItem{
			workItemID: id, scopeID: "scope-gate-diff", generationID: "gen-fair",
			domain: "semantic_entity_materialization", conflictDomain: reducerConflictDomainScope, conflictKey: fmt.Sprintf("gate-sem-live-key-%02d", i),
			// Latest updated_at on purpose (#10565 F2): at clockB these
			// reclaimed rows rejoin the ranked set, and ranking them last
			// keeps the rank window on the pending rows so the tie-pair
			// boundary below stays exact.
			updatedAt: now.Add(30*time.Minute + time.Duration(i)*time.Second),
		})
		mustExecGateArgs(t, ctx, db, `UPDATE fact_work_items SET status='claimed', lease_owner='gate-sem', claim_until=$2 WHERE work_item_id=$1`, id, now.Add(3*time.Hour))
	}

	// Readiness-gated rows: gate-ready has its canonical phase committed,
	// gate-blocked does not.
	insert(reducerFairnessWorkItem{
		workItemID: "gate-ready", scopeID: "scope-gate-diff", generationID: "gen-fair",
		domain: "aws_relationship_materialization", conflictDomain: reducerConflictDomainScope, conflictKey: "gate-ready-key",
		updatedAt: now.Add(5 * time.Minute),
	})
	insert(reducerFairnessWorkItem{
		workItemID: "gate-blocked", scopeID: "scope-gate-diff", generationID: "gen-fair",
		domain: "aws_relationship_materialization", conflictDomain: reducerConflictDomainScope, conflictKey: "gate-blocked-key",
		updatedAt: now.Add(6 * time.Minute),
	})
	mustExecGateArgs(t, ctx, db, `INSERT INTO graph_projection_phase_state (
	    scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase, committed_at, updated_at
	) VALUES ('scope-gate-diff', 'gate-ready', 'gen-fair', 'gen-fair', 'cloud_resource_uid', 'canonical_nodes_committed', $1, $1)`, now)

	// Search-document rows keep the is_search_doc ordering path exercised.
	for i := 0; i < 2; i++ {
		insert(reducerFairnessWorkItem{
			workItemID: fmt.Sprintf("gate-search-%02d", i), scopeID: "scope-gate-diff", generationID: "gen-fair",
			domain: "eshu_search_document", conflictDomain: reducerConflictDomainScope, conflictKey: fmt.Sprintf("gate-search-key-%02d", i),
			updatedAt: now.Add(time.Duration(40+i) * time.Minute),
		})
	}

	// Clock edges between clockA (now+2h) and clockB (now+4h): a pending row
	// visible only at the late clock, and a claimed row live only at the
	// early clock.
	insert(reducerFairnessWorkItem{
		workItemID: "gate-visible-late", scopeID: "scope-gate-diff", generationID: "gen-fair",
		domain: "supply_chain_impact", conflictDomain: reducerConflictDomainScope, conflictKey: "gate-visible-late-key",
		updatedAt: now,
	})
	mustExecGateArgs(t, ctx, db, `UPDATE fact_work_items SET visible_at=$1 WHERE work_item_id='gate-visible-late'`, now.Add(3*time.Hour))
	insert(reducerFairnessWorkItem{
		workItemID: "gate-lease-edge", scopeID: "scope-gate-diff", generationID: "gen-fair",
		domain: "supply_chain_impact", conflictDomain: reducerConflictDomainScope, conflictKey: "gate-lease-edge-key",
		updatedAt: now,
	})
	mustExecGateArgs(t, ctx, db, `UPDATE fact_work_items SET status='claimed', lease_owner='gate-edge', claim_until=$1 WHERE work_item_id='gate-lease-edge'`, now.Add(3*time.Hour))
}

func seedGateScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, generationID string, now time.Time) {
	t.Helper()
	mustExecGateArgs(t, ctx, db, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES ($1, 'cloud', 'aws', $1, NULL, 'aws', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		scopeID, now, generationID)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ($1, $2, 'snapshot', 'fair', $3, $3, 'active', $3, NULL, '{}'::jsonb)`,
		generationID, scopeID, now)
}

func mustExecGateArgs(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("seed gate-precompute fixture: %v\nquery:\n%s\nargs: %#v", err, query, args)
	}
}
