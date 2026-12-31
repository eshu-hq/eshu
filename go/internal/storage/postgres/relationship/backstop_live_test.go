// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/backstop"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type querySpyDB struct {
	pgshared.SQLDB
	argoCDProbes   atomic.Int64
	workItemWrites atomic.Int64
	targetedWrites atomic.Int64
	txBegins       atomic.Int64
	// claimBatches and releaseBatches count partition lease batches
	// (#12568), each one transaction sent in one flush.
	claimBatches   atomic.Int64
	releaseBatches atomic.Int64
}

func (s *querySpyDB) recordQuery(query string) {
	if strings.Contains(query, "argoproj.io") || strings.Contains(query, "argocd_applications") {
		s.argoCDProbes.Add(1)
	}
	if strings.Contains(query, "UPDATE fact_work_items") {
		s.workItemWrites.Add(1)
	}
	if strings.Contains(query, "INSERT INTO graph_projection_phase_state") ||
		strings.Contains(query, "INSERT INTO deferred_backfill_partition_memo") ||
		strings.Contains(query, "pg_advisory_xact_lock(hashtext($1), hashtext($2))") {
		s.targetedWrites.Add(1)
	}
}

func (s *querySpyDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	s.recordQuery(query)
	return s.SQLDB.QueryContext(ctx, query, args...)
}

func (s *querySpyDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	s.recordQuery(query)
	return s.SQLDB.ExecContext(ctx, query, args...)
}

func (s *querySpyDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := s.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	s.txBegins.Add(1)
	return &querySpyTx{Transaction: tx, spy: s}, nil
}

type querySpyTx struct {
	db.Transaction
	spy *querySpyDB
}

func (t *querySpyTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	t.spy.recordQuery(query)
	return t.Transaction.QueryContext(ctx, query, args...)
}

func (t *querySpyTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	t.spy.recordQuery(query)
	return t.Transaction.ExecContext(ctx, query, args...)
}

func newBackstopLiveInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("backstop-live-proof"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return inst, reader
}

func liveBackstopRepoSeed(t *testing.T, ctx context.Context, database *sql.DB, scopeID, genID, repoID, repoName string, at time.Time) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES (
    $1, 'repository', 'git', $1, 'git', $1, $3, $3, 'active', $2
) ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id`,
		scopeID, genID, at); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta,
    observed_at, ingested_at, activated_at, status
) VALUES ($2, $1, 'snapshot', FALSE, $3, $3, $3, 'active')
ON CONFLICT (generation_id) DO NOTHING`, scopeID, genID, at); err != nil {
		t.Fatalf("seed generation %s: %v", genID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
) VALUES (
    $1, $2, $3, 'repository', $1, 'git', $1, $4, $4, $5::jsonb, fact_domain_family('repository')
) ON CONFLICT DO NOTHING`,
		"repo-fact-"+genID, scopeID, genID, at,
		fmt.Sprintf(`{"repo_id":%q,"name":%q}`, repoID, repoName)); err != nil {
		t.Fatalf("seed repo fact %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO relationship_generations (generation_id, scope, status, created_at, activated_at)
VALUES ($1, $2, 'active', $3, $3) ON CONFLICT (generation_id) DO NOTHING`, genID, scopeID, at); err != nil {
		t.Fatalf("seed relationship generation %s: %v", genID, err)
	}
}

func liveBackstopSeedTerraformFact(t *testing.T, ctx context.Context, database *sql.DB, factID, scopeID, genID, targetName string, at time.Time) {
	t.Helper()
	payload := fmt.Sprintf(`{"relative_path":"main.tf","parsed_file_data":{"terraform_modules":[{"source":"git::https://github.com/org/%s.git"}]}}`, targetName)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
) VALUES (
    $1, $2, $3, 'file', $1, 'git', $1, $4, $4, $5::jsonb, fact_domain_family('file')
)`, factID, scopeID, genID, at, payload); err != nil {
		t.Fatalf("seed terraform fact %s: %v", factID, err)
	}
}

func liveBackstopSeedSucceededWorkItem(t *testing.T, ctx context.Context, database *sql.DB, id, scopeID, genID string, domain reducercontract.Domain, at time.Time) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain,
    status, attempt_count, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'reducer', $4, 'succeeded', 1, '{}'::jsonb, $5, $5)
ON CONFLICT (work_item_id) DO UPDATE SET status = 'succeeded', updated_at = EXCLUDED.updated_at`,
		id, scopeID, genID, string(domain), at); err != nil {
		t.Fatalf("seed work item %s: %v", id, err)
	}
}

func liveBackstopDrainArgoCDIndex(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	sqlDB := pgshared.SQLDB{DB: database}
	for {
		n, err := backfill.BackfillArgoCDManifestScopeIndex(ctx, sqlDB, 250)
		if err != nil {
			t.Fatalf("BackfillArgoCDManifestScopeIndex: %v", err)
		}
		if n == 0 {
			break
		}
	}
	if _, err := database.ExecContext(ctx, `ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records; ANALYZE argocd_manifest_scope_index;`); err != nil {
		t.Fatalf("ANALYZE after backfill: %v", err)
	}
}

