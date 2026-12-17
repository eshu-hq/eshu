// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12012 disposable PostgreSQL 18 proof of security-alert key backfill advisory lock (5318, 12012) contention, single-connection pool safety, two concurrent runSecurityAlertKeyBackfill runners with OTel contended/ready metrics, and startGeneralMaintenanceLoops with enabled=true; disposable database from ESHU_POSTGRES_DSN with ESHU_POSTGRES_DISPOSABLE=1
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

func openReducerSecurityAlertBackfillLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run #12012 reducer backfill live proofs")
	}
	return postgresproof.OpenDisposableBootstrapDatabase(
		t, dsn, os.Getenv("ESHU_POSTGRES_DISPOSABLE"), 5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		},
	)
}

func seedReducerSecurityAlertFacts(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes (
		    scope_id, scope_kind, source_system, source_key, collector_kind,
		    partition_key, observed_at, ingested_at, status, active_generation_id
		) VALUES ('scope-live', 'repository', 'git', 'scope-live', 'git', 'scope-live', NOW(), NOW(), 'active', 'gen-live')
		ON CONFLICT (scope_id) DO NOTHING`,
		`INSERT INTO scope_generations (
		    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
		) VALUES ('gen-live', 'scope-live', 'snapshot', NOW(), NOW(), 'active')
		ON CONFLICT (generation_id) DO NOTHING`,
		`INSERT INTO fact_records (
		    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
		    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		) VALUES
		('live-alert-1', 'scope-live', 'gen-live', 'security_alert.repository_alert', 'live-alert-1', 'github', 'live-alert-1', NOW(), NOW(), FALSE, '{"repository_id": "acme/live-app", "cve_id": "CVE-2026-1001"}', fact_domain_family('security_alert.repository_alert')),
		('live-cons-1',  'scope-live', 'gen-live', 'reducer_package_consumption_correlation', 'live-cons-1', 'package_registry', 'live-cons-1', NOW(), NOW(), FALSE, '{"repository_id": "acme/live-app", "package_id": "pkg:npm/live-pkg"}', fact_domain_family('reducer_package_consumption_correlation')),
		('live-empty-1', 'scope-live', 'gen-live', 'security_alert.repository_alert', 'live-empty-1', 'github', 'live-empty-1', NOW(), NOW(), FALSE, '{}', fact_domain_family('security_alert.repository_alert'))`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed reducer security alert facts: %v", err)
		}
	}
}

func TestSecurityAlertKeyBackfillLeadershipContentionAndDrainLive(t *testing.T) {
	ctx, db := openReducerSecurityAlertBackfillLiveDB(t)
	seedReducerSecurityAlertFacts(t, ctx, db)

	// 1. Direct advisory lock contention, release takeover, and crashed-owner takeover.
	leader, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open leader conn: %v", err)
	}
	defer func() { _ = leader.Close() }()
	var locked bool
	if err := leader.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1, $2)",
		securityAlertKeyBackfillAdvisoryLockClass, securityAlertKeyBackfillAdvisoryLockID).Scan(&locked); err != nil || !locked {
		t.Fatalf("acquire leader lock = (%v, %v), want (true, nil)", locked, err)
	}
	calls := 0
	ran, err := withSecurityAlertKeyBackfillLeadership(ctx, db, func(context.Context, *sql.Conn) error {
		calls++
		return nil
	})
	if err != nil || ran || calls != 0 {
		t.Fatalf("contended candidate = (ran=%v, calls=%d, err=%v), want (false, 0, nil)", ran, calls, err)
	}
	if err := leader.QueryRowContext(ctx, "SELECT pg_advisory_unlock($1, $2)",
		securityAlertKeyBackfillAdvisoryLockClass, securityAlertKeyBackfillAdvisoryLockID).Scan(&locked); err != nil || !locked {
		t.Fatalf("release leader lock = (%v, %v), want (true, nil)", locked, err)
	}

	// Crashed owner connection releases session lock when dropped.
	crashed, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open crashed conn: %v", err)
	}
	if err := crashed.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1, $2)",
		securityAlertKeyBackfillAdvisoryLockClass, securityAlertKeyBackfillAdvisoryLockID).Scan(&locked); err != nil || !locked {
		t.Fatalf("acquire crashed lock = (%v, %v), want (true, nil)", locked, err)
	}
	_ = crashed.Raw(func(any) error { return driver.ErrBadConn })
	_ = crashed.Close()
	ran, err = withSecurityAlertKeyBackfillLeadership(ctx, db, func(context.Context, *sql.Conn) error {
		calls++
		return nil
	})
	if err != nil || !ran || calls != 1 {
		t.Fatalf("crashed-owner takeover = (ran=%v, calls=%d, err=%v), want (true, 1, nil)", ran, calls, err)
	}

	// 2. Single-connection pool must not starve because queries & txs share the lock conn.
	db.SetMaxOpenConns(1)
	singleCtx, singleCancel := context.WithTimeout(ctx, 5*time.Second)
	defer singleCancel()
	ran, err = withSecurityAlertKeyBackfillLeadership(singleCtx, db, func(passCtx context.Context, conn *sql.Conn) error {
		bound := packageManifestBackfillConn{conn: conn}
		ready, probeErr := postgres.SecurityAlertReconciliationKeysReady(passCtx, bound)
		if probeErr != nil {
			return probeErr
		}
		if ready {
			return errors.New("unexpected ready=true before backfill")
		}
		return nil
	})
	if err != nil || !ran {
		t.Fatalf("single-connection pool leadership pass = (ran=%v, err=%v), want (true, nil)", ran, err)
	}
	db.SetMaxOpenConns(10)

	// 3. Two concurrent runSecurityAlertKeyBackfill runners competing for (5318, 12012):
	// hold the lock while runner A is launched so contender telemetry is deterministically
	// observed, then release so both race and one drains, cleans the planted orphan,
	// and stamps ready while the other contends cleanly.
	if _, err := db.ExecContext(ctx, `
INSERT INTO security_alert_reconciliation_keys (fact_id, scope_id, generation_id, key_kind, key_value)
VALUES ('orphan-live', 'scope-live', 'gen-live', 'repository', 'acme/gone')`); err != nil {
		t.Fatalf("plant orphan: %v", err)
	}

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := securityAlertKeyBackfillConfig{
		Enabled:          true,
		FastPollInterval: 100 * time.Millisecond,
		IdlePollInterval: 100 * time.Millisecond,
		BatchesPerPass:   25,
		PageSize:         500,
	}

	// Hold lock briefly so the contender runner hits the contended branch cleanly.
	if err := leader.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1, $2)",
		securityAlertKeyBackfillAdvisoryLockClass, securityAlertKeyBackfillAdvisoryLockID).Scan(&locked); err != nil || !locked {
		t.Fatalf("re-acquire leader lock = (%v, %v), want (true, nil)", locked, err)
	}

	runCtx, cancelRunners := context.WithCancel(ctx)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- runSecurityAlertKeyBackfill(runCtx, db, cfg, instruments, logger)
		}()
	}

	// Wait until at least one contended pass is recorded, then release leader lock.
	waitDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitDeadline) {
		outcomes, _, _ := collectSecurityAlertBackfillMetrics(t, ctx, reader)
		if outcomes[telemetry.SecurityAlertKeyBackfillOutcomeContended] >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := leader.QueryRowContext(ctx, "SELECT pg_advisory_unlock($1, $2)",
		securityAlertKeyBackfillAdvisoryLockClass, securityAlertKeyBackfillAdvisoryLockID).Scan(&locked); err != nil || !locked {
		cancelRunners()
		wg.Wait()
		t.Fatalf("release leader lock for runners = (%v, %v), want (true, nil)", locked, err)
	}

	// Wait until the ready marker is stamped by the elected runner.
	store := postgres.SQLDB{DB: db}
	readyDeadline := time.Now().Add(10 * time.Second)
	ready := false
	for time.Now().Before(readyDeadline) {
		var readyErr error
		ready, readyErr = postgres.SecurityAlertReconciliationKeysReady(ctx, store)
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
		t.Fatal("security_alert_reconciliation_keys_v1 marker was not stamped by concurrent runners")
	}

	outcomes, readyVal, orphansVal := collectSecurityAlertBackfillMetrics(t, ctx, reader)
	if outcomes[telemetry.SecurityAlertKeyBackfillOutcomeContended] < 1 {
		t.Fatalf("contended passes = %d, want >= 1 (outcomes=%v)", outcomes[telemetry.SecurityAlertKeyBackfillOutcomeContended], outcomes)
	}
	if outcomes[telemetry.SecurityAlertKeyBackfillOutcomeReady] < 1 {
		t.Fatalf("ready passes = %d, want >= 1 (outcomes=%v)", outcomes[telemetry.SecurityAlertKeyBackfillOutcomeReady], outcomes)
	}
	if outcomes[telemetry.SecurityAlertKeyBackfillOutcomeFailed] != 0 {
		t.Fatalf("failed passes = %d, want 0 (outcomes=%v)", outcomes[telemetry.SecurityAlertKeyBackfillOutcomeFailed], outcomes)
	}
	if readyVal != 1 || orphansVal != 0 {
		t.Fatalf("gauges ready=%d orphans=%d, want 1/0", readyVal, orphansVal)
	}
}

func TestStartGeneralMaintenanceLoopsRunsSecurityAlertKeyBackfillLive(t *testing.T) {
	ctx, db := openReducerSecurityAlertBackfillLiveDB(t)
	seedReducerSecurityAlertFacts(t, ctx, db)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := securityAlertKeyBackfillConfig{
		Enabled:          true,
		FastPollInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Second,
		BatchesPerPass:   25,
		PageSize:         500,
	}

	loopCtx, cancelLoops := context.WithCancel(ctx)
	wait := startGeneralMaintenanceLoops(loopCtx, true, cfg, relationshipReferenceKeyBackfillConfig{Enabled: false}, factRecordsDomainFamilyBackfillConfig{Enabled: false}, factRecordsPartitionShadowBackfillConfig{Enabled: false}, false, backstop.Config{}, db, nil, "", nil, nil, instruments, logger, nil)

	store := postgres.SQLDB{DB: db}
	deadline := time.Now().Add(10 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		var readyErr error
		ready, readyErr = postgres.SecurityAlertReconciliationKeysReady(ctx, store)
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
		t.Fatal("startGeneralMaintenanceLoops(enabled=true) did not stamp security_alert_reconciliation_keys_v1")
	}
	var keyCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM security_alert_reconciliation_keys`).Scan(&keyCount); err != nil {
		t.Fatalf("count keys: %v", err)
	}
	if keyCount != 4 {
		t.Fatalf("security_alert_reconciliation_keys count = %d, want 4 (2 alert keys + 2 consumption keys)", keyCount)
	}
}

func collectSecurityAlertBackfillMetrics(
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
			case "eshu_dp_security_alert_key_backfill_passes_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					for _, attr := range dp.Attributes.ToSlice() {
						if string(attr.Key) == telemetry.MetricDimensionOutcome {
							outcomes[attr.Value.AsString()] += dp.Value
						}
					}
				}
			case "eshu_dp_security_alert_key_backfill_ready":
				if dps := m.Data.(metricdata.Gauge[int64]).DataPoints; len(dps) > 0 {
					readyVal = dps[len(dps)-1].Value
				}
			case "eshu_dp_security_alert_key_backfill_orphans":
				if dps := m.Data.(metricdata.Gauge[int64]).DataPoints; len(dps) > 0 {
					orphansVal = dps[len(dps)-1].Value
				}
			}
		}
	}
	return outcomes, readyVal, orphansVal
}
