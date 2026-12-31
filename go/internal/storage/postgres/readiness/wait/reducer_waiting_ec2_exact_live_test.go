// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wait_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12919 PR3d waiting-system proofs: an aws_relationship_ec2_instance_nodes_not_ready wait parked after the aws_resource phase already committed stays parked through the post-commit re-check and the audit (no tight spin), wakes in the ec2_instance_node_materialization phase Upsert, a pre-upgrade coarse phase_committed row still wakes on any phase Upsert, and a secrets_iam_endpoint_not_ready target_committed wait is never woken by a phase publish; disposable database per test, about 20 s locally; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_REDUCER_FAIRNESS_PROOF_DSN ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	secretsiam "github.com/eshu-hq/eshu/go/internal/reducer/security/secret/access"
)

// parkWaitRowDirectly seeds a retrying queue row parked on one wait key, the
// durable shape queue.Fail commits for a deferred intent.
func parkWaitRowDirectly(t *testing.T, ctx context.Context, db *sql.DB, id, scopeID, genID string, domain reducercontract.Domain, entry reducerqueue.WaitingDeferral, key string, at time.Time) {
	t.Helper()
	addOwnGateItem(t, ctx, db, id, scopeID, genID, domain, at.Add(-time.Minute))
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'retrying', failure_class = $2, visible_at = $3, updated_at = $3
WHERE work_item_id = $1`, id, entry.FailureClass, at.Add(reducerqueue.WaitingBackstopDelay)); err != nil {
		t.Fatalf("park queue row %s: %v", id, err)
	}
	if _, err := db.ExecContext(ctx, reducerqueue.InsertWaitingItemQuery,
		id, string(entry.WaitsForKind), key, scopeID, genID, string(domain), entry.FailureClass, at); err != nil {
		t.Fatalf("park wait row %s: %v", id, err)
	}
}

func canonicalPhaseRow(scopeID, genID, unit string) gpphase.PhaseState {
	now := time.Now().UTC()
	return gpphase.PhaseState{
		Key: gpphase.PhaseKey{
			ScopeID: scopeID, AcceptanceUnitID: unit, SourceRunID: genID,
			GenerationID: genID, Keyspace: gpphase.KeyspaceCloudResourceUID,
		},
		Phase: gpphase.PhaseCanonicalNodesCommitted, CommittedAt: now, UpdatedAt: now,
	}
}

// TestEC2ExactWaitStaysParkedUntilEC2PhaseCommitsLive is the #12919 defect-1
// proof on live Postgres: the aws_resource phase that claim-gated the intent
// is already committed, so a coarse park would self-wake at the post-commit
// re-check and spin; the exact EC2 park must stay parked through the re-check
// and the audit, then wake in the ec2_instance_node phase Upsert itself.
func TestEC2ExactWaitStaysParkedUntilEC2PhaseCommitsLive(t *testing.T) {
	ctx := context.Background()
	base, _ := openWaitingDB(t, ctx)
	clock := time.Now().UTC()
	const scopeID, genID, waiterID = "aws:111122223333:us-east-1:ec2", "ec2-gen-1", "ec2-wait-1"
	seedOwnGateScope(t, ctx, base, scopeID, genID, clock.Add(-time.Hour))

	phases := phase.NewGraphProjectionPhaseStateStore(postgres.SQLDB{DB: base})
	if err := phases.Upsert(ctx, []gpphase.PhaseState{
		canonicalPhaseRow(scopeID, genID, "aws_resource_materialization:"+scopeID),
	}); err != nil {
		t.Fatalf("publish aws_resource phase: %v", err)
	}

	entry, ok := reducerqueue.WaitingDeferralByClass()[cloud.AWSRelationshipEC2InstanceNodesNotReadyFailureClass]
	if !ok {
		t.Fatal("ec2 class has no deferral row")
	}
	intent := reducercontract.Intent{IntentID: waiterID, ScopeID: scopeID, GenerationID: genID, Domain: reducer.DomainAWSRelationshipMaterialization}
	key, ok := reducerqueue.WaitingKeyFor(intent, entry)
	if !ok {
		t.Fatal("reducerqueue.WaitingKeyFor ok = false")
	}
	parkWaitRowDirectly(t, ctx, base, waiterID, scopeID, genID, reducer.DomainAWSRelationshipMaterialization, entry, key, clock)

	if err := reducerqueue.RecheckParkedWaitingKey(ctx, postgres.SQLDB{DB: base}, nil, intent, entry, key, clock); err != nil {
		t.Fatalf("recheck parked ec2 wait: %v", err)
	}
	assertBackwardEvidenceParked(t, ctx, base, waiterID)

	reopened, _, _, err := reducerqueue.AuditWaitingItems(ctx, postgres.SQLDB{DB: base}, nil, clock, reducerqueue.DefaultWaitingAuditInterval, 10)
	if err != nil || reopened != 0 {
		t.Fatalf("audit reopened = %d err = %v, want 0 while ec2 phase is uncommitted", reopened, err)
	}
	assertBackwardEvidenceParked(t, ctx, base, waiterID)

	if err := phases.Upsert(ctx, []gpphase.PhaseState{
		canonicalPhaseRow(scopeID, genID, "ec2_instance_node_materialization:"+scopeID),
	}); err != nil {
		t.Fatalf("publish ec2 instance node phase: %v", err)
	}
	state := readWaitingRow(t, ctx, base, waiterID)
	if state.waitRows != 0 {
		t.Fatalf("wait rows after ec2 publish = %d, want 0", state.waitRows)
	}
	if !state.visibleAt.Valid || state.visibleAt.Time.After(time.Now().Add(time.Second)) {
		t.Fatalf("woken visible_at = %v, want <= now", state.visibleAt)
	}
}

// TestEC2CoarseLegacyWaitStillWakesOnPhaseUpsertLive proves rolling-upgrade
// safety: a coarse phase_committed row parked by a pre-#12919 pod for the
// same class still wakes on the next phase Upsert for its scope generation.
func TestEC2CoarseLegacyWaitStillWakesOnPhaseUpsertLive(t *testing.T) {
	ctx := context.Background()
	base, _ := openWaitingDB(t, ctx)
	clock := time.Now().UTC()
	const scopeID, genID, waiterID = "aws:111122223333:us-east-1:ec2", "ec2-gen-legacy", "ec2-wait-legacy"
	seedOwnGateScope(t, ctx, base, scopeID, genID, clock.Add(-time.Hour))

	legacy := reducerqueue.WaitingDeferral{
		FailureClass: cloud.AWSRelationshipEC2InstanceNodesNotReadyFailureClass,
		WaitsForKind: reducerqueue.WaitingKindPhaseCommitted, WakeSite: reducerqueue.WaitingWakeSiteInTx,
		ProvidingSave: "producer phase-commit upsert (graph_projection_phase_state)",
	}
	parkWaitRowDirectly(t, ctx, base, waiterID, scopeID, genID,
		reducer.DomainAWSRelationshipMaterialization, legacy, reducerqueue.WaitingScopeGenerationKey(scopeID, genID), clock)

	phases := phase.NewGraphProjectionPhaseStateStore(postgres.SQLDB{DB: base})
	if err := phases.Upsert(ctx, []gpphase.PhaseState{
		canonicalPhaseRow(scopeID, genID, "ec2_instance_node_materialization:"+scopeID),
	}); err != nil {
		t.Fatalf("publish ec2 phase over legacy wait: %v", err)
	}
	if state := readWaitingRow(t, ctx, base, waiterID); state.waitRows != 0 {
		t.Fatalf("legacy coarse wait rows after publish = %d, want 0", state.waitRows)
	}
}

// TestStatusBlockageExemptsObservabilityOnlyIntentsLive proves defect 3 on
// live Postgres: a pending observability-only intent (observability_topology
// entity key, the #12876 exemption) is not reported readiness-blocked, while
// a gated aws_relationship intent in the same scope still is.
func TestStatusBlockageExemptsObservabilityOnlyIntentsLive(t *testing.T) {
	ctx := context.Background()
	base, _ := openWaitingDB(t, ctx)
	clock := time.Now().UTC()
	const scopeID, genID = "obs-scope-1", "obs-gen-1"
	seedOwnGateScope(t, ctx, base, scopeID, genID, clock.Add(-time.Hour))
	addOwnGateItem(t, ctx, base, "obs-only-1", scopeID, genID, reducer.DomainObservabilityCoverageMaterialization, clock)
	addOwnGateItem(t, ctx, base, "obs-gated-1", scopeID, genID, reducer.DomainAWSRelationshipMaterialization, clock)
	if _, err := base.ExecContext(ctx, `
UPDATE fact_work_items
SET payload = jsonb_build_object('entity_key', 'observability_topology:' || $2::text, 'reason', 'topology observed', 'source_system', 'aws')
WHERE work_item_id = $1`, "obs-only-1", scopeID); err != nil {
		t.Fatalf("mark observability-only payload: %v", err)
	}

	blockages, err := listReducerConflictBlockages(ctx, postgres.SQLDB{DB: base}, clock.Add(time.Minute))
	if err != nil {
		t.Fatalf("list blockages: %v", err)
	}
	byDomain := map[string]bool{}
	for _, b := range blockages {
		byDomain[b.Domain] = true
	}
	if byDomain[string(reducer.DomainObservabilityCoverageMaterialization)] {
		t.Fatalf("observability-only intent reported blocked: %v", blockages)
	}
	if !byDomain[string(reducer.DomainAWSRelationshipMaterialization)] {
		t.Fatalf("gated aws_relationship intent not reported blocked (control): %v", blockages)
	}
}

// TestSecretsIAMTargetWaitIgnoresPhasePublishLive proves defect 2 on live
// Postgres: the reclassified target_committed wait is not woken by a phase
// publish for its own scope generation (the old phase_committed park
// self-woke there and spun).
func TestSecretsIAMTargetWaitIgnoresPhasePublishLive(t *testing.T) {
	ctx := context.Background()
	base, _ := openWaitingDB(t, ctx)
	clock := time.Now().UTC()
	const scopeID, genID, waiterID = "secrets-scope-1", "secrets-gen-1", "secrets-wait-1"
	seedOwnGateScope(t, ctx, base, scopeID, genID, clock.Add(-time.Hour))

	entry, ok := reducerqueue.WaitingDeferralByClass()[secretsiam.SecretsIAMEndpointNotReadyFailureClass]
	if !ok {
		t.Fatal("secrets_iam class has no deferral row")
	}
	parkWaitRowDirectly(t, ctx, base, waiterID, scopeID, genID,
		reducer.DomainSecretsIAMGraphProjection, entry, reducerqueue.WaitingScopeGenerationKey(scopeID, genID), clock)
	if state := readWaitingRow(t, ctx, base, waiterID); !state.waitKind.Valid || state.waitKind.String != string(reducerqueue.WaitingKindTargetCommitted) {
		t.Fatalf("secrets wait kind = %v, want target_committed", state.waitKind)
	}

	phases := phase.NewGraphProjectionPhaseStateStore(postgres.SQLDB{DB: base})
	if err := phases.Upsert(ctx, []gpphase.PhaseState{
		canonicalPhaseRow(scopeID, genID, scopeID),
	}); err != nil {
		t.Fatalf("publish own-scope phase: %v", err)
	}
	assertBackwardEvidenceParked(t, ctx, base, waiterID)
}