func liveBackstopSeedSteadyStateCorrelations(t *testing.T, ctx context.Context, database *sql.DB, scopeID, genID, repoID, prefix string, at time.Time) {
	t.Helper()
	ing := pgingestion.NewIngestionStore(pgshared.SQLDB{DB: database})
	rel := NewRelationshipStore(pgshared.SQLDB{DB: database})

	liveBackstopSeedSucceededWorkItem(t, ctx, database, prefix+"-dm", scopeID, genID, reducer.DomainDeploymentMapping, at)
	liveBackstopSeedSucceededWorkItem(t, ctx, database, prefix+"-ci", scopeID, genID, reducer.DomainCodeImportRepoEdge, at)

	// Record valid corpus reopen fingerprints for DU, WL, SC.
	fp := readFingerprintGateInput(t, ctx, database, []string{repoID})
	for _, entry := range []struct {
		suffix string
		domain reducercontract.Domain
		record func(context.Context, string, time.Time, reducercontract.ResolvedReadFingerprint) error
	}{
		{"-du", reducer.DomainDeployableUnitCorrelation, rel.RecordDeployableUnitReopenFingerprint},
		{"-wl", reducer.DomainWorkloadMaterialization, rel.RecordWorkloadMaterializationReopenFingerprint},
		{"-sc", reducer.DomainServiceCatalogCorrelation, rel.RecordServiceCatalogCorrelationReopenFingerprint},
	} {
		claim := claimFingerprintGateItem(t, ctx, database, prefix+entry.suffix, scopeID, genID, entry.domain, at)
		if err := entry.record(ctx, claim.workItemID, claim.claimedAt, fp); err != nil {
			t.Fatalf("record %s fingerprint: %v", entry.domain, err)
		}
		ackFingerprintGateItem(t, ctx, database, claim.workItemID, at)
	}

	// Record valid container identity epoch.
	probedEpoch, err := activefacts.QueryEpochWithQuery(ctx, pgshared.SQLDB{DB: database}, activefacts.ProbeIdentityEpochQuery)
	if err != nil {
		t.Fatalf("probe identity epoch: %v", err)
	}
	epoch := reducercontract.ContainerIdentityReopenEpoch{
		EpochCount:       int64(probedEpoch.Count),
		EpochFingerprint: probedEpoch.ActiveFingerprint,
	}
	if !probedEpoch.MaxObservedAt.IsZero() {
		observedAt := probedEpoch.MaxObservedAt.UTC()
		epoch.EpochMaxObservedAt = &observedAt
	}
	ciiClaim := claimFingerprintGateItem(t, ctx, database, prefix+"-cii", scopeID, genID, reducer.DomainContainerImageIdentity, at)
	if err := ing.RecordContainerIdentityReopenEpoch(ctx, ciiClaim.workItemID, ciiClaim.claimedAt, epoch); err != nil {
		t.Fatalf("record identity epoch: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'succeeded', lease_owner = NULL, claim_until = NULL,
    updated_at = $2, provenance_edge_identity_upgrade_required = FALSE
WHERE work_item_id = $1`, ciiClaim.workItemID, at); err != nil {
		t.Fatalf("ack container identity item %s: %v", ciiClaim.workItemID, err)
	}

	// Record the current OCI epoch for the kubernetes correlation item: the
	// backstop lists it through the epoch gate, so a missing row re-opens.
	_, k8sEpoch, err := activefacts.ListActiveKubernetesCorrelationOCISourceFacts(ctx, activefacts.Env{DB: pgshared.SQLDB{DB: database}}, false)
	if err != nil {
		t.Fatalf("probe kubernetes correlation epoch: %v", err)
	}
	k8sClaim := claimFingerprintGateItem(t, ctx, database, prefix+"-k8s", scopeID, genID, reducer.DomainKubernetesCorrelationMaterialization, at)
	if err := ing.RecordKubernetesCorrelationReopenEpoch(ctx, k8sClaim.workItemID, k8sClaim.claimedAt, k8sEpoch); err != nil {
		t.Fatalf("record kubernetes correlation epoch: %v", err)
	}
	ackFingerprintGateItem(t, ctx, database, k8sClaim.workItemID, at)

	// Record valid AWS runtime drift ARN snapshot with fresh audit clock.
	awsClaim := claimFingerprintGateItem(t, ctx, database, prefix+"-aws", scopeID, genID, reducer.DomainAWSCloudRuntimeDrift, at)
	snapshot := reducercontract.AWSDriftReopenSnapshot{
		ScopeID:          scopeID,
		GenerationID:     genID,
		ARNIDs:           []string{},
		ARNPayloadHashes: []string{},
		Fingerprint:      reducercontract.EmptyARNInputFingerprint,
	}
	if err := ing.RecordAWSDriftReopenFingerprint(ctx, awsClaim.workItemID, awsClaim.claimedAt, snapshot, true); err != nil {
		t.Fatalf("record aws drift fingerprint: %v", err)
	}
	ackFingerprintGateItem(t, ctx, database, awsClaim.workItemID, at)
}

func TestOption2ABackstopConvergenceUnderCatalogChurnAndMissedTriggersLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run #11942 Option 2A live convergence test")
	}
	ctx := context.Background()
	armA, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	armB, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)

	base := time.Now().UTC().Truncate(time.Microsecond).Add(-2 * time.Hour)
	seedWorld := func(database *sql.DB) {
		liveBackstopRepoSeed(t, ctx, database, "git:svc-a", "gen-a-1", "repo-a", "orders-api", base)
		liveBackstopSeedTerraformFact(t, ctx, database, "tf-a", "git:svc-a", "gen-a-1", "payments-api", base)
		liveBackstopSeedSucceededWorkItem(t, ctx, database, "wi-a-dm", "git:svc-a", "gen-a-1", reducer.DomainDeploymentMapping, base)
		liveBackstopRepoSeed(t, ctx, database, "git:svc-b", "gen-b-1", "repo-b", "payments-api", base)
		liveBackstopSeedSucceededWorkItem(t, ctx, database, "wi-b-dm", "git:svc-b", "gen-b-1", reducer.DomainDeploymentMapping, base)
		// ArgoCD repo indexed with stale phase committed_at.
		liveBackstopRepoSeed(t, ctx, database, "git:argo-c", "gen-c-1", "repo-c", "argo-apps", base)
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
) VALUES (
    'argo-manifest-c', 'git:argo-c', 'gen-c-1', 'file', 'argo-manifest-c',
    'git', 'argo-manifest-c', $1, $1, '{"relative_path":"app.yaml","parsed_file_data":{"argocd_applications":[{"name":"orders"}]}}'::jsonb, fact_domain_family('file')
)`, base); err != nil {
			t.Fatalf("seed argocd fact: %v", err)
		}
		liveBackstopSeedSucceededWorkItem(t, ctx, database, "wi-c-dm", "git:argo-c", "gen-c-1", reducer.DomainDeploymentMapping, base)

		// Pre-backfill baseline (before onboarding git:new-d and stale argo activity).
		if err := pgingestion.NewIngestionStore(pgshared.SQLDB{DB: database}).BackfillAllRelationshipEvidence(ctx, nil, nil); err != nil {
			t.Fatalf("prepass baseline: %v", err)
		}
		liveBackstopDrainArgoCDIndex(t, ctx, database)

		// Now advance corpus strictly after the baseline phase commit timestamp.
		newer := time.Now().UTC().Truncate(time.Microsecond).Add(time.Second)
		liveBackstopRepoSeed(t, ctx, database, "git:new-d", "gen-d-1", "repo-d", "billing-ui", newer)
		liveBackstopSeedTerraformFact(t, ctx, database, "tf-d", "git:new-d", "gen-d-1", "payments-api", newer)
		liveBackstopSeedSucceededWorkItem(t, ctx, database, "wi-d-dm", "git:new-d", "gen-d-1", reducer.DomainDeploymentMapping, newer)
		// Also seed a succeeded k8s item on git:svc-b with no recorded OCI
		// epoch row: both arms list kubernetes_correlation_materialization
		// through the OCI-epoch gate, which re-opens a missing epoch. The
		// empty OCI scope below moves no OCI epoch; it keeps the world shape.
		liveBackstopSeedSucceededWorkItem(t, ctx, database, "wi-b-k8s", "git:svc-b", "gen-b-1", reducer.DomainKubernetesCorrelationMaterialization, base)
		if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES ('oci:app', 'container_registry_repository', 'oci_registry', 'oci:app', 'oci', 'oci:app', $1, $1, 'active', 'gen-oci-1')`, newer); err != nil {
			t.Fatalf("seed oci scope: %v", err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta,
    observed_at, ingested_at, activated_at, status
) VALUES ('gen-oci-1', 'oci:app', 'snapshot', FALSE, $1, $1, $1, 'active')`, newer); err != nil {
			t.Fatalf("seed oci gen: %v", err)
		}
	}

	seedWorld(armA)
	seedWorld(armB)

	// Arm A: Option 2A targeted on new-d + stateless sharded backstop sweep.
	if _, err := pgingestion.NewIngestionStore(pgshared.SQLDB{DB: armA}).RunDeferredRelationshipMaintenanceForPartitions(
		ctx, nil, nil, []pgingestion.OwedPartition{{ScopeID: "git:new-d", GenerationID: "gen-d-1"}},
	); err != nil {
		t.Fatalf("armA targeted pass: %v", err)
	}
	runnerA := &backstop.Runner{
		Store:      NewRelationshipBackstopStore(pgshared.SQLDB{DB: armA}, nil, nil),
		LeaseStore: intentsstore.NewSharedIntentStore(pgshared.SQLDB{DB: armA}),
		Config:     backstop.Config{Owner: "live-converge-a", ShardCount: 16, WindowLimit: 64, Workers: 2, LeaseTTL: time.Minute},
	}
	if err := runnerA.RunOnce(ctx); err != nil {
		t.Fatalf("armA backstop RunOnce: %v", err)
	}

	// Arm B: whole-corpus maintenance.
	if err := pgingestion.NewIngestionStore(pgshared.SQLDB{DB: armB}).RunDeferredRelationshipMaintenance(ctx, nil, nil); err != nil {
		t.Fatalf("armB whole pass: %v", err)
	}

	// Assert EXCEPT ALL = 0/0 on relationship_evidence_facts, phase state, and reopened work items.
	assertSideBySideExceptAll := func(label, selectSQL string) {
		t.Helper()
		readRows := func(dbHandle *sql.DB) map[string]int {
			rows, err := dbHandle.QueryContext(ctx, selectSQL)
			if err != nil {
				t.Fatalf("%s query: %v", label, err)
			}
			defer func() { _ = rows.Close() }()
			out := make(map[string]int)
			for rows.Next() {
				var k string
				if err := rows.Scan(&k); err != nil {
					t.Fatalf("%s scan: %v", label, err)
				}
				out[k]++
			}
			return out
		}
		a := readRows(armA)
		b := readRows(armB)
		if len(a) != len(b) {
			t.Fatalf("%s differential mismatch:\narmA=%v\narmB=%v", label, a, b)
		}
		for k, countA := range a {
			if b[k] != countA {
				t.Fatalf("%s differential key %q count armA=%d armB=%d\narmA=%v\narmB=%v", label, k, countA, b[k], a, b)
			}
		}
	}
	assertSideBySideExceptAll("relationship_evidence_facts", `
SELECT COALESCE(generation_id,'') || '|' || evidence_kind || '|' || relationship_type || '|' || COALESCE(source_repo_id,'') || '|' || COALESCE(target_repo_id,'')
FROM relationship_evidence_facts`)
	assertSideBySideExceptAll("graph_projection_phase_state", `
SELECT scope_id || '|' || generation_id || '|' || keyspace || '|' || phase
FROM graph_projection_phase_state WHERE phase = 'backward_evidence_committed'`)
	assertSideBySideExceptAll("fact_work_items_status", `
SELECT work_item_id || '|' || status FROM fact_work_items`)

	// Verify EXPLAIN (ANALYZE, BUFFERS) plans on backstop queries.
	explainPlan := func(name, q string, args ...any) string {
		rows, err := armA.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+q, args...)
		if err != nil {
			t.Fatalf("EXPLAIN %s: %v", name, err)
		}
		defer func() { _ = rows.Close() }()
		var sb strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan plan %s: %v", name, err)
			}
			sb.WriteString(line)
			sb.WriteByte('\n')
		}
		plan := sb.String()
		t.Logf("EXPLAIN (ANALYZE, BUFFERS) %s:\n%s", name, plan)
		return plan
	}
	explainPlan("latestProducerIdentityActivationAtSQL", LatestProducerIdentityActivationAtSQL)
	explainPlan("loadBackstopShardWindowSQL", loadBackstopShardWindowSQL, 16, 0, "", 64, string(gpphase.KeyspaceCrossRepoEvidence), string(gpphase.PhaseBackwardEvidenceCommitted))
}

