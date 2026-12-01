// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11903 aws_cloud_image_materialization claim-time readiness gate proof on disposable PostgreSQL: verifies single and batch claim stay blocked until (cloud_resource_uid, canonical_nodes_committed, payload->>'entity_key') commits for the exact scope, generation, and entity key; gated by ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
)

// TestReducerQueueAWSCloudImageClaimGateReadinessLive proves the #11903 claim
// gate against real PostgreSQL for both single and batch claim paths:
//   - unclaimed while (cloud_resource_uid, canonical_nodes_committed, payload->>'entity_key') is absent,
//   - still unclaimed when readiness commits for a different generation,
//   - still unclaimed when readiness commits for a different entity key,
//   - immediately claimable once readiness commits for the exact (scope_id, generation_id, payload->>'entity_key').
func TestReducerQueueAWSCloudImageClaimGateReadinessLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the live AWS cloud-image claim-gate proof")
	}

	ctx := context.Background()
	database := openReducerFairnessDB(t, ctx, dsn)

	const (
		scopeID        = awsCloudImageReadinessTestScope
		genTarget      = "gen-aws-image-1"
		genOther       = "gen-aws-image-other"
		entityKey      = awsCloudImageReadinessTestEntityKey
		wrongEntityKey = "aws_resource_materialization:aws:123456789012:us-west-2:lambda"
		workItemID     = "reducer-aws-cloud-image-11903"
	)

	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES ($1, 'cloud', 'aws', $1, NULL, 'aws', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		scopeID, now, genTarget); err != nil {
		t.Fatalf("insert aws scope: %v", err)
	}
	for _, gen := range []struct {
		id     string
		status string
	}{
		{id: genTarget, status: "active"},
		{id: genOther, status: "superseded"},
	} {
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ($1, $2, 'snapshot', $1, $3, $3, $4, $3, NULL, '{}'::jsonb)`,
			gen.id, scopeID, now, gen.status); err != nil {
			t.Fatalf("insert generation %q: %v", gen.id, err)
		}
	}

	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
) VALUES (
    $1, $2, $3, 'reducer', $4, 'scope', $2, 'pending', 0,
    jsonb_build_object(
        'entity_key', $5::text,
        'reason', 'aws runtime resource facts observed',
        'fact_id', 'fact-aws-resource-11903',
        'source_system', 'aws'
    ),
    $6, $6
)`,
		workItemID, scopeID, genTarget, string(reducer.DomainAWSCloudImageMaterialization), entityKey, now); err != nil {
		t.Fatalf("insert aws_cloud_image_materialization work item: %v", err)
	}

	queue := ReducerQueue{
		database:      SQLDB{DB: database},
		LeaseOwner:    "aws-cloud-image-gate-proof",
		LeaseDuration: time.Minute,
		ClaimDomains:  []reducercontract.Domain{reducer.DomainAWSCloudImageMaterialization},
		Now:           func() time.Time { return now },
	}
	phaseStore := NewGraphProjectionPhaseStateStore(SQLDB{DB: database})

	assertUnclaimed := func(stage string) {
		t.Helper()
		if intent, claimed, err := queue.Claim(ctx); err != nil {
			t.Fatalf("%s: Claim() error = %v", stage, err)
		} else if claimed {
			t.Fatalf("%s: Claim() claimed %q prematurely, want unclaimed", stage, intent.IntentID)
		}
		if batch, err := queue.ClaimBatch(ctx, 4); err != nil {
			t.Fatalf("%s: ClaimBatch() error = %v", stage, err)
		} else if len(batch) != 0 {
			t.Fatalf("%s: ClaimBatch() claimed %d item(s) (%q) prematurely, want 0", stage, len(batch), batch[0].IntentID)
		}
	}

	// 1. Readiness absent: must stay unclaimed on both single and batch paths.
	assertUnclaimed("absent readiness")

	// 2. Readiness committed for a different generation: must NOT unblock.
	otherGenPhase, ok := gpphase.StateForIntent(
		gpphase.IntentAnchor{ScopeID: scopeID, GenerationID: genOther, EntityKeys: []string{entityKey}},
		gpphase.KeyspaceCloudResourceUID,
		gpphase.PhaseCanonicalNodesCommitted,
		now,
	)
	if !ok {
		t.Fatal("StateForIntent(otherGen) returned ok=false")
	}
	if err := phaseStore.Upsert(ctx, []gpphase.PhaseState{otherGenPhase}); err != nil {
		t.Fatalf("upsert other-generation phase: %v", err)
	}
	assertUnclaimed("different generation readiness")

	// 3. Readiness committed for a wrong entity key on the target generation: must NOT unblock.
	wrongEntityPhase, ok := gpphase.StateForIntent(
		gpphase.IntentAnchor{ScopeID: scopeID, GenerationID: genTarget, EntityKeys: []string{wrongEntityKey}},
		gpphase.KeyspaceCloudResourceUID,
		gpphase.PhaseCanonicalNodesCommitted,
		now,
	)
	if !ok {
		t.Fatal("StateForIntent(wrongEntity) returned ok=false")
	}
	if err := phaseStore.Upsert(ctx, []gpphase.PhaseState{wrongEntityPhase}); err != nil {
		t.Fatalf("upsert wrong-entity-key phase: %v", err)
	}
	assertUnclaimed("wrong entity key readiness")

	// 4. Readiness committed for the exact (scope_id, generation_id, payload->>'entity_key'):
	// immediately claimable on both single and batch claim paths.
	exactPhase, ok := gpphase.StateForIntent(
		gpphase.IntentAnchor{ScopeID: scopeID, GenerationID: genTarget, EntityKeys: []string{entityKey}},
		gpphase.KeyspaceCloudResourceUID,
		gpphase.PhaseCanonicalNodesCommitted,
		now,
	)
	if !ok {
		t.Fatal("StateForIntent(exact) returned ok=false")
	}
	if err := phaseStore.Upsert(ctx, []gpphase.PhaseState{exactPhase}); err != nil {
		t.Fatalf("upsert exact readiness phase: %v", err)
	}

	intent, claimed, err := queue.Claim(ctx)
	if err != nil {
		t.Fatalf("exact readiness: Claim() error = %v", err)
	}
	if !claimed {
		t.Fatal("exact readiness: Claim() claimed = false, want true")
	}
	if got, want := intent.IntentID, workItemID; got != want {
		t.Fatalf("Claim() intent_id = %q, want %q", got, want)
	}
	if got, want := intent.Domain, reducer.DomainAWSCloudImageMaterialization; got != want {
		t.Fatalf("Claim() domain = %q, want %q", got, want)
	}
	if got, want := intent.EntityKeys, []string{entityKey}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("Claim() entity keys = %v, want %v", got, want)
	}

	// Reset the item to pending and verify ClaimBatch also immediately claims it.
	if _, err := database.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'pending', lease_owner = NULL, claim_until = NULL, attempt_count = 0
WHERE work_item_id = $1`, workItemID); err != nil {
		t.Fatalf("reset work item for batch claim check: %v", err)
	}
	batch, err := queue.ClaimBatch(ctx, 4)
	if err != nil {
		t.Fatalf("exact readiness: ClaimBatch() error = %v", err)
	}
	if got, want := len(batch), 1; got != want {
		t.Fatalf("ClaimBatch() count = %d, want %d", got, want)
	}
	if got, want := batch[0].IntentID, workItemID; got != want {
		t.Fatalf("ClaimBatch()[0] intent_id = %q, want %q", got, want)
	}
	if got, want := batch[0].EntityKeys, []string{entityKey}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("ClaimBatch()[0] entity keys = %v, want %v", got, want)
	}
}
