// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retire_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12770 disposable PostgreSQL 18 proof of the standalone scope retirement runner: verifies FenceScopes -> Runner.RunOnce -> RecordGraphRetracted -> PurgeStandaloneScope -> GetByID and sibling isolation
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retire"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type livePGStoreAdapter struct {
	store pgretirement.ScopeRetirementStore
}

func (a livePGStoreAdapter) ClaimNextPending(ctx context.Context, leaseOwner string, leaseTTL time.Duration) (*retire.PendingRetirement, error) {
	rec, err := a.store.ClaimNextPending(ctx, leaseOwner, leaseTTL)
	if err != nil || rec == nil {
		return nil, err
	}
	return &retire.PendingRetirement{
		RetirementID:  rec.RetirementID,
		ScopeID:       rec.ScopeID,
		ScopeIDHash:   rec.ScopeIDHash,
		CollectorKind: rec.CollectorKind,
		AttemptCount:  rec.AttemptCount,
	}, nil
}

func (a livePGStoreAdapter) RecordGraphRetracted(ctx context.Context, retirementID, leaseOwner string, nodesDeleted, relsDeleted int64, cursor string) error {
	return a.store.RecordGraphRetracted(ctx, retirementID, leaseOwner, nodesDeleted, relsDeleted, cursor)
}

func (a livePGStoreAdapter) PurgeStandaloneScope(ctx context.Context, retirementID, leaseOwner string) (retire.PurgeResult, error) {
	rec, err := a.store.PurgeStandaloneScope(ctx, retirementID, leaseOwner)
	if err != nil {
		if errors.Is(err, pgretirement.ErrScopeRetirementLiveWorkAdmitted) {
			return retire.PurgeResult{}, fmt.Errorf("%w: %w", retire.ErrLiveWorkAdmitted, err)
		}
		return retire.PurgeResult{}, err
	}
	return retire.PurgeResult{RowsDeleted: rec.RowsDeleted}, nil
}

func (a livePGStoreAdapter) ScheduleRetry(ctx context.Context, retirementID, leaseOwner, errorClass string, backoff time.Duration) error {
	return a.store.ScheduleRetry(ctx, retirementID, leaseOwner, errorClass, backoff)
}

type recordingGraphRetractor struct {
	calledScopeIDs []string
	calledBatches  []int
	result         retire.GraphResult
}