func TestOption2ABackstopSteadyStateZeroProbeZeroReopenAndZeroIdleLeasesLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run #11942 Option 2A steady-state live test")
	}
	ctx := context.Background()
	database, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)

	liveBackstopRepoSeed(t, ctx, database, "git:steady-1", "gen-s-1", "repo-s1", "svc-one", at)
	liveBackstopRepoSeed(t, ctx, database, "git:steady-argo", "gen-argo-1", "repo-argo", "argo-svc", at)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
) VALUES (
    'argo-steady-file', 'git:steady-argo', 'gen-argo-1', 'file', 'argo-steady-file',
    'git', 'argo-steady-file', $1, $1, '{"relative_path":"app.yaml","parsed_file_data":{"argocd_applications":[{"name":"one"}]}}'::jsonb, fact_domain_family('file')
)`, at); err != nil {
		t.Fatalf("seed argo fact: %v", err)
	}
	liveBackstopDrainArgoCDIndex(t, ctx, database)
	if err := pgingestion.NewIngestionStore(pgshared.SQLDB{DB: database}).BackfillAllRelationshipEvidence(ctx, nil, nil); err != nil {
		t.Fatalf("initial backfill: %v", err)
	}
	liveBackstopSeedSteadyStateCorrelations(t, ctx, database, "git:steady-1", "gen-s-1", "repo-s1", "s1", at.Add(time.Minute))
	liveBackstopSeedSteadyStateCorrelations(t, ctx, database, "git:steady-argo", "gen-argo-1", "repo-argo", "sa", at.Add(time.Minute))

	inst, reader := newBackstopLiveInstruments(t)
	spy := &querySpyDB{SQLDB: pgshared.SQLDB{DB: database}}
	// The lease store gets its own spy. Each claim and release is one locked
	// write batch (BEGIN, domain lock, lease statement, COMMIT in one flush;
	// #12508, #12568): lease bookkeeping, not a repair. spy.txBegins counts
	// only the backstop store's repair transactions; leaseSpy pins the exact
	// batch counts and that no lease call opens a round-trip transaction.
	leaseSpy := &querySpyDB{SQLDB: pgshared.SQLDB{DB: database}}
	const shardCount = 16
	runner := &backstop.Runner{
		Store:       NewRelationshipBackstopStore(spy, nil, inst),
		LeaseStore:  intentsstore.NewSharedIntentStore(leaseSpy),
		Config:      backstop.Config{Owner: "steady-owner", ShardCount: shardCount, WindowLimit: 64, Workers: 2, LeaseTTL: time.Minute},
		Instruments: inst,
	}
	if err := runner.RunOnce(ctx); err != nil {
		t.Fatalf("steady RunOnce: %v", err)
	}
	if got := spy.argoCDProbes.Load(); got != 0 {
		t.Fatalf("steady state executed %d ArgoCD fact probes, want 0", got)
	}
	if got := spy.workItemWrites.Load(); got != 0 {
		t.Fatalf("steady state executed %d fact_work_items writes, want 0", got)
	}
	if got := spy.targetedWrites.Load(); got != 0 {
		t.Fatalf("steady state executed %d targeted maintenance writes/locks, want 0", got)
	}
	if got := spy.txBegins.Load(); got != 0 {
		t.Fatalf("steady state opened %d repair transactions, want 0", got)
	}
	requireBackstopLeaseBatches(t, "steady state", leaseSpy, shardCount)

	// Advance an unrelated repository generation after steady state; the ArgoCD
	// partition's own manifest/index did not change so it must not re-target.
	later := time.Now().UTC().Truncate(time.Microsecond).Add(time.Second)
	if _, err := database.ExecContext(ctx, `
