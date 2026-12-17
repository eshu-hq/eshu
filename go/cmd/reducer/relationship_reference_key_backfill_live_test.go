// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12019 disposable PostgreSQL 18 proof of relationship_reference_candidate_keys backfill advisory lock (5318, 12019) contention, single-connection pool (MaxOpenConns=1) safety, two concurrent runRelationshipReferenceKeyBackfill runners with partial-pass resume and OTel contended/ready/failed metrics, and startGeneralMaintenanceLoops with enabled=true; disposable database from ESHU_POSTGRES_DSN with ESHU_POSTGRES_DISPOSABLE=1
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/backstop"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func openReducerRelationshipReferenceBackfillLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run #12019 reducer backfill live proofs")
	}
	return postgresproof.OpenDisposableBootstrapDatabase(
		t, dsn, os.Getenv("ESHU_POSTGRES_DISPOSABLE"), 5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		},
	)
}

func seedReducerRelationshipReferenceFacts(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes (
		    scope_id, scope_kind, source_system, source_key, collector_kind,
		    partition_key, observed_at, ingested_at, status, active_generation_id
		) VALUES ('git-repository-scope:live-rel', 'repository', 'git', 'live-rel', 'git', 'live-rel', NOW(), NOW(), 'active', 'gen-live-rel')
		ON CONFLICT (scope_id) DO NOTHING`,
		`INSERT INTO scope_generations (
		    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
		) VALUES ('gen-live-rel', 'git-repository-scope:live-rel', 'snapshot', NOW(), NOW(), 'active')
		ON CONFLICT (generation_id) DO NOTHING`,
		`INSERT INTO fact_records (
		    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
		    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		) VALUES
		('rel-v0-1', 'git-repository-scope:live-rel', 'gen-live-rel', 'content', 'rel-v0-1', 'git', 'rel-v0-1', NOW(), NOW(), FALSE, '{"repo_id":"live-rel","artifact_type":"argocd","content":"kind: Application"}', fact_domain_family('content')),
		('rel-v0-2', 'git-repository-scope:live-rel', 'gen-live-rel', 'content', 'rel-v0-2', 'git', 'rel-v0-2', NOW(), NOW(), FALSE, '{"repo_id":"live-rel","content":"uses svc-a"}', fact_domain_family('content')),
		('rel-miss-1', 'git-repository-scope:live-rel', 'gen-live-rel', 'file', 'rel-miss-1', 'git', 'rel-miss-1', NOW(), NOW(), FALSE, '{"repo_id":"live-rel","parsed_file_data":{"flux_git_repositories":[{"url":"https://github.com/acme/svc-b"}]}}', fact_domain_family('file')),
		('rel-miss-2', 'git-repository-scope:live-rel', 'gen-live-rel', 'content', 'rel-miss-2', 'git', 'rel-miss-2', NOW(), NOW(), FALSE, '{"repo_id":"live-rel","content":"uses svc-c"}', fact_domain_family('content')),
		('rel-tomb-1', 'git-repository-scope:live-rel', 'gen-live-rel', 'content', 'rel-tomb-1', 'git', 'rel-tomb-1', NOW(), NOW(), TRUE, '{"repo_id":"live-rel","artifact_type":"argocd","content":"kind: Application"}', fact_domain_family('content'))`,
		`INSERT INTO relationship_reference_candidate_keys (fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version)
		VALUES
		('rel-v0-1', 'git-repository-scope:live-rel', 'gen-live-rel', 'live-rel', '|legacy|', 0),
		('rel-v0-2', 'git-repository-scope:live-rel', 'gen-live-rel', 'live-rel', '|stale-v1|', 1),
		('rel-orphan-1', 'git-repository-scope:live-rel', 'gen-live-rel', 'live-rel', '|gone|', 2)`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed reducer relationship reference facts: %v", err)
		}
	}
}

func TestRelationshipReferenceKeyBackfillLeadershipContentionAndDrainLive(t *testing.T) {
	ctx, db := openReducerRelationshipReferenceBackfillLiveDB(t)
	seedReducerRelationshipReferenceFacts(t, ctx, db)

	// 1. Advisory lock (5318, 12019) contention, release takeover, crashed-owner takeover.
	leader, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open leader conn: %v", err)
	}
	defer func() { _ = leader.Close() }()
	var locked bool
	if err := leader.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1, $2)",
		relationshipReferenceKeyBackfillAdvisoryLockClass, relationshipReferenceKeyBackfillAdvisoryLockID).Scan(&locked); err != nil || !locked {
		t.Fatalf("acquire leader lock = (%v, %v), want (true, nil)", locked, err)
	}
	calls := 0
	ran, err := withRelationshipReferenceKeyBackfillLeadership(ctx, db, func(context.Context, *sql.Conn) error {
		calls++
		return nil
	})
	if err != nil || ran || calls != 0 {
		t.Fatalf("contended candidate = (ran=%v, calls=%d, err=%v), want (false, 0, nil)", ran, calls, err)
	}
	if err := leader.QueryRowContext(ctx, "SELECT pg_advisory_unlock($1, $2)",
		relationshipReferenceKeyBackfillAdvisoryLockClass, relationshipReferenceKeyBackfillAdvisoryLockID).Scan(&locked); err != nil || !locked {
		t.Fatalf("release leader lock = (%v, %v), want (true, nil)", locked, err)
	}

	crashed, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open crashed conn: %v", err)
	}
	if err := crashed.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1, $2)",
		relationshipReferenceKeyBackfillAdvisoryLockClass, relationshipReferenceKeyBackfillAdvisoryLockID).Scan(&locked); err != nil || !locked {
		t.Fatalf("acquire crashed lock = (%v, %v), want (true, nil)", locked, err)
	}
	_ = crashed.Raw(func(any) error { return driver.ErrBadConn })
	_ = crashed.Close()
	ran, err = withRelationshipReferenceKeyBackfillLeadership(ctx, db, func(context.Context, *sql.Conn) error {
		calls++
		return nil
	})
	if err != nil || !ran || calls != 1 {
		t.Fatalf("crashed-owner takeover = (ran=%v, calls=%d, err=%v), want (true, 1, nil)", ran, calls, err)
	}

	// 2. Single-connection pool (MaxOpenConns=1) safety: queries & page txs share the lock conn.
	db.SetMaxOpenConns(1)
	singleCtx, singleCancel := context.WithTimeout(ctx, 5*time.Second)
	defer singleCancel()
	ran, err = withRelationshipReferenceKeyBackfillLeadership(singleCtx, db, func(passCtx context.Context, conn *sql.Conn) error {
		bound := packageManifestBackfillConn{conn: conn}
		ready, probeErr := postgres.RelationshipReferenceCandidateKeysReady(passCtx, bound)
		if probeErr != nil {
			return probeErr
		}
		if ready {
			return errors.New("unexpected ready=true before backfill")
		}
		return nil
	})
	if err != nil || !ran {
		t.Fatalf("MaxOpenConns=1 leadership pass = (ran=%v, err=%v), want (true, nil)", ran, err)
	}
	db.SetMaxOpenConns(10)

	// 3. Two concurrent runRelationshipReferenceKeyBackfill runners competing for (5318, 12019)
	// with small BatchesPerPass/PageSize to force multi-pass partial resume across Pass 1..4.
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := relationshipReferenceKeyBackfillConfig{
		Enabled:          true,
		FastPollInterval: 100 * time.Millisecond,
		IdlePollInterval: 100 * time.Millisecond,
		BatchesPerPass:   1,
		PageSize:         2,
	}

	if err := leader.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1, $2)",
		relationshipReferenceKeyBackfillAdvisoryLockClass, relationshipReferenceKeyBackfillAdvisoryLockID).Scan(&locked); err != nil || !locked {
		t.Fatalf("re-acquire leader lock = (%v, %v), want (true, nil)", locked, err)
	}

	runCtx, cancelRunners := context.WithCancel(ctx)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- runRelationshipReferenceKeyBackfill(runCtx, db, cfg, instruments, logger)
		}()
	}

	waitDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitDeadline) {
		outcomes, _, _ := collectRelationshipReferenceBackfillMetrics(t, ctx, reader)
		if outcomes[telemetry.RelationshipReferenceKeyBackfillOutcomeContended] >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := leader.QueryRowContext(ctx, "SELECT pg_advisory_unlock($1, $2)",
		relationshipReferenceKeyBackfillAdvisoryLockClass, relationshipReferenceKeyBackfillAdvisoryLockID).Scan(&locked); err != nil || !locked {
		cancelRunners()
		wg.Wait()
		t.Fatalf("release leader lock = (%v, %v), want (true, nil)", locked, err)
	}

	store := postgres.SQLDB{DB: db}
	readyDeadline := time.Now().Add(15 * time.Second)
	ready := false
	for time.Now().Before(readyDeadline) {
		var readyErr error
		ready, readyErr = postgres.RelationshipReferenceCandidateKeysReady(ctx, store)
		if readyErr != nil {
			cancelRunners()
			wg.Wait()
			t.Fatalf("probe ready: %v", readyErr)
		}
		if ready {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancelRunners()
	wg.Wait()
	close(errs)
	for runErr := range errs {
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("runner exit error = %v, want context.Canceled", runErr)
		}
	}
	if !ready {
		t.Fatal("relationship_reference_candidate_keys_v3 marker was not stamped by concurrent runners")
	}

	outcomes, readyVal, orphansVal := collectRelationshipReferenceBackfillMetrics(t, ctx, reader)
	if outcomes[telemetry.RelationshipReferenceKeyBackfillOutcomeContended] < 1 {
		t.Fatalf("contended passes = %d, want >= 1 (outcomes=%v)", outcomes[telemetry.RelationshipReferenceKeyBackfillOutcomeContended], outcomes)
	}
	if outcomes[telemetry.RelationshipReferenceKeyBackfillOutcomeReady] < 1 {
		t.Fatalf("ready passes = %d, want >= 1 (outcomes=%v)", outcomes[telemetry.RelationshipReferenceKeyBackfillOutcomeReady], outcomes)
	}
	if outcomes[telemetry.RelationshipReferenceKeyBackfillOutcomeFailed] != 0 {
		t.Fatalf("failed passes = %d, want 0 (outcomes=%v)", outcomes[telemetry.RelationshipReferenceKeyBackfillOutcomeFailed], outcomes)
	}
	if readyVal != 1 || orphansVal != 0 {
		t.Fatalf("gauges ready=%d orphans=%d, want 1/0", readyVal, orphansVal)
	}
}

func TestStartGeneralMaintenanceLoopsRunsRelationshipReferenceKeyBackfillLive(t *testing.T) {
	ctx, db := openReducerRelationshipReferenceBackfillLiveDB(t)
	seedReducerRelationshipReferenceFacts(t, ctx, db)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := relationshipReferenceKeyBackfillConfig{
		Enabled:          true,
		FastPollInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Second,
		BatchesPerPass:   25,
		PageSize:         500,
	}

	loopCtx, cancelLoops := context.WithCancel(ctx)
	wait := startGeneralMaintenanceLoops(loopCtx, true, securityAlertKeyBackfillConfig{Enabled: false}, cfg, factRecordsDomainFamilyBackfillConfig{Enabled: false}, factRecordsPartitionShadowBackfillConfig{Enabled: false}, false, backstop.Config{}, db, nil, "", nil, nil, instruments, logger, nil)

	store := postgres.SQLDB{DB: db}
	deadline := time.Now().Add(10 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		var readyErr error
		ready, readyErr = postgres.RelationshipReferenceCandidateKeysReady(ctx, store)
		if readyErr != nil {
			cancelLoops()
			wait()
			t.Fatalf("probe ready: %v", readyErr)
		}
		if ready {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancelLoops()
	wait()

	if !ready {
		t.Fatal("startGeneralMaintenanceLoops(enabled=true) did not stamp relationship_reference_candidate_keys_v3")
	}
	var keyCount, preV3Count int
	if err := db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE keys_version < 3) FROM relationship_reference_candidate_keys`).Scan(&keyCount, &preV3Count); err != nil {
		t.Fatalf("count keys: %v", err)
	}
	if keyCount != 4 || preV3Count != 0 {
		t.Fatalf("keys=%d preV3=%d, want 4/0 (4 live non-tombstone facts, orphan deleted, tombstone skipped)", keyCount, preV3Count)
	}
}

func collectRelationshipReferenceBackfillMetrics(
	t *testing.T,
	ctx context.Context,
	reader *sdkmetric.ManualReader,
) (outcomes map[string]int64, readyVal, orphansVal int64) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	outcomes = map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "eshu_dp_relationship_reference_key_backfill_passes_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					for _, attr := range dp.Attributes.ToSlice() {
						if string(attr.Key) == telemetry.MetricDimensionOutcome {
							outcomes[attr.Value.AsString()] += dp.Value
						}
					}
				}
			case "eshu_dp_relationship_reference_key_backfill_ready":
				if dps := m.Data.(metricdata.Gauge[int64]).DataPoints; len(dps) > 0 {
					readyVal = dps[len(dps)-1].Value
				}
			case "eshu_dp_relationship_reference_key_backfill_orphans":
				if dps := m.Data.(metricdata.Gauge[int64]).DataPoints; len(dps) > 0 {
					orphansVal = dps[len(dps)-1].Value
				}
			}
		}
	}
	return outcomes, readyVal, orphansVal
}