func (r *recordingGraphRetractor) RetractScope(_ context.Context, scopeID string, batchSize int) (retire.GraphResult, error) {
	r.calledScopeIDs = append(r.calledScopeIDs, scopeID)
	r.calledBatches = append(r.calledBatches, batchSize)
	return r.result, nil
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func TestRunnerEndToEndPostgresLive(t *testing.T) {
	pgDSN := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if pgDSN == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run real PG18 scope retirement runner proof")
	}
	optIn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run real PG18 scope retirement runner proof")
	}

	adminDSN, err := postgresproof.WithDatabase(pgDSN, "postgres")
	if err != nil {
		t.Fatalf("derive postgres admin DSN: %v", err)
	}
	_, pgDB := postgresproof.OpenDisposableBootstrapDatabase(t, adminDSN, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
	})

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	tag := fmt.Sprintf("e2e12770pg-%d", time.Now().UnixNano())
	scopeA := "pkg-registry://npm/e2e-orphan-" + tag
	genA := "gen-e2e-a-" + tag
	scopeB := "pkg-registry://npm/e2e-sibling-" + tag
	genB := "gen-e2e-b-" + tag

	now := time.Now().UTC()
	for _, s := range []struct{ id, gen, suffix string }{{scopeA, genA, "a"}, {scopeB, genB, "b"}} {
		if _, err := pgDB.ExecContext(ctx, `INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
			VALUES ($1, 'package_registry', 'package_registry', $1, 'package_registry', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
			s.id, now, s.gen); err != nil {
			t.Fatalf("seed ingestion_scopes %s: %v", s.id, err)
		}
		if _, err := pgDB.ExecContext(ctx, `INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
			VALUES ($1, $2, 'snapshot', $3, $3, 'active', '{}'::jsonb)`,
			s.gen, s.id, now); err != nil {
			t.Fatalf("seed scope_generations %s: %v", s.id, err)
		}
		if _, err := pgDB.ExecContext(ctx, `INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, source_system, source_fact_key, domain_family, observed_at, ingested_at, is_tombstone, payload)
			VALUES ($1, $2, $3, 'sbom.component', $4, '1.0.0', 'package_registry', 'package_registry', $4, 'supply_chain', $5, $5, false, '{}'::jsonb)`,
			"fact-e2e-"+s.suffix, s.id, s.gen, "k-"+s.suffix, now); err != nil {
			t.Fatalf("seed fact_records %s: %v", s.id, err)
		}
		if _, err := pgDB.ExecContext(ctx, `INSERT INTO vulnerability_source_state_packages
			(collector_instance_id, scope_id, ecosystem, package_name)
			VALUES ('vuln-e2e-1', $1, 'npm', 'pkg-' || $2)`, s.id, s.suffix); err != nil {
			t.Fatalf("seed vulnerability_source_state_packages %s: %v", s.id, err)
		}
	}

	pgStore := pgretirement.NewScopeRetirementStore(postgres.SQLDB{DB: pgDB}, postgres.SQLDB{DB: pgDB})
	retID := "sr_e2e_pg_1"
	fenced, err := pgStore.FenceScopes(ctx, pgretirement.ScopeRetirementFenceRequest{
		Items:              []pgretirement.ScopeRetirementMarkItem{{RetirementID: retID, ScopeID: scopeA, ScopeIDHash: sha256Hex(scopeA)}},
		ReasonCode:         pgretirement.ScopeRetirementReasonOperatorRetired,
		ReasonHash:         sha256Hex("e2e orphan cleanup"),
		ActorClass:         "operator",
		ActorIDHash:        sha256Hex("op-e2e"),
		IdempotencyKeyHash: sha256Hex("idem-e2e-" + tag),
	})
	if err != nil || len(fenced.Retirements) != 1 || fenced.Retirements[0].State != pgretirement.ScopeRetirementStatePending {
		t.Fatalf("FenceScopes = (%+v, %v), want 1 pending tombstone", fenced, err)
	}

	retractor := &recordingGraphRetractor{
		result: retire.GraphResult{
			RelationshipsDeleted: 1,
			NodesDeleted:         2,
			NodesDemoted:         1,
			StepCursor:           "done",
		},
	}
	runner := &retire.Runner{
		Store:          livePGStoreAdapter{store: pgStore},
		GraphRetractor: retractor,
		Config: retire.Config{
			LeaseOwner: "e2e-runner-pg-1",
			BatchSize:  100,
		},
	}
	cycleRes, err := runner.RunOnce(ctx)
	if err != nil {
		t.Fatalf("Runner.RunOnce: %v", err)
	}
	if !cycleRes.Claimed || cycleRes.RetirementID != retID || cycleRes.GraphNodesDeleted != 2 || cycleRes.GraphRelationshipsDeleted != 1 || cycleRes.GraphNodesDemoted != 1 {
		t.Fatalf("unexpected CycleResult: %+v", cycleRes)
	}
	if len(retractor.calledScopeIDs) != 1 || retractor.calledScopeIDs[0] != scopeA || retractor.calledBatches[0] != 100 {
		t.Fatalf("retractor calls = (%v, %v), want ([%s], [100])", retractor.calledScopeIDs, retractor.calledBatches, scopeA)
	}

	got, err := pgStore.GetByID(ctx, retID)
	if err != nil || got == nil {
		t.Fatalf("GetByID(%s) = (%+v, %v)", retID, got, err)
	}
	if got.State != pgretirement.ScopeRetirementStateComplete || got.Phase != pgretirement.ScopeRetirementPhaseComplete || got.RetiredAt == nil {
		t.Fatalf("tombstone status = %+v, want complete/complete with retired_at", got)
	}
	if got.GraphNodesDeleted != 2 || got.GraphRelationshipsDeleted != 1 || got.AttemptCount != 1 {
		t.Fatalf("tombstone counts = nodes:%d rels:%d attempts:%d, want 2/1/1", got.GraphNodesDeleted, got.GraphRelationshipsDeleted, got.AttemptCount)
	}
	if got.RowsDeleted["ingestion_scopes"] != 1 || got.RowsDeleted["vulnerability_source_state_packages"] != 1 {
		t.Fatalf("tombstone rows_deleted = %+v", got.RowsDeleted)
	}

	for _, tbl := range []string{"ingestion_scopes", "scope_generations", "fact_records", "vulnerability_source_state_packages"} {
		var cntA, cntB int64
		if err := pgDB.QueryRowContext(ctx, "SELECT count(*) FROM "+tbl+" WHERE scope_id = $1", scopeA).Scan(&cntA); err != nil {
			t.Fatalf("count %s scopeA: %v", tbl, err)
		}
		if err := pgDB.QueryRowContext(ctx, "SELECT count(*) FROM "+tbl+" WHERE scope_id = $1", scopeB).Scan(&cntB); err != nil {
			t.Fatalf("count %s scopeB: %v", tbl, err)
		}
		if cntA != 0 || cntB != 1 {
			t.Fatalf("PG18 table %s counts = (scopeA:%d, scopeB:%d), want (0, 1)", tbl, cntA, cntB)
		}
	}
}