UPDATE scope_generations
SET status = 'superseded'
WHERE scope_id = 'git:steady-1' AND generation_id = 'gen-s-1'`); err != nil {
		t.Fatalf("supersede prior steady generation: %v", err)
	}
	liveBackstopRepoSeed(t, ctx, database, "git:steady-1", "gen-s-2", "repo-s1", "svc-one", later)
	liveBackstopDrainArgoCDIndex(t, ctx, database)
	if _, err := database.ExecContext(ctx, `
INSERT INTO graph_projection_phase_state (
    scope_id, acceptance_unit_id, source_run_id, generation_id,
    keyspace, phase, committed_at, updated_at
) VALUES (
    'git:steady-1', 'git:steady-1', 'gen-s-2', 'gen-s-2',
    'cross_repo_evidence', 'backward_evidence_committed', $1, $1
)`, later); err != nil {
		t.Fatalf("seed unrelated phase state: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO deferred_backfill_partition_memo (
    scope_id, generation_id, catalog_fingerprint, committed_at
)
SELECT scope_id, 'gen-s-2', catalog_fingerprint, $1
FROM deferred_backfill_partition_memo
WHERE scope_id = 'git:steady-1' AND generation_id = 'gen-s-1'`, later); err != nil {
		t.Fatalf("seed unrelated memo state: %v", err)
	}
	liveBackstopSeedSteadyStateCorrelations(t, ctx, database, "git:steady-1", "gen-s-2", "repo-s1", "s2", later)

	spy.argoCDProbes.Store(0)
	spy.workItemWrites.Store(0)
	spy.targetedWrites.Store(0)
	spy.txBegins.Store(0)
	leaseSpy.resetLeaseCounts()
	if err := runner.RunOnce(ctx); err != nil {
		t.Fatalf("post-unrelated-advance steady RunOnce: %v", err)
	}
	if got := spy.argoCDProbes.Load(); got != 0 {
		t.Fatalf("post-unrelated-advance executed %d ArgoCD fact probes, want 0", got)
	}
	if got := spy.workItemWrites.Load(); got != 0 {
		t.Fatalf("post-unrelated-advance executed %d fact_work_items writes, want 0", got)
	}
	if got := spy.targetedWrites.Load(); got != 0 {
		t.Fatalf("post-unrelated-advance executed %d targeted maintenance writes/locks, want 0", got)
	}
	if got := spy.txBegins.Load(); got != 0 {
		t.Fatalf("post-unrelated-advance opened %d repair transactions, want 0", got)
	}
	requireBackstopLeaseBatches(t, "post-unrelated-advance", leaseSpy, shardCount)

	// Verify all 8 domains on steady-state scopes remained succeeded and zero leases held at idle.
	var nonSucceeded []string
	rows, err := database.QueryContext(ctx, `
SELECT work_item_id || '|' || scope_id || '|' || domain || '|' || status
FROM fact_work_items
WHERE scope_id IN ('git:steady-1', 'git:steady-argo')
  AND status <> 'succeeded'
ORDER BY work_item_id`)
	if err != nil {
		t.Fatalf("check work items: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var row string
		if scanErr := rows.Scan(&row); scanErr != nil {
			t.Fatalf("scan non-succeeded work item: %v", scanErr)
		}
		nonSucceeded = append(nonSucceeded, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate non-succeeded work items: %v", err)
	}
	if len(nonSucceeded) != 0 {
		t.Fatalf("steady state left %d non-succeeded work items: %v", len(nonSucceeded), nonSucceeded)
	}
	var activeLeases int
	if err := database.QueryRowContext(ctx, `
SELECT count(*) FROM shared_projection_partition_leases
WHERE projection_domain = $1 AND lease_owner IS NOT NULL`, backstop.LeaseDomain).Scan(&activeLeases); err != nil {
		t.Fatalf("check active leases: %v", err)
	}
	if activeLeases != 0 {
		t.Fatalf("idle active backstop leases = %d, want 0", activeLeases)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	for _, reason := range []string{
		telemetry.RelationshipBackstopDriftReasonMissingPhase,
		telemetry.RelationshipBackstopDriftReasonReopenOwed,
		telemetry.RelationshipBackstopDriftReasonMemoStale,
		telemetry.RelationshipBackstopDriftReasonArgoCDStale,
		telemetry.RelationshipBackstopDriftReasonCorrelationChanged,
	} {
		if hasBackstopMetricPoint(rm, "eshu_dp_relationship_backstop_drift_total", telemetry.MetricDimensionReason, reason) {
			t.Fatalf("steady state recorded %s drift metric after unrelated generation advance", reason)
		}
	}
	if !hasBackstopMetricPoint(rm, "eshu_dp_relationship_incremental_trigger_duration_seconds", telemetry.MetricDimensionTriggerKind, telemetry.RelationshipIncrementalTriggerKindBackstop) {
		t.Fatal("missing eshu_dp_relationship_incremental_trigger_duration_seconds{trigger_kind=backstop}")
	}
	if !hasBackstopMetricPoint(rm, "eshu_dp_relationship_backstop_shard_duration_seconds", telemetry.MetricDimensionOutcome, telemetry.RelationshipMaintenanceOutcomeSuccess) {
		t.Fatal("missing eshu_dp_relationship_backstop_shard_duration_seconds{outcome=success}")
	}
}

func TestOption2ABackstopMultiReplicaConcurrentContentionLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run #11942 Option 2A multi-replica concurrency test")
	}
	ctx := context.Background()
	database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)

	const totalRepos = 24
	for i := range totalRepos {
		scopeID := fmt.Sprintf("git:conc-%02d", i)
		genID := fmt.Sprintf("gen-conc-%02d", i)
		repoID := fmt.Sprintf("repo-conc-%02d", i)
		liveBackstopRepoSeed(t, ctx, database, scopeID, genID, repoID, fmt.Sprintf("svc-%02d", i), at)
		liveBackstopSeedTerraformFact(t, ctx, database, "tf-"+genID, scopeID, genID, fmt.Sprintf("svc-%02d", (i+1)%totalRepos), at)
		liveBackstopSeedSucceededWorkItem(t, ctx, database, fmt.Sprintf("wi-conc-dm-%02d", i), scopeID, genID, reducer.DomainDeploymentMapping, at)
	}

	// Pre-populate half via targeted, leave half missing_phase so competing
	// backstop replicas & concurrent targeted/projector writers race cleanly.
	db1 := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	db2 := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	db3 := openReducerFairnessClaimerDB(t, ctx, targetDSN)

	r1 := &backstop.Runner{
		Store:      NewRelationshipBackstopStore(pgshared.SQLDB{DB: db1}, nil, nil),
		LeaseStore: intentsstore.NewSharedIntentStore(pgshared.SQLDB{DB: db1}),
		Config:     backstop.Config{Owner: "replica-1", ShardCount: 16, WindowLimit: 64, Workers: 2, LeaseTTL: 2 * time.Minute},
	}
	r2 := &backstop.Runner{
		Store:      NewRelationshipBackstopStore(pgshared.SQLDB{DB: db2}, nil, nil),
		LeaseStore: intentsstore.NewSharedIntentStore(pgshared.SQLDB{DB: db2}),
		Config:     backstop.Config{Owner: "replica-2", ShardCount: 16, WindowLimit: 64, Workers: 2, LeaseTTL: 2 * time.Minute},
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for name, fn := range map[string]func() error{
		"replica-1": func() error { return r1.RunOnce(ctx) },
		"replica-2": func() error { return r2.RunOnce(ctx) },
		"targeted": func() error {
			_, err := pgingestion.NewIngestionStore(pgshared.SQLDB{DB: db3}).RunDeferredRelationshipMaintenanceForPartitions(
				ctx, nil, nil, []pgingestion.OwedPartition{
					{ScopeID: "git:conc-00", GenerationID: "gen-conc-00"},
					{ScopeID: "git:conc-01", GenerationID: "gen-conc-01"},
				},
			)
			return err
		},
	} {
		wg.Add(1)
		go func(label string, work func() error) {
			defer wg.Done()
			<-start
			if err := work(); err != nil {
				errs <- fmt.Errorf("%s: %w", label, err)
			}
		}(name, fn)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent contention error (want 0 40P01/failures): %v", err)
	}

	var publishedPhases, activeLeases int
	if err := database.QueryRowContext(ctx, `
SELECT count(*) FROM graph_projection_phase_state
WHERE keyspace = 'cross_repo_evidence' AND phase = 'backward_evidence_committed'`).Scan(&publishedPhases); err != nil {
		t.Fatalf("count phases: %v", err)
	}
	if publishedPhases != totalRepos {
		t.Fatalf("published phases after concurrent sweeps = %d, want %d", publishedPhases, totalRepos)
	}
	if err := database.QueryRowContext(ctx, `
SELECT count(*) FROM shared_projection_partition_leases
WHERE projection_domain = $1 AND lease_owner IS NOT NULL`, backstop.LeaseDomain).Scan(&activeLeases); err != nil {
		t.Fatalf("count leases: %v", err)
	}
	if activeLeases != 0 {
		t.Fatalf("active leases after concurrent sweeps = %d, want 0", activeLeases)
	}
}

