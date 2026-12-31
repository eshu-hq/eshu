// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/activation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func seedProducerLockOrderScopeAndGen(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	scopeID, scopeKind, sourceSystem, collectorKind, genID string,
	at time.Time,
) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
   observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, $2, $3, $1, $4, $1, $5, $5, 'active', $6, '{}'::jsonb)`,
		scopeID, scopeKind, sourceSystem, collectorKind, at, genID); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'snapshot', $3, $3, 'active', $3)`,
		genID, scopeID, at); err != nil {
		t.Fatalf("seed generation %s: %v", genID, err)
	}
}

func seedProducerLockOrderFact(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	factID, scopeID, genID, factKind, sourceSystem, payload string,
	at time.Time,
) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
   source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES ($1, $2, $3, $4, $4 || ':' || $1, $5, $1, $6, $6, FALSE, $7::jsonb, fact_domain_family($4))`,
		factID, scopeID, genID, factKind, sourceSystem, at, payload); err != nil {
		t.Fatalf("seed fact %s: %v", factID, err)
	}
}

func seedProducerLockOrderWorkItem(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	workItemID, scopeID, genID, domain string,
	createdAt, updatedAt time.Time,
) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items
  (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, payload, created_at, updated_at)
VALUES ($1, $2, $3, 'reducer', $4, 'succeeded', 1, '{}'::jsonb, $5, $6)`,
		workItemID, scopeID, genID, domain, createdAt, updatedAt); err != nil {
		t.Fatalf("seed work item %s: %v", workItemID, err)
	}
}

func seedProducerLockOrderDriftFingerprint(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	workItemID, scopeID, genID, arn string,
	recordedAt time.Time,
) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO aws_drift_reopen_fingerprints
  (work_item_id, scope_id, generation_id, arn_ids, arn_payload_hashes, arn_fingerprint, logic_version, claimed_at, recorded_at)
VALUES ($1, $2, $3, ARRAY[$4]::text[], ARRAY['stale-hash']::text[], 'stale-fp', 1, $5, $5)
ON CONFLICT (work_item_id) DO UPDATE SET
  arn_fingerprint = EXCLUDED.arn_fingerprint,
  claimed_at = EXCLUDED.claimed_at,
  recorded_at = EXCLUDED.recorded_at`,
		workItemID, scopeID, genID, arn, recordedAt); err != nil {
		t.Fatalf("seed drift fingerprint %s: %v", workItemID, err)
	}
}

func seedAndClaimProducerObligation(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	scopeID, genID, workItemID, owner string,
	createdAt time.Time,
) activation.ProducerObligation {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO producer_activation_obligations (scope_id, generation_id, state, work_item_id, created_at)
VALUES ($1, $2, 'pending', $3, $4)`,
		scopeID, genID, workItemID, createdAt); err != nil {
		t.Fatalf("seed obligation %s/%s: %v", scopeID, genID, err)
	}
	claimed, err := activation.NewStore(SQLDB{DB: database}).ClaimProducerActivation(ctx, owner, time.Minute)
	if err != nil || claimed == nil {
		t.Fatalf("claim obligation %s/%s: claimed=%v err=%v", scopeID, genID, claimed != nil, err)
	}
	if claimed.ScopeID != scopeID || claimed.GenerationID != genID {
		t.Fatalf("claimed obligation = %s/%s, want %s/%s", claimed.ScopeID, claimed.GenerationID, scopeID, genID)
	}
	return *claimed
}