func TestOption2A1000RepoFixtureBeforeAfterBenchmarkLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run #11942 Option 2A 1000-repo benchmark")
	}
	ctx := context.Background()
	database, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-2 * time.Hour)

	const repoCount = 1000
	if _, err := database.ExecContext(ctx, `
WITH nums AS (SELECT generate_series(0, $1 - 1) AS i),
ins_scopes AS (
    INSERT INTO ingestion_scopes (
        scope_id, scope_kind, source_system, source_key, collector_kind,
        partition_key, observed_at, ingested_at, status, active_generation_id
    )
    SELECT
        'git:bench-' || lpad(i::text, 4, '0'), 'repository', 'git', 'git:bench-' || lpad(i::text, 4, '0'), 'git',
        'git:bench-' || lpad(i::text, 4, '0'), $2, $2, 'active', 'gen-bench-' || lpad(i::text, 4, '0')
    FROM nums
),
ins_gens AS (
    INSERT INTO scope_generations (
        generation_id, scope_id, trigger_kind, is_delta,
        observed_at, ingested_at, activated_at, status
    )
    SELECT 'gen-bench-' || lpad(i::text, 4, '0'), 'git:bench-' || lpad(i::text, 4, '0'), 'snapshot', FALSE, $2, $2, $2, 'active'
    FROM nums
),
ins_repo_facts AS (
    INSERT INTO fact_records (
        fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
        source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
    )
    SELECT
        'repo-fact-' || lpad(i::text, 4, '0'), 'git:bench-' || lpad(i::text, 4, '0'), 'gen-bench-' || lpad(i::text, 4, '0'), 'repository', 'repo-fact-' || lpad(i::text, 4, '0'),
        'git', 'repo-fact-' || lpad(i::text, 4, '0'), $2, $2,
        jsonb_build_object('repo_id', 'repo-bench-' || lpad(i::text, 4, '0'), 'name', 'svc-bench-' || lpad(i::text, 4, '0')),
        fact_domain_family('repository')
    FROM nums
)
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT
    'tf-fact-' || lpad(i::text, 4, '0'), 'git:bench-' || lpad(i::text, 4, '0'), 'gen-bench-' || lpad(i::text, 4, '0'), 'file', 'tf-fact-' || lpad(i::text, 4, '0'),
    'git', 'tf-fact-' || lpad(i::text, 4, '0'), $2, $2,
    jsonb_build_object(
        'relative_path', 'main.tf',
        'parsed_file_data', jsonb_build_object('terraform_modules', jsonb_build_array(jsonb_build_object('source', 'git::https://github.com/org/svc-bench-' || lpad(((i + 1) % $1)::text, 4, '0') || '.git')))
    ),
    fact_domain_family('file')
FROM nums`, repoCount, at); err != nil {
		t.Fatalf("seed 1000-repo fixture: %v", err)
	}

	if err := database.PingContext(ctx); err != nil {
		t.Fatalf("db health: %v", err)
	}
	liveBackstopDrainArgoCDIndex(t, ctx, database)

	// Log 1,000-repo EXPLAIN (ANALYZE, BUFFERS) plans to confirm indexed access.
	for _, entry := range []struct {
		name string
		sql  string
		args []any
	}{
		{name: "latestProducerIdentityActivationAtSQL_1000", sql: LatestProducerIdentityActivationAtSQL},
		{name: "loadBackstopShardWindowSQL_1000", sql: loadBackstopShardWindowSQL, args: []any{16, 0, "", 64, string(gpphase.KeyspaceCrossRepoEvidence), string(gpphase.PhaseBackwardEvidenceCommitted)}},
	} {
		rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+entry.sql, entry.args...)
		if err != nil {
			t.Fatalf("EXPLAIN 1000-repo %s: %v", entry.name, err)
		}
		var sb strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan 1000-repo plan %s: %v", entry.name, err)
			}
			sb.WriteString(line)
			sb.WriteByte('\n')
		}
		_ = rows.Close()
		t.Logf("EXPLAIN (ANALYZE, BUFFERS) %s:\n%s", entry.name, sb.String())
	}

	// Baseline: full whole-corpus RunDeferredRelationshipMaintenance initial pass + steady pass.
	ing := pgingestion.NewIngestionStore(pgshared.SQLDB{DB: database})
	initStart := time.Now()
	if err := ing.RunDeferredRelationshipMaintenance(ctx, nil, nil); err != nil {
		t.Fatalf("whole initial 1000-repo pass: %v", err)
	}
	wholeInitDur := time.Since(initStart)

	wholeSteadyStart := time.Now()
	if err := ing.RunDeferredRelationshipMaintenance(ctx, nil, nil); err != nil {
		t.Fatalf("whole steady 1000-repo pass: %v", err)
	}
	wholeSteadyDur := time.Since(wholeSteadyStart)

	// Option 2A steady-state backstop sweep across all 16 shards (1000 repos <= 16*64=1024).
	inst, reader := newBackstopLiveInstruments(t)
	runner := &backstop.Runner{
		Store:       NewRelationshipBackstopStore(pgshared.SQLDB{DB: database}, nil, inst),
		LeaseStore:  intentsstore.NewSharedIntentStore(pgshared.SQLDB{DB: database}),
		Config:      backstop.Config{Owner: "bench-owner", ShardCount: 16, WindowLimit: 128, Workers: 2, LeaseTTL: 2 * time.Minute},
		Instruments: inst,
	}
	backstopSteadyStart := time.Now()
	if err := runner.RunOnce(ctx); err != nil {
		t.Fatalf("backstop steady 1000-repo sweep: %v", err)
	}
	backstopSteadyDur := time.Since(backstopSteadyStart)

	// Mark 4 partitions missing_phase across 1000-repo corpus and repair solely drifted ones.
	res, err := database.ExecContext(ctx, `
DELETE FROM graph_projection_phase_state
WHERE scope_id IN ('git:bench-0000', 'git:bench-0100', 'git:bench-0200', 'git:bench-0300')`)
	if err != nil {
		t.Fatalf("drop sample phases for drift benchmark: %v", err)
	}
	if deleted, err := res.RowsAffected(); err != nil || deleted != 4 {
		t.Fatalf("deleted %d phases, err=%v, want 4", deleted, err)
	}
	backstopDriftStart := time.Now()
	if err := runner.RunOnce(ctx); err != nil {
		t.Fatalf("backstop drift repair sweep: %v", err)
	}
	backstopDriftDur := time.Since(backstopDriftStart)

	// Option 2A single-repo onboarding under catalog churn.
	newer := at.Add(30 * time.Minute)
	liveBackstopRepoSeed(t, ctx, database, "git:bench-1000", "gen-bench-1000", "repo-bench-1000", "svc-bench-1000", newer)
	liveBackstopSeedTerraformFact(t, ctx, database, "tf-fact-1000", "git:bench-1000", "gen-bench-1000", "svc-bench-0001", newer)
	targetedSingleStart := time.Now()
	if _, err := ing.RunDeferredRelationshipMaintenanceForPartitions(
		ctx, nil, inst, []pgingestion.OwedPartition{{ScopeID: "git:bench-1000", GenerationID: "gen-bench-1000"}},
	); err != nil {
		t.Fatalf("targeted single-repo onboarding pass: %v", err)
	}
	targetedSingleDur := time.Since(targetedSingleStart)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect benchmark metrics: %v", err)
	}
	if !hasBackstopMetricPoint(rm, "eshu_dp_relationship_incremental_trigger_duration_seconds", telemetry.MetricDimensionTriggerKind, telemetry.RelationshipIncrementalTriggerKindBackstop) {
		t.Fatal("missing backstop incremental trigger metric")
	}
	if !hasBackstopMetricPoint(rm, "eshu_dp_relationship_backstop_drift_total", telemetry.MetricDimensionReason, telemetry.RelationshipBackstopDriftReasonMissingPhase) {
		t.Fatal("missing backstop missing_phase drift metric")
	}
	if !hasBackstopMetricPoint(rm, "eshu_dp_relationship_backstop_shard_duration_seconds", telemetry.MetricDimensionOutcome, telemetry.RelationshipMaintenanceOutcomeSuccess) {
		t.Fatal("missing backstop shard duration metric")
	}

	t.Logf("1000_REPO_BENCHMARK whole_init=%s whole_steady=%s option2a_backstop_steady=%s option2a_targeted_single=%s option2a_backstop_drift_repair=%s",
		wholeInitDur.Round(time.Millisecond),
		wholeSteadyDur.Round(time.Millisecond),
		backstopSteadyDur.Round(time.Millisecond),
		targetedSingleDur.Round(time.Millisecond),
		backstopDriftDur.Round(time.Millisecond),
	)

	const maxTargetedSingleOnboarding = 2 * time.Second
	maxBackstopSteady := max(5*wholeSteadyDur, 2*time.Second)
	if targetedSingleDur >= wholeInitDur {
		t.Fatalf("targeted single-repo onboarding took %s, expected < whole initial sweep %s",
			targetedSingleDur.Round(time.Millisecond), wholeInitDur.Round(time.Millisecond))
	}
	if targetedSingleDur > maxTargetedSingleOnboarding {
		t.Fatalf("targeted single-repo onboarding took %s, exceeds %s budget",
			targetedSingleDur.Round(time.Millisecond), maxTargetedSingleOnboarding)
	}
	if backstopSteadyDur > maxBackstopSteady {
		t.Fatalf("backstop steady 1000-repo sweep took %s, exceeds %s budget (whole_steady=%s)",
			backstopSteadyDur.Round(time.Millisecond), maxBackstopSteady.Round(time.Millisecond), wholeSteadyDur.Round(time.Millisecond))
	}
}