// runProducerSettleBlockerLive runs a deterministic two-row lock-order proof
// against SettleClaimedProducerActivation on real Postgres. The blocker
// transaction sets SET LOCAL deadlock_timeout = '100ms' so any AB-BA cycle
// surfaces as SQLSTATE 40P01 well before BeginProducerSettle's 1s
// lock_timeout (55P03) expires. It locks itemA, waits for Postgres to report
// the producer settle blocked behind it, then locks itemB and commits.
func runProducerSettleBlockerLive(
	t *testing.T,
	ctx context.Context,
	observer *sql.DB,
	targetDSN string,
	at time.Time,
	itemA, itemB, label string,
	work activation.ProducerObligation,
) map[string]int {
	t.Helper()
	reopenSQL := reducerqueue.ReopenSucceededReducerWork(telemetry.RequeueReasonMaintenanceReopen)
	blockerDB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	blocker, err := blockerDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin blocker: %v", err)
	}
	defer func() { _ = blocker.Rollback() }()
	if _, err := blocker.ExecContext(ctx, `SET LOCAL deadlock_timeout = '100ms'`); err != nil {
		t.Fatalf("set local deadlock_timeout: %v", err)
	}
	var blockerPID int
	if err := blocker.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&blockerPID); err != nil {
		t.Fatalf("blocker pid: %v", err)
	}
	if _, err := blocker.ExecContext(ctx, reopenSQL, at, itemA); err != nil {
		t.Fatalf("blocker reopen %s: %v", itemA, err)
	}

	type settleResult struct {
		counts  map[string]int
		outcome activation.ProducerOutcome
		err     error
	}
	contenderDB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	contenderDone := make(chan settleResult, 1)
	go func() {
		store := NewIngestionStore(SQLDB{DB: contenderDB})
		store.Now = func() time.Time { return at }
		counts, outcome, settleErr := store.SettleClaimedProducerActivation(ctx, work)
		contenderDone <- settleResult{counts: counts, outcome: outcome, err: settleErr}
	}()

	deadline := time.Now().Add(30 * time.Second)
	for {
		var waiting int
		if err := observer.QueryRowContext(ctx,
			`SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, blockerPID).Scan(&waiting); err != nil {
			t.Fatalf("poll blocked backends: %v", err)
		}
		if waiting > 0 {
			break
		}
		select {
		case res := <-contenderDone:
			t.Fatalf("%s finished (outcome=%q err=%v) without blocking behind blocker's lock on %s",
				label, res.outcome, res.err, itemA)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never blocked behind blocker on %s", label, itemA)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if _, err := blocker.ExecContext(ctx, reopenSQL, at, itemB); err != nil {
		if isDeadlock(err) {
			t.Fatalf("blocker hit 40P01 on %s: %s took locks out of L1/L2 order: %v", itemB, label, err)
		}
		t.Fatalf("blocker reopen %s: %v", itemB, err)
	}
	if err := blocker.Commit(); err != nil {
		t.Fatalf("commit blocker: %v", err)
	}

	res := <-contenderDone
	if res.err != nil {
		if isDeadlock(res.err) {
			t.Fatalf("%s hit 40P01: took locks out of L1/L2 order: %v", label, res.err)
		}
		t.Fatalf("%s error = %v", label, res.err)
	}
	if res.outcome != activation.ProducerCompleted {
		t.Fatalf("%s outcome = %q, want completed", label, res.outcome)
	}
	return res.counts
}

// TestSettleClaimedProducerActivationLockOrderLive proves on live PostgreSQL 18
// that SettleClaimedProducerActivation obeys maintenance lock-order rules L1
// and L2 (#11923): ascending work_item_id order within each domain,
// CrossScopeCorrelationReopenDomains order across domains
// (kubernetes_correlation_materialization -> container_image_identity ->
// aws_cloud_runtime_drift), merged state+config drift legs with hoisted
// transitioned-only fingerprint deletes, and zero deadlocks under concurrent
// interleaving with whole and targeted maintenance reopens.
func TestSettleClaimedProducerActivationLockOrderLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11923 producer-activation lock-order proof")
	}
	at := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)

	t.Run("deterministic_l1_oci_reverse_updated_at", func(t *testing.T) {
		ctx := context.Background()
		database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)

		const digest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		seedProducerLockOrderScopeAndGen(t, ctx, database, "oci:prod-l1", "container_registry_repository", "oci_registry", "oci_registry", "gen-prod-l1", at)
		seedProducerLockOrderFact(t, ctx, database, "prod-l1-manifest", "oci:prod-l1", "gen-prod-l1", "oci_registry.image_manifest", "oci_registry",
			fmt.Sprintf(`{"repository_id":"example/app","digest":"%s"}`, digest), at)

		const (
			itemA = "gen-oci-a/container_image_identity"
			itemB = "gen-oci-b/container_image_identity"
		)
		podPayload := fmt.Sprintf(`{"object_id":"pod-1","image_refs":["example/app@%s"],"containers":[{"name":"app","image":"example/app@%s","resolved_image_digest":"example/app@%s"}]}`,
			digest, digest, digest)
		seedProducerLockOrderScopeAndGen(t, ctx, database, "k8s:oci-a", "cluster", "kubernetes", "kubernetes_live", "gen-oci-a", at.Add(-time.Hour))
		seedProducerLockOrderFact(t, ctx, database, "pod-oci-a", "k8s:oci-a", "gen-oci-a", "kubernetes_live.pod_template", "kubernetes", podPayload, at.Add(-time.Hour))
		// itemB.updated_at < itemA.updated_at < obligation.created_at while itemA < itemB.
		seedProducerLockOrderWorkItem(t, ctx, database, itemA, "k8s:oci-a", "gen-oci-a", "container_image_identity", at.Add(-time.Hour), at.Add(-1*time.Minute))

		seedProducerLockOrderScopeAndGen(t, ctx, database, "k8s:oci-b", "cluster", "kubernetes", "kubernetes_live", "gen-oci-b", at.Add(-time.Hour))
		seedProducerLockOrderFact(t, ctx, database, "pod-oci-b", "k8s:oci-b", "gen-oci-b", "kubernetes_live.pod_template", "kubernetes", podPayload, at.Add(-time.Hour))
		seedProducerLockOrderWorkItem(t, ctx, database, itemB, "k8s:oci-b", "gen-oci-b", "container_image_identity", at.Add(-time.Hour), at.Add(-2*time.Minute))

		work := seedAndClaimProducerObligation(t, ctx, database, "oci:prod-l1", "gen-prod-l1", "obl-l1", "owner-l1", at)
		runProducerSettleBlockerLive(t, ctx, database, targetDSN, at, itemA, itemB, "producer settle L1 OCI", work)
	})

	t.Run("deterministic_l2_k8s_before_identity", func(t *testing.T) {
		ctx := context.Background()
		database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)

		const digest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
		seedProducerLockOrderScopeAndGen(t, ctx, database, "oci:prod-l2", "container_registry_repository", "oci_registry", "oci_registry", "gen-prod-l2", at)
		seedProducerLockOrderFact(t, ctx, database, "prod-l2-manifest", "oci:prod-l2", "gen-prod-l2", "oci_registry.image_manifest", "oci_registry",
			fmt.Sprintf(`{"repository_id":"example/app","digest":"%s"}`, digest), at)

		const (
			k8sItem = "gen-l2-c/kubernetes_correlation_materialization"
			idItem  = "gen-l2-c/container_image_identity"
		)
		podPayload := fmt.Sprintf(`{"object_id":"pod-l2","image_refs":["example/app@%s"],"containers":[{"name":"app","image":"example/app@%s","resolved_image_digest":"example/app@%s"}]}`,
			digest, digest, digest)
		seedProducerLockOrderScopeAndGen(t, ctx, database, "k8s:l2-c", "cluster", "kubernetes", "kubernetes_live", "gen-l2-c", at.Add(-time.Hour))
		seedProducerLockOrderFact(t, ctx, database, "pod-l2-c", "k8s:l2-c", "gen-l2-c", "kubernetes_live.pod_template", "kubernetes", podPayload, at.Add(-time.Hour))
		seedProducerLockOrderWorkItem(t, ctx, database, k8sItem, "k8s:l2-c", "gen-l2-c", "kubernetes_correlation_materialization", at.Add(-time.Hour), at.Add(-time.Minute))
		seedProducerLockOrderWorkItem(t, ctx, database, idItem, "k8s:l2-c", "gen-l2-c", "container_image_identity", at.Add(-time.Hour), at.Add(-time.Minute))

		work := seedAndClaimProducerObligation(t, ctx, database, "oci:prod-l2", "gen-prod-l2", "obl-l2", "owner-l2", at)
		runProducerSettleBlockerLive(t, ctx, database, targetDSN, at, k8sItem, idItem, "producer settle L2 k8s before identity", work)
	})

	t.Run("deterministic_l1_drift_merged_state_and_config_legs", func(t *testing.T) {
		ctx := context.Background()
		database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)

		const (
			stateARN  = "arn:aws:ec2:us-east-1:123456789012:instance/i-state-leg"
			configARN = "arn:aws:ec2:us-east-1:123456789012:instance/i-config-leg"
			driftA    = "gen-drift-a/aws_cloud_runtime_drift"
			driftB    = "gen-drift-b/aws_cloud_runtime_drift"
			driftC    = "gen-drift-c/aws_cloud_runtime_drift"
		)
		// Mixed producer carries BOTH a state-leg ARN and a config-leg backend kind (s3).
		seedProducerLockOrderScopeAndGen(t, ctx, database, "git:prod-drift-l1", "repository", "git", "git", "gen-prod-drift-l1", at)
		seedProducerLockOrderFact(t, ctx, database, "prod-drift-state", "git:prod-drift-l1", "gen-prod-drift-l1", "terraform_state_resource", "terraform",
			fmt.Sprintf(`{"attributes":{"arn":"%s"}}`, stateARN), at)
		seedProducerLockOrderFact(t, ctx, database, "prod-drift-cfg", "git:prod-drift-l1", "gen-prod-drift-l1", "file", "git",
			`{"path":"backend.tf","parsed_file_data":{"terraform_backends":[{"backend_kind":"s3"}]}}`, at)

		// Active s3 state_snapshot scope connects config-leg backend kind 's3' to configARN.
		seedProducerLockOrderScopeAndGen(t, ctx, database, "state_snapshot:s3:owned-l1", "terraform_state", "terraform", "terraform_state", "gen-state-l1", at)
		seedProducerLockOrderFact(t, ctx, database, "state-cfg-arn", "state_snapshot:s3:owned-l1", "gen-state-l1", "terraform_state_resource", "terraform",
			fmt.Sprintf(`{"attributes":{"arn":"%s"}}`, configARN), at)

		// driftA matches CONFIG leg only; driftB and driftC match STATE leg only.
		// driftA < driftB < driftC. Without merging both legs before locking, the state leg
		// locks driftB before config leg blocks on driftA -> 40P01 against a blocker locking driftA then driftB.
		seedProducerLockOrderScopeAndGen(t, ctx, database, "aws:acct:us-east-1:a", "cloud_account", "aws", "aws", "gen-drift-a", at.Add(-time.Hour))
		seedProducerLockOrderFact(t, ctx, database, "aws-res-a", "aws:acct:us-east-1:a", "gen-drift-a", "aws_resource", "aws",
			fmt.Sprintf(`{"arn":"%s"}`, configARN), at.Add(-time.Hour))
		seedProducerLockOrderWorkItem(t, ctx, database, driftA, "aws:acct:us-east-1:a", "gen-drift-a", "aws_cloud_runtime_drift", at.Add(-time.Hour), at.Add(-3*time.Minute))
		seedProducerLockOrderDriftFingerprint(t, ctx, database, driftA, "aws:acct:us-east-1:a", "gen-drift-a", configARN, at.Add(-2*time.Hour))

		seedProducerLockOrderScopeAndGen(t, ctx, database, "aws:acct:us-east-1:b", "cloud_account", "aws", "aws", "gen-drift-b", at.Add(-time.Hour))
		seedProducerLockOrderFact(t, ctx, database, "aws-res-b", "aws:acct:us-east-1:b", "gen-drift-b", "aws_resource", "aws",
			fmt.Sprintf(`{"arn":"%s"}`, stateARN), at.Add(-time.Hour))
		seedProducerLockOrderWorkItem(t, ctx, database, driftB, "aws:acct:us-east-1:b", "gen-drift-b", "aws_cloud_runtime_drift", at.Add(-time.Hour), at.Add(-2*time.Minute))
		seedProducerLockOrderDriftFingerprint(t, ctx, database, driftB, "aws:acct:us-east-1:b", "gen-drift-b", stateARN, at.Add(-2*time.Hour))

		seedProducerLockOrderScopeAndGen(t, ctx, database, "aws:acct:us-east-1:c", "cloud_account", "aws", "aws", "gen-drift-c", at.Add(-time.Hour))
		seedProducerLockOrderFact(t, ctx, database, "aws-res-c", "aws:acct:us-east-1:c", "gen-drift-c", "aws_resource", "aws",
			fmt.Sprintf(`{"arn":"%s"}`, stateARN), at.Add(-time.Hour))
		seedProducerLockOrderWorkItem(t, ctx, database, driftC, "aws:acct:us-east-1:c", "gen-drift-c", "aws_cloud_runtime_drift", at.Add(-time.Hour), at.Add(-1*time.Minute))
		seedProducerLockOrderDriftFingerprint(t, ctx, database, driftC, "aws:acct:us-east-1:c", "gen-drift-c", stateARN, at.Add(-2*time.Hour))

		work := seedAndClaimProducerObligation(t, ctx, database, "git:prod-drift-l1", "gen-prod-drift-l1", "obl-drift-l1", "owner-drift-l1", at)
		counts := runProducerSettleBlockerLive(t, ctx, database, targetDSN, at, driftA, driftB, "producer settle L1 merged drift legs", work)

		// Blocker transitioned driftA and driftB; producer settle must transition ONLY driftC
		// and clear ONLY driftC's aws_drift_reopen_fingerprints row.
		if counts["aws_cloud_runtime_drift"] != 1 {
			t.Fatalf("counts = %v, want aws_cloud_runtime_drift=1 (driftC only)", counts)
		}
		var remaining []string
		rows, err := database.QueryContext(ctx, `SELECT work_item_id FROM aws_drift_reopen_fingerprints ORDER BY work_item_id COLLATE "C"`)
		if err != nil {
			t.Fatalf("query remaining fingerprints: %v", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatalf("scan fingerprint id: %v", err)
			}
			remaining = append(remaining, id)
		}
		_ = rows.Close()
		if len(remaining) != 2 || remaining[0] != driftA || remaining[1] != driftB {
			t.Fatalf("remaining aws_drift_reopen_fingerprints = %v, want [%s %s] (driftC deleted, blocker-reopened driftA/driftB retained)",
				remaining, driftA, driftB)
		}
	})

	t.Run("concurrent_interleave_with_whole_and_targeted_reopen_zero_deadlocks", func(t *testing.T) {
		ctx := context.Background()
		database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)

		const (
			digest        = "sha256:4444444444444444444444444444444444444444444444444444444444444444"
			stateARN      = "arn:aws:ec2:us-east-1:123456789012:instance/i-interleave-state"
			configARN     = "arn:aws:ec2:us-east-1:123456789012:instance/i-interleave-config"
			numPartitions = 6
			rounds        = 10
		)

		// Seed active state scope for config-leg drift two-hop.
		seedProducerLockOrderScopeAndGen(t, ctx, database, "state_snapshot:s3:interleave", "terraform_state", "terraform", "terraform_state", "gen-state-interleave", at)
		seedProducerLockOrderFact(t, ctx, database, "state-interleave-cfg", "state_snapshot:s3:interleave", "gen-state-interleave", "terraform_state_resource", "terraform",
			fmt.Sprintf(`{"attributes":{"arn":"%s"}}`, configARN), at)

		// Seed two distinct active producers, each carrying OCI + state-leg + config-leg evidence.
		for _, suffix := range []string{"a", "b"} {
			scopeID := "git:prod-interleave-" + suffix
			genID := "gen-prod-interleave-" + suffix
			seedProducerLockOrderScopeAndGen(t, ctx, database, scopeID, "repository", "git", "git", genID, at)
			seedProducerLockOrderFact(t, ctx, database, "prod-oci-"+suffix, scopeID, genID, "oci_registry.image_manifest", "oci_registry",
				fmt.Sprintf(`{"repository_id":"example/app","digest":"%s"}`, digest), at)
			seedProducerLockOrderFact(t, ctx, database, "prod-state-"+suffix, scopeID, genID, "terraform_state_resource", "terraform",
				fmt.Sprintf(`{"attributes":{"arn":"%s"}}`, stateARN), at)
			seedProducerLockOrderFact(t, ctx, database, "prod-cfg-"+suffix, scopeID, genID, "file", "git",
				`{"path":"backend.tf","parsed_file_data":{"terraform_backends":[{"backend_kind":"s3"}]}}`, at)
		}

		// Seed shared consumer partitions carrying all 3 shared domains plus
		// producer-only cloud_inventory_admission.
		podPayload := fmt.Sprintf(`{"object_id":"pod-int","image_refs":["example/app@%s"],"containers":[{"name":"app","image":"example/app@%s","resolved_image_digest":"example/app@%s"}]}`,
			digest, digest, digest)
		domains := []string{
			"kubernetes_correlation_materialization",
			"container_image_identity",
			"aws_cloud_runtime_drift",
			"cloud_inventory_admission",
		}
		partitions := make([]backfill.ScopeGenerationPartition, 0, numPartitions)
		for i := 0; i < numPartitions; i++ {
			scopeID := fmt.Sprintf("part:int-%02d", i)
			genID := fmt.Sprintf("gen-int-%02d", i)
			partitions = append(partitions, backfill.ScopeGenerationPartition{ScopeID: scopeID, GenerationID: genID})
			seedProducerLockOrderScopeAndGen(t, ctx, database, scopeID, "cluster", "kubernetes", "kubernetes_live", genID, at.Add(-time.Hour))
			seedProducerLockOrderFact(t, ctx, database, fmt.Sprintf("pod-int-%02d", i), scopeID, genID, "kubernetes_live.pod_template", "kubernetes", podPayload, at.Add(-time.Hour))
			arn := stateARN
			if i%2 == 1 {
				arn = configARN
			}
			seedProducerLockOrderFact(t, ctx, database, fmt.Sprintf("aws-int-%02d", i), scopeID, genID, "aws_resource", "aws",
				fmt.Sprintf(`{"arn":"%s"}`, arn), at.Add(-time.Hour))
			for _, domain := range domains {
				id := fmt.Sprintf("%s/%s", genID, domain)
				seedProducerLockOrderWorkItem(t, ctx, database, id, scopeID, genID, domain, at.Add(-time.Hour), at.Add(-time.Duration(i+1)*time.Second))
			}
		}

		conns := make([]*sql.DB, 5)
		for i := range conns {
			conns[i] = openReducerFairnessClaimerDB(t, ctx, targetDSN)
		}
		subsetA := partitions[0:4]
		subsetB := partitions[2:6]

		for round := 0; round < rounds; round++ {
			roundAt := at.Add(time.Duration(round+1) * time.Hour)
			// Reset all consumer work items to succeeded with reverse-ID updated_at < roundAt.
			for i, p := range partitions {
				itemUpdatedAt := roundAt.Add(-time.Duration(i+1) * time.Second)
				if _, err := database.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'succeeded', reopened_at = NULL, updated_at = $1,
    lease_owner = NULL, claim_until = NULL, next_attempt_at = NULL
WHERE scope_id = $2`, itemUpdatedAt, p.ScopeID); err != nil {
					t.Fatalf("round %d reset work items for %s: %v", round, p.ScopeID, err)
				}
				arn := stateARN
				if i%2 == 1 {
					arn = configARN
				}
				seedProducerLockOrderDriftFingerprint(t, ctx, database,
					fmt.Sprintf("%s/aws_cloud_runtime_drift", p.GenerationID),
					p.ScopeID, p.GenerationID, arn, roundAt.Add(-48*time.Hour))
			}
			if _, err := database.ExecContext(ctx, `DELETE FROM producer_activation_obligations`); err != nil {
				t.Fatalf("round %d clear obligations: %v", round, err)
			}
			claimA := seedAndClaimProducerObligation(t, ctx, database, "git:prod-interleave-a", "gen-prod-interleave-a",
				fmt.Sprintf("obl-int-a-%d", round), fmt.Sprintf("owner-a-%d", round), roundAt)
			claimB := seedAndClaimProducerObligation(t, ctx, database, "git:prod-interleave-b", "gen-prod-interleave-b",
				fmt.Sprintf("obl-int-b-%d", round), fmt.Sprintf("owner-b-%d", round), roundAt)

			var wg sync.WaitGroup
			errs := make(chan error, len(conns))
			start := make(chan struct{})
			for k, conn := range conns {
				wg.Add(1)
				go func(idx int, c *sql.DB) {
					defer wg.Done()
					<-start
					store := NewIngestionStore(SQLDB{DB: c})
					store.Now = func() time.Time { return roundAt.Add(time.Duration(idx+1) * time.Second) }
					switch idx {
					case 0:
						_, outcome, err := store.SettleClaimedProducerActivation(ctx, claimA)
						if err == nil && outcome != activation.ProducerCompleted {
							err = fmt.Errorf("producer settle A outcome = %q, want completed", outcome)
						}
						errs <- err
					case 1:
						_, outcome, err := store.SettleClaimedProducerActivation(ctx, claimB)
						if err == nil && outcome != activation.ProducerCompleted {
							err = fmt.Errorf("producer settle B outcome = %q, want completed", outcome)
						}
						errs <- err
					case 2:
						errs <- store.reopenMaintenanceWorkItemsInTransaction(ctx, nil, nil, map[backfill.ScopeGenerationPartition]struct{}{})
					case 3:
						_, err := store.TargetedStore().ReopenTargetedMaintenanceWorkItems(ctx, nil, nil, subsetA, map[backfill.ScopeGenerationPartition]struct{}{})
						errs <- err
					case 4:
						_, err := store.TargetedStore().ReopenTargetedMaintenanceWorkItems(ctx, nil, nil, subsetB, map[backfill.ScopeGenerationPartition]struct{}{})
						errs <- err
					}
				}(k, conn)
			}
			close(start)
			wg.Wait()
			close(errs)

			for err := range errs {
				if isDeadlock(err) {
					t.Fatalf("round %d hit 40P01 deadlock: %v", round, err)
				}
				if err != nil {
					t.Fatalf("round %d concurrent error: %v", round, err)
				}
			}

			wantItems := numPartitions * len(domains)
			if got := f2LiveCount(t, ctx, database, `SELECT count(*) FROM fact_work_items WHERE scope_id LIKE 'part:int-%' AND status = 'pending'`); got != wantItems {
				t.Fatalf("round %d pending items = %d, want %d", round, got, wantItems)
			}
			if got := f2LiveCount(t, ctx, database, `SELECT count(*) FROM producer_activation_obligations WHERE state = 'completed'`); got != 2 {
				t.Fatalf("round %d completed obligations = %d, want 2", round, got)
			}
		}
	})

	t.Run("deterministic_l1_l2_cloud_inventory_admission_after_drift", func(t *testing.T) {
		ctx := context.Background()
		database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)

		const (
			stateARN = "arn:aws:ec2:us-east-1:123456789012:instance/i-adm-state-leg"
			driftA   = "gen-adm-a/aws_cloud_runtime_drift"
			admA     = "gen-adm-a/cloud_inventory_admission"
			admB     = "gen-adm-b/cloud_inventory_admission"
		)
		seedProducerLockOrderScopeAndGen(t, ctx, database, "state_snapshot:s3:prod-adm-l2", "terraform_state", "terraform", "terraform_state", "gen-prod-adm-l2", at)
		seedProducerLockOrderFact(t, ctx, database, "prod-adm-state", "state_snapshot:s3:prod-adm-l2", "gen-prod-adm-l2", "terraform_state_resource", "terraform",
			fmt.Sprintf(`{"attributes":{"arn":"%s"}}`, stateARN), at)

		seedProducerLockOrderScopeAndGen(t, ctx, database, "aws:acct:us-east-1:adm-a", "cloud_account", "aws", "aws", "gen-adm-a", at.Add(-time.Hour))
		seedProducerLockOrderFact(t, ctx, database, "aws-adm-a", "aws:acct:us-east-1:adm-a", "gen-adm-a", "aws_resource", "aws",
			fmt.Sprintf(`{"arn":"%s"}`, stateARN), at.Add(-time.Hour))
		seedProducerLockOrderWorkItem(t, ctx, database, driftA, "aws:acct:us-east-1:adm-a", "gen-adm-a", "aws_cloud_runtime_drift", at.Add(-time.Hour), at.Add(-2*time.Minute))
		seedProducerLockOrderWorkItem(t, ctx, database, admA, "aws:acct:us-east-1:adm-a", "gen-adm-a", "cloud_inventory_admission", at.Add(-time.Hour), at.Add(-1*time.Minute))

		seedProducerLockOrderScopeAndGen(t, ctx, database, "aws:acct:us-east-1:adm-b", "cloud_account", "aws", "aws", "gen-adm-b", at.Add(-time.Hour))
		seedProducerLockOrderFact(t, ctx, database, "aws-adm-b", "aws:acct:us-east-1:adm-b", "gen-adm-b", "aws_resource", "aws",
			fmt.Sprintf(`{"arn":"%s"}`, stateARN), at.Add(-time.Hour))
		seedProducerLockOrderWorkItem(t, ctx, database, admB, "aws:acct:us-east-1:adm-b", "gen-adm-b", "cloud_inventory_admission", at.Add(-time.Hour), at.Add(-3*time.Minute))

		work := seedAndClaimProducerObligation(t, ctx, database, "state_snapshot:s3:prod-adm-l2", "gen-prod-adm-l2", "obl-adm-l2", "owner-adm-l2", at)
		// L2: driftA locks before admA; L1: admA locks before admB even though admB.updated_at < admA.updated_at.
		counts := runProducerSettleBlockerLive(t, ctx, database, targetDSN, at, driftA, admA, "producer settle L2 drift before cloud_inventory_admission", work)
		if counts["cloud_inventory_admission"] != 1 {
			t.Fatalf("counts = %v, want cloud_inventory_admission=1 (admB only, admA reopened by blocker)", counts)
		}
	})

	t.Run("phase1_reads_hoisted_outside_tx_zero_locks", func(t *testing.T) {
		runProducerSettlePhase1HoistLiveSubtest(t, dsn, at)
	})
}