func hasBackstopMetricPoint(rm metricdata.ResourceMetrics, metricName, attrKey, attrVal string) bool {
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			switch d := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range d.DataPoints {
					if v, ok := dp.Attributes.Value(attribute.Key(attrKey)); ok && v.AsString() == attrVal && dp.Value > 0 {
						return true
					}
				}
			case metricdata.Histogram[float64]:
				for _, dp := range d.DataPoints {
					if v, ok := dp.Attributes.Value(attribute.Key(attrKey)); ok && v.AsString() == attrVal && dp.Count > 0 {
						return true
					}
				}
			}
		}
	}
	return false
}

func TestTargetedAWSAndContainerGatingLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run #11942 targeted AWS/container gating live proof")
	}
	ctx := context.Background()
	database, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)

	liveBackstopRepoSeed(t, ctx, database, "git:gate-clean", "gen-clean", "repo-clean", "gate-clean", at)
	liveBackstopRepoSeed(t, ctx, database, "git:gate-dirty", "gen-dirty", "repo-dirty", "gate-dirty", at)
	// Seed an OCI identity observation so current container identity epoch is non-zero.
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES ('oci:gate', 'container_registry_repository', 'oci_registry', 'oci:gate', 'oci', 'oci:gate', $1, $1, 'active', 'gen-oci-gate')`, at); err != nil {
		t.Fatalf("seed oci gate scope: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta,
    observed_at, ingested_at, activated_at, status
) VALUES ('gen-oci-gate', 'oci:gate', 'snapshot', FALSE, $1, $1, $1, 'active')`, at); err != nil {
		t.Fatalf("seed oci gate gen: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
) VALUES (
    'oci-gate-fact', 'oci:gate', 'gen-oci-gate', 'oci_registry.image_manifest', 'oci-gate-fact',
    'oci_registry', 'oci-gate-fact', $1, $1, '{"digest":"sha256:abc"}'::jsonb, fact_domain_family('oci_registry.image_manifest')
)`, at); err != nil {
		t.Fatalf("seed oci gate fact: %v", err)
	}

	ing := pgingestion.NewIngestionStore(pgshared.SQLDB{DB: database})
	if err := ing.RunDeferredRelationshipMaintenance(ctx, nil, nil); err != nil {
		t.Fatalf("initial baseline maintenance: %v", err)
	}
	liveBackstopDrainArgoCDIndex(t, ctx, database)

	// Record matching current snapshots for git:gate-clean and stale snapshots for git:gate-dirty.
	liveBackstopSeedSteadyStateCorrelations(t, ctx, database, "git:gate-clean", "gen-clean", "repo-clean", "gc", at.Add(time.Minute))
	liveBackstopSeedSteadyStateCorrelations(t, ctx, database, "git:gate-dirty", "gen-dirty", "repo-dirty", "gd", at.Add(time.Minute))

	// Make git:gate-dirty's AWS fingerprint and container epoch stale without changing git:gate-clean.
	if _, err := database.ExecContext(ctx, `
UPDATE aws_drift_reopen_fingerprints
SET arn_fingerprint = 'stale-aws-fp'
WHERE work_item_id = 'gd-aws'`); err != nil {
		t.Fatalf("mark gd-aws stale: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
UPDATE container_identity_reopen_epochs
SET epoch_max_observed_at = $1
WHERE work_item_id = 'gd-cii'`, at.Add(-time.Hour)); err != nil {
		t.Fatalf("mark gd-cii stale: %v", err)
	}

	// Run targeted maintenance on BOTH owed partitions.
	if _, err := ing.RunDeferredRelationshipMaintenanceForPartitions(ctx, nil, nil, []pgingestion.OwedPartition{
		{ScopeID: "git:gate-clean", GenerationID: "gen-clean"},
		{ScopeID: "git:gate-dirty", GenerationID: "gen-dirty"},
	}); err != nil {
		t.Fatalf("RunDeferredRelationshipMaintenanceForPartitions: %v", err)
	}

	assertStatus := func(workItemID, wantStatus string) {
		t.Helper()
		var got string
		if err := database.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, workItemID).Scan(&got); err != nil {
			t.Fatalf("query status %s: %v", workItemID, err)
		}
		if got != wantStatus {
			t.Fatalf("%s status = %q, want %q", workItemID, got, wantStatus)
		}
	}
	assertStatus("gc-aws", "succeeded")
	assertStatus("gc-cii", "succeeded")
	assertStatus("gd-aws", "pending")
	assertStatus("gd-cii", "pending")
}

func TestOption2ABackstopRepoIDCollisionLoserNoRepeatMissingPhaseLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run #11942 repo_id collision-loser live proof")
	}
	ctx := context.Background()
	database, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	base := time.Now().UTC().Truncate(time.Microsecond).Add(-2 * time.Hour)

	// Seed two active scopes sharing the same repo_id where git:collision-winner
	// wins by newer observed_at, and two more sharing a second repo_id with equal
	// observed_at where repo-fact-tie-z wins by fact_id DESC (matching
	// backfill.ActiveRepositoryGenerationsQuery).
	liveBackstopRepoSeed(t, ctx, database, "git:collision-loser", "gen-lose-1", "repo-shared", "shared-svc", base)
	liveBackstopRepoSeed(t, ctx, database, "git:collision-winner", "gen-win-1", "repo-shared", "shared-svc", base.Add(time.Minute))

	liveBackstopRepoSeed(t, ctx, database, "git:tie-loser", "gen-tie-a", "repo-tie", "tie-svc", base)
	liveBackstopRepoSeed(t, ctx, database, "git:tie-winner", "gen-tie-z", "repo-tie", "tie-svc", base)

	liveBackstopDrainArgoCDIndex(t, ctx, database)
	if err := pgingestion.NewIngestionStore(pgshared.SQLDB{DB: database}).BackfillAllRelationshipEvidence(ctx, nil, nil); err != nil {
		t.Fatalf("BackfillAllRelationshipEvidence: %v", err)
	}

	// Confirm the canonical winners hold backward_evidence_committed and losers do not.
	var phaseScopes []string
	rows, err := database.QueryContext(ctx, `
SELECT scope_id FROM graph_projection_phase_state
WHERE keyspace = 'cross_repo_evidence' AND phase = 'backward_evidence_committed'
ORDER BY scope_id`)
	if err != nil {
		t.Fatalf("query phase state: %v", err)
	}
	for rows.Next() {
		var s string
		if scanErr := rows.Scan(&s); scanErr != nil {
			_ = rows.Close()
			t.Fatalf("scan phase scope: %v", scanErr)
		}
		phaseScopes = append(phaseScopes, s)
	}
	_ = rows.Close()
	wantWinners := []string{"git:collision-winner", "git:tie-winner"}
	if fmt.Sprintf("%v", phaseScopes) != fmt.Sprintf("%v", wantWinners) {
		t.Fatalf("canonical winners = %v, want %v", phaseScopes, wantWinners)
	}

	inst, reader := newBackstopLiveInstruments(t)
	runner := &backstop.Runner{
		Store:       NewRelationshipBackstopStore(pgshared.SQLDB{DB: database}, nil, inst),
		LeaseStore:  intentsstore.NewSharedIntentStore(pgshared.SQLDB{DB: database}),
		Config:      backstop.Config{Owner: "collision-test", ShardCount: 16, WindowLimit: 64, Workers: 2, LeaseTTL: time.Minute},
		Instruments: inst,
	}
	for sweep := 1; sweep <= 2; sweep++ {
		if err := runner.RunOnce(ctx); err != nil {
			t.Fatalf("backstop sweep %d: %v", sweep, err)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	for _, reason := range []string{
		telemetry.RelationshipBackstopDriftReasonMissingPhase,
		telemetry.RelationshipBackstopDriftReasonReopenOwed,
		telemetry.RelationshipBackstopDriftReasonMemoStale,
		telemetry.RelationshipBackstopDriftReasonArgoCDStale,
	} {
		if hasBackstopMetricPoint(rm, "eshu_dp_relationship_backstop_drift_total", telemetry.MetricDimensionReason, reason) {
			t.Fatalf("collision loser triggered %s drift on steady-state backstop sweep", reason)
		}
	}
}