// TestSettleClaimedProducerActivationCloudInventoryAdmissionLive proves on live
// PostgreSQL 18 (#12419 F4/Adv-5) that:
//  1. Activating a terraform_state_resource generation reopens ONLY the
//     intersecting AWS scope's succeeded cloud_inventory_admission work item
//     (leaving disjoint AWS scopes untouched).
//  2. Whole-corpus repo maintenance (reopenMaintenanceWorkItemsInTransaction)
//     NEVER reopens cloud_inventory_admission items.
//  3. Settling quiesces cleanly with zero repeated reopens once the obligation
//     is completed.
func TestSettleClaimedProducerActivationCloudInventoryAdmissionLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #12419 cloud_inventory_admission producer-activation live proof")
	}
	ctx := context.Background()
	database, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Date(2026, time.December, 9, 12, 0, 0, 0, time.UTC)

	const (
		matchedARN  = "arn:aws:s3:::prod-managed-bucket-12419"
		disjointARN = "arn:aws:s3:::prod-unmanaged-bucket-12419"
		matchedItem = "gen-aws-matched/cloud_inventory_admission"
		otherItem   = "gen-aws-other/cloud_inventory_admission"
	)

	seedProducerLockOrderScopeAndGen(t, ctx, database, "aws:cloud:123456789012:us-east-1:s3", "aws_cloud", "aws", "aws", "gen-aws-matched", at.Add(-time.Hour))
	seedProducerLockOrderFact(t, ctx, database, "aws-matched-fact", "aws:cloud:123456789012:us-east-1:s3", "gen-aws-matched", "aws_resource", "aws",
		fmt.Sprintf(`{"arn":"%s"}`, matchedARN), at.Add(-time.Hour))
	seedProducerLockOrderWorkItem(t, ctx, database, matchedItem, "aws:cloud:123456789012:us-east-1:s3", "gen-aws-matched", "cloud_inventory_admission", at.Add(-time.Hour), at.Add(-5*time.Minute))

	seedProducerLockOrderScopeAndGen(t, ctx, database, "aws:cloud:999999999999:us-west-2:s3", "aws_cloud", "aws", "aws", "gen-aws-other", at.Add(-time.Hour))
	seedProducerLockOrderFact(t, ctx, database, "aws-other-fact", "aws:cloud:999999999999:us-west-2:s3", "gen-aws-other", "aws_resource", "aws",
		fmt.Sprintf(`{"arn":"%s"}`, disjointARN), at.Add(-time.Hour))
	seedProducerLockOrderWorkItem(t, ctx, database, otherItem, "aws:cloud:999999999999:us-west-2:s3", "gen-aws-other", "cloud_inventory_admission", at.Add(-time.Hour), at.Add(-5*time.Minute))

	store := NewIngestionStore(SQLDB{DB: database})
	store.Now = func() time.Time { return at }

	// 1. Whole-corpus maintenance must NOT reopen cloud_inventory_admission.
	if err := store.reopenMaintenanceWorkItemsInTransaction(ctx, nil, nil, map[backfill.ScopeGenerationPartition]struct{}{}); err != nil {
		t.Fatalf("reopenMaintenanceWorkItemsInTransaction: %v", err)
	}
	for _, id := range []string{matchedItem, otherItem} {
		var status string
		if err := database.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&status); err != nil {
			t.Fatalf("query status %s: %v", id, err)
		}
		if status != "succeeded" {
			t.Fatalf("work item %s status after whole-corpus maintenance = %q, want succeeded", id, status)
		}
	}

	// 2. Activate terraform_state_resource generation carrying matchedARN and settle obligation.
	seedProducerLockOrderScopeAndGen(t, ctx, database, "state_snapshot:s3:12419-live", "state_snapshot", "terraform_state", "terraform_state", "gen-state-12419", at)
	seedProducerLockOrderFact(t, ctx, database, "tsr-12419-matched", "state_snapshot:s3:12419-live", "gen-state-12419", "terraform_state_resource", "terraform_state",
		fmt.Sprintf(`{"address":"aws_s3_bucket.managed","mode":"managed","attributes":{"arn":"%s"}}`, matchedARN), at)

	if _, err := database.ExecContext(ctx, `
INSERT INTO producer_activation_obligations (scope_id, generation_id, state, work_item_id, created_at)
VALUES ('state_snapshot:s3:12419-live', 'gen-state-12419', 'pending', 'obl-12419-adm', $1)`, at); err != nil {
		t.Fatalf("seed producer obligation: %v", err)
	}

	counts, err := SettleProducerActivations(ctx, database)
	if err != nil {
		t.Fatalf("SettleProducerActivations: %v", err)
	}
	if counts["cloud_inventory_admission"] != 1 {
		t.Fatalf("first settle counts = %v, want cloud_inventory_admission=1", counts)
	}

	var matchedStatus, otherStatus string
	if err := database.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, matchedItem).Scan(&matchedStatus); err != nil {
		t.Fatalf("query matchedItem status: %v", err)
	}
	if err := database.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, otherItem).Scan(&otherStatus); err != nil {
		t.Fatalf("query otherItem status: %v", err)
	}
	if matchedStatus != "pending" || otherStatus != "succeeded" {
		t.Fatalf("statuses after settle: matched=%q other=%q, want matched=pending other=succeeded", matchedStatus, otherStatus)
	}

	// 3. Quiescence: a second settle claims nothing and reopens zero items.
	counts2, err := SettleProducerActivations(ctx, database)
	if err != nil {
		t.Fatalf("second SettleProducerActivations: %v", err)
	}
	if len(counts2) != 0 {
		t.Fatalf("second settle counts = %v, want empty (quiesced)", counts2)
	}
	if got := f2LiveCount(t, ctx, database, `SELECT count(*) FROM producer_activation_obligations WHERE state = 'completed'`); got != 1 {
		t.Fatalf("completed obligations = %d, want 1", got)
	}
}
