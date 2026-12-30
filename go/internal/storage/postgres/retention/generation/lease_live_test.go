// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retention"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/testutil"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	retentiongeneration "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openGenerationRetentionLeaseLiveDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN, ESHU_POSTGRES_TEST_DSN, or ESHU_POSTGRES_DSN to run the generation retention lease live proof")
	}
	optIn := reducerFairnessProofOptIn(t, dsn)
	if optIn != "1" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE=1 or ESHU_POSTGRES_DISPOSABLE=1 to run the generation retention lease live proof on a cloned database")
	}
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive Postgres administrative DSN: %v", err)
	}
	template := postgresproof.OpenIsolatedBootstrapTemplate(t, admin, optIn, 5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	ctx, database := postgresproof.OpenIsolatedBootstrapTemplateClone(t, admin, optIn, 5*time.Minute, template)
	database.SetMaxOpenConns(8)
	return database, ctx
}

type liveRetentionStorePruner struct {
	store         retentiongeneration.GenerationRetentionStore
	active        *atomic.Int32
	maxConcurrent *atomic.Int32
	overlapPasses *atomic.Int32
	passes        *atomic.Int32
	gensPruned    *atomic.Int64
	onCall        func(ctx context.Context) error
}

func (p *liveRetentionStorePruner) PruneSupersededGenerations(
	ctx context.Context,
	policy retention.Policy,
) (retention.Result, error) {
	if p.active != nil {
		cur := p.active.Add(1)
		if cur > 1 && p.overlapPasses != nil {
			p.overlapPasses.Add(1)
		}
		if p.maxConcurrent != nil {
			for prev := p.maxConcurrent.Load(); cur > prev; prev = p.maxConcurrent.Load() {
				if p.maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
		}
		defer p.active.Add(-1)
	}
	if p.onCall != nil {
		if err := p.onCall(ctx); err != nil {
			return retention.Result{}, err
		}
	}
	res, err := p.store.PruneSupersededGenerations(ctx, retentiongeneration.GenerationRetentionPolicy{
		MinSupersededGenerations: policy.MinSupersededGenerations,
		MaxSupersededAge:         policy.MaxSupersededAge,
		HardMaxSupersededAge:     policy.HardMaxSupersededAge,
		BatchGenerationLimit:     policy.BatchGenerationLimit,
		BatchRowLimit:            policy.BatchRowLimit,
		PolicyScope:              policy.PolicyScope,
		PolicyRevision:           policy.PolicyRevision,
	})
	if err != nil {
		return retention.Result{}, err
	}
	if p.passes != nil && res.GenerationsPruned > 0 {
		p.passes.Add(1)
	}
	if p.gensPruned != nil {
		p.gensPruned.Add(int64(res.GenerationsPruned))
	}
	return retention.Result{GenerationsPruned: res.GenerationsPruned, RowsPruned: res.RowsPruned, Skipped: res.Skipped, Duration: res.Duration}, nil
}

func seedRetentionLeaseCorpus(t *testing.T, ctx context.Context, db *sql.DB, scopes, supersededPerScope, factsPerGen, workPerGen int) {
	t.Helper()
	steps := []struct {
		sql  string
		args []any
	}{
		{
			`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
			 SELECT 'ret-scope-' || s, 'repository', 'git', 'repo-' || s, 'git', 'repo-' || s, now(), now(), 'active', '{}'::jsonb
			 FROM generate_series(1, $1) AS s`,
			[]any{scopes},
		},
		{
			`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
			 SELECT 'ret-gen-active-' || s, 'ret-scope-' || s, 'snapshot', now(), now(), 'active'
			 FROM generate_series(1, $1) AS s`,
			[]any{scopes},
		},
		{
			`UPDATE ingestion_scopes SET active_generation_id = 'ret-gen-active-' || substring(scope_id FROM 'ret-scope-(.*)') WHERE scope_id LIKE 'ret-scope-%'`,
			nil,
		},
		{
			`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, superseded_at)
			 SELECT 'ret-gen-old-' || s || '-' || g, 'ret-scope-' || s, 'snapshot',
			   now() - interval '3 days' - ((s * 10 + g) * interval '1 minute'),
			   now() - interval '3 days' - ((s * 10 + g) * interval '1 minute'),
			   'superseded', now() - interval '2 days' - ((s * 10 + g) * interval '1 minute')
			 FROM generate_series(1, $1) AS s CROSS JOIN generate_series(1, $2) AS g`,
			[]any{scopes, supersededPerScope},
		},
		{
			`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
			 SELECT 'ret-fact-' || s || '-' || g || '-' || f, 'ret-scope-' || s, 'ret-gen-old-' || s || '-' || g,
			   'repository', 'k-' || s || '-' || g || '-' || f, 'git', 'k-' || s || '-' || g || '-' || f,
			   now() - interval '3 days', now() - interval '3 days', jsonb_build_object('repo_id', 'repo-' || s, 'idx', f), fact_domain_family('repository')
			 FROM generate_series(1, $1) AS s CROSS JOIN generate_series(1, $2) AS g CROSS JOIN generate_series(1, $3) AS f`,
			[]any{scopes, supersededPerScope, factsPerGen},
		},
		{
			`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
			 SELECT 'ret-work-' || s || '-' || g || '-' || w, 'ret-scope-' || s, 'ret-gen-old-' || s || '-' || g,
			   'reducer', 'code_call', 'succeeded', now() - interval '3 days', now() - interval '3 days'
			 FROM generate_series(1, $1) AS s CROSS JOIN generate_series(1, $2) AS g CROSS JOIN generate_series(1, $3) AS w`,
			[]any{scopes, supersededPerScope, workPerGen},
		},
		{`ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records; ANALYZE fact_work_items;`, nil},
	}
	for _, s := range steps {
		_, err := db.ExecContext(ctx, s.sql, s.args...)
		require.NoError(t, err)
	}
}

func TestGenerationRetentionPartitionLeaseContentionAndLossLive(t *testing.T) {
	db, ctx := openGenerationRetentionLeaseLiveDB(t)
	seedRetentionLeaseCorpus(t, ctx, db, 3, 1, 5, 2)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := telemetry.NewInstruments(provider.Meter("test"))
	require.NoError(t, err)

	leaseStore := intentsstore.NewSharedIntentStore(postgres.SQLDB{DB: db})
	policy := retention.Policy{
		MinSupersededGenerations: 0,
		MaxSupersededAge:         time.Hour,
		BatchGenerationLimit:     1,
		BatchRowLimit:            100_000,
		PolicyScope:              "global",
		PolicyRevision:           "10792-live-lease",
	}

	entered := make(chan struct{})
	proceed := make(chan struct{})
	var active, maxConcurrent atomic.Int32

	storeA := retentiongeneration.NewGenerationRetentionStore(postgres.SQLDB{DB: db})
	storeA.BeforePruneTransaction = func() {
		close(entered)
		<-proceed
	}
	var runnerALogs bytes.Buffer
	runnerA := &retention.Runner{
		Pruner:       &liveRetentionStorePruner{store: storeA, active: &active, maxConcurrent: &maxConcurrent},
		LeaseManager: leaseStore,
		Config:       retention.Config{PollInterval: time.Hour, LeaseOwner: "owner-a", LeaseTTL: 6 * time.Second, Policy: policy},
		Instruments:  instruments,
		Logger:       slog.New(slog.NewTextHandler(&runnerALogs, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}
	runnerB := &retention.Runner{
		Pruner:       &liveRetentionStorePruner{store: retentiongeneration.NewGenerationRetentionStore(postgres.SQLDB{DB: db}), active: &active, maxConcurrent: &maxConcurrent},
		LeaseManager: leaseStore,
		Config:       retention.Config{PollInterval: time.Hour, LeaseOwner: "owner-b", LeaseTTL: 6 * time.Second, Policy: policy},
		Instruments:  instruments,
	}

	type passOut struct {
		res retention.Result
		err error
	}
	doneA := make(chan passOut, 1)
	go func() {
		res, runErr := runnerA.RunOnce(ctx)
		doneA <- passOut{res: res, err: runErr}
	}()
	<-entered

	var owner string
	var initialExpiry time.Time
	require.NoError(t, db.QueryRowContext(ctx, `
		SELECT lease_owner, lease_expires_at
		FROM shared_projection_partition_leases
		WHERE projection_domain = 'generation_retention' AND partition_id = 0`,
	).Scan(&owner, &initialExpiry))
	require.Equal(t, "owner-a", owner)

	// Contending owner must skip cleanly and increment lease_contended counter by 1.
	resB, errB := runnerB.RunOnce(ctx)
	require.NoError(t, errB)
	require.False(t, resB.LeaseAcquired)
	require.Equal(t, 0, resB.GenerationsPruned)

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(ctx, &rm))
	require.Equal(t, int64(1), testutil.CounterValue(
		t, rm, "eshu_dp_generation_retention_skipped_total", map[string]string{"reason": "lease_contended"},
	))

	// Wait for the TTL/2 heartbeat to renew the lease while preserving owner-a.
	renewed := false
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		var curOwner string
		var curExpiry time.Time
		require.NoError(t, db.QueryRowContext(ctx, `
			SELECT lease_owner, lease_expires_at
			FROM shared_projection_partition_leases
			WHERE projection_domain = 'generation_retention' AND partition_id = 0`,
		).Scan(&curOwner, &curExpiry))
		require.Equal(t, "owner-a", curOwner)
		if curExpiry.After(initialExpiry) {
			renewed = true
			break
		}
	}
	require.True(t, renewed, "TTL/2 heartbeat must extend lease_expires_at while preserving owner-a")

	close(proceed)
	outA := <-doneA
	require.NoError(t, outA.err, "runnerA logs: %s", runnerALogs.String())
	require.True(t, outA.res.LeaseAcquired)
	require.Equal(t, 1, outA.res.GenerationsPruned)
	require.Equal(t, int32(1), maxConcurrent.Load())

	var releasedOwner sql.NullString
	var releasedExpiry sql.NullTime
	require.NoError(t, db.QueryRowContext(ctx, `
		SELECT lease_owner, lease_expires_at
		FROM shared_projection_partition_leases
		WHERE projection_domain = 'generation_retention' AND partition_id = 0`,
	).Scan(&releasedOwner, &releasedExpiry))
	require.False(t, releasedOwner.Valid, "owner-qualified release must clear lease_owner")
	require.False(t, releasedExpiry.Valid, "owner-qualified release must clear lease_expires_at")

	// After release, owner-b acquires and prunes cleanly without incrementing lease_contended.
	resB2, errB2 := runnerB.RunOnce(ctx)
	require.NoError(t, errB2)
	require.True(t, resB2.LeaseAcquired)
	require.Equal(t, 1, resB2.GenerationsPruned)

	rm = metricdata.ResourceMetrics{}
	require.NoError(t, reader.Collect(ctx, &rm))
	require.Equal(t, int64(1), testutil.CounterValue(
		t, rm, "eshu_dp_generation_retention_skipped_total", map[string]string{"reason": "lease_contended"},
	))

	// Mid-pass lease takeover must cancel passCtx and leave the new owner's row untouched.
	var lossLogs bytes.Buffer
	enteredLoss := make(chan struct{})
	runnerLoss := &retention.Runner{
		Pruner: &liveRetentionStorePruner{
			store: retentiongeneration.NewGenerationRetentionStore(postgres.SQLDB{DB: db}),
			onCall: func(passCtx context.Context) error {
				close(enteredLoss)
				select {
				case <-passCtx.Done():
					return passCtx.Err()
				case <-time.After(8 * time.Second):
					return fmt.Errorf("passCtx not canceled after lease takeover")
				}
			},
		},
		LeaseManager: leaseStore,
		Config:       retention.Config{PollInterval: time.Hour, LeaseOwner: "owner-a", LeaseTTL: 4 * time.Second, Policy: policy},
		Instruments:  instruments,
		Logger:       slog.New(slog.NewTextHandler(&lossLogs, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}

	lossDone := make(chan error, 1)
	go func() {
		_, runErr := runnerLoss.RunOnce(ctx)
		lossDone <- runErr
	}()
	<-enteredLoss

	_, err = db.ExecContext(ctx, `
		UPDATE shared_projection_partition_leases
		SET lease_owner = 'owner-takeover',
		    lease_expires_at = now() + interval '5 minutes',
		    updated_at = now()
		WHERE projection_domain = 'generation_retention' AND partition_id = 0`)
	require.NoError(t, err)

	require.ErrorContains(t, <-lossDone, "generation retention partition lease lost during renewal")
	require.Contains(t, lossLogs.String(), "generation retention partition lease lost during renewal")
	require.NotContains(t, lossLogs.String(), "generation retention partition lease renewal failed")

	var survivorOwner string
	var survivorActive bool
	require.NoError(t, db.QueryRowContext(ctx, `
		SELECT lease_owner, lease_expires_at > now()
		FROM shared_projection_partition_leases
		WHERE projection_domain = 'generation_retention' AND partition_id = 0`,
	).Scan(&survivorOwner, &survivorActive))
	require.Equal(t, "owner-takeover", survivorOwner)
	require.True(t, survivorActive, "aborted owner must not clobber takeover owner's lease row")
}

type realRetentionIOBenchMetrics struct {
	maxConcurrent     int32
	overlapPasses     int32
	passesCompleted   int32
	generationsPruned int64
	bufferHits        int64
	tableScans        int64
}

func runRealRetentionIOBench(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	useLease bool,
	batchCooldown time.Duration,
	batchGenLimit int,
	pollInterval time.Duration,
	window time.Duration,
) realRetentionIOBenchMetrics {
	t.Helper()

	var schemaName string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schemaName))

	flushAndQueryStats := func() (bufferHits, tableScans int64) {
		db.SetMaxIdleConns(0)
		_, execErr := db.ExecContext(ctx, `SELECT pg_stat_force_next_flush(), pg_stat_clear_snapshot()`)
		require.NoError(t, execErr)
		time.Sleep(50 * time.Millisecond)
		_, execErr = db.ExecContext(ctx, `SELECT pg_stat_clear_snapshot()`)
		require.NoError(t, execErr)
		queryErr := db.QueryRowContext(ctx, `
			SELECT
				COALESCE(SUM(io.heap_blks_hit + io.heap_blks_read + io.idx_blks_hit + io.idx_blks_read), 0),
				COALESCE(SUM(st.idx_scan + st.seq_scan), 0)
			FROM pg_statio_user_tables io
			JOIN pg_stat_user_tables st
			  ON io.relid = st.relid
			WHERE io.schemaname = $1
			  AND io.relname IN ('scope_generations', 'fact_records', 'fact_work_items', 'ingestion_scopes')`,
			schemaName,
		).Scan(&bufferHits, &tableScans)
		require.NoError(t, queryErr)
		return bufferHits, tableScans
	}

	baseHits, baseScans := flushAndQueryStats()
	db.SetMaxIdleConns(8)

	var active, maxConcurrent, overlapPasses, passesCompleted atomic.Int32
	var generationsPruned atomic.Int64

	var leaseMgr retention.PartitionLeaseManager
	if useLease {
		leaseMgr = intentsstore.NewSharedIntentStore(postgres.SQLDB{DB: db})
	}
	newRunner := func(owner string) *retention.Runner {
		return &retention.Runner{
			Pruner: &liveRetentionStorePruner{
				store:         retentiongeneration.NewGenerationRetentionStore(postgres.SQLDB{DB: db}),
				active:        &active,
				maxConcurrent: &maxConcurrent,
				overlapPasses: &overlapPasses,
				passes:        &passesCompleted,
				gensPruned:    &generationsPruned,
			},
			LeaseManager: leaseMgr,
			Config: retention.Config{
				PollInterval:  pollInterval,
				BatchCooldown: batchCooldown,
				LeaseOwner:    owner,
				LeaseTTL:      5 * time.Minute,
				Policy: retention.Policy{
					MinSupersededGenerations: 0,
					MaxSupersededAge:         time.Hour,
					BatchGenerationLimit:     batchGenLimit,
					BatchRowLimit:            100_000,
					PolicyScope:              "global",
					PolicyRevision:           "10792-io-bench",
				},
			},
		}
	}

	winCtx, winCancel := context.WithTimeout(ctx, window)
	defer winCancel()

	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, r := range []*retention.Runner{newRunner("lane-general:1"), newRunner("lane-vulnerability:2")} {
		r := r
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_ = r.Run(winCtx)
		}()
	}
	close(start)
	wg.Wait()

	afterHits, afterScans := flushAndQueryStats()
	return realRetentionIOBenchMetrics{
		maxConcurrent:     maxConcurrent.Load(),
		overlapPasses:     overlapPasses.Load(),
		passesCompleted:   passesCompleted.Load(),
		generationsPruned: generationsPruned.Load(),
		bufferHits:        afterHits - baseHits,
		tableScans:        afterScans - baseScans,
	}
}

func TestGenerationRetentionStoreRealPruneBeforeAfterIOLive(t *testing.T) {
	beforeDB, beforeCtx := openGenerationRetentionLeaseLiveDB(t)
	afterDB, afterCtx := openGenerationRetentionLeaseLiveDB(t)

	const (
		scopes             = 2500
		supersededPerScope = 10
		factsPerGen        = 2
		workPerGen         = 1
		batchGenLimit      = 20
		pollInterval       = 250 * time.Millisecond
		window             = 6 * time.Second
		afterCooldown      = 5 * time.Second
	)
	seedRetentionLeaseCorpus(t, beforeCtx, beforeDB, scopes, supersededPerScope, factsPerGen, workPerGen)
	seedRetentionLeaseCorpus(t, afterCtx, afterDB, scopes, supersededPerScope, factsPerGen, workPerGen)

	before := runRealRetentionIOBench(t, beforeCtx, beforeDB, false, 0, batchGenLimit, pollInterval, window)
	after := runRealRetentionIOBench(t, afterCtx, afterDB, true, afterCooldown, batchGenLimit, pollInterval, window)

	t.Logf(
		"real GenerationRetentionStore IO proof (%d scopes x %d superseded gens = %d gens, %d facts, %d work_items; window=%s, poll=%s, batch_limit=%d matched)\n"+
			"  before (unleased, cooldown=0, batch_limit=%d): max_concurrent=%d overlaps=%d non_empty_passes=%d gens_pruned=%d block_touches=%d table_scans=%d\n"+
			"  after  (leased, cooldown=%s, batch_limit=%d): max_concurrent=%d overlaps=%d non_empty_passes=%d gens_pruned=%d block_touches=%d table_scans=%d",
		scopes, supersededPerScope, scopes*supersededPerScope,
		scopes*supersededPerScope*factsPerGen, scopes*supersededPerScope*workPerGen,
		window, pollInterval, batchGenLimit,
		batchGenLimit, before.maxConcurrent, before.overlapPasses, before.passesCompleted, before.generationsPruned, before.bufferHits, before.tableScans,
		afterCooldown, batchGenLimit, after.maxConcurrent, after.overlapPasses, after.passesCompleted, after.generationsPruned, after.bufferHits, after.tableScans,
	)

	require.GreaterOrEqual(t, before.maxConcurrent, int32(2), "unleased 2-lane retention must overlap concurrently")
	require.Greater(t, before.overlapPasses, int32(0), "unleased 2-lane retention must record overlapping passes")
	require.Less(t, before.generationsPruned, int64(scopes*supersededPerScope), "before arm must stay backlogged across the matched window")
	require.LessOrEqual(t, after.maxConcurrent, int32(1), "leased 2-lane retention must enforce single-owner exclusion")
	require.Equal(t, int32(0), after.overlapPasses, "leased 2-lane retention must have zero overlapping passes")
	require.Greater(t, after.generationsPruned, int64(0), "leased retention must still make forward pruning progress")
	require.Less(t, after.bufferHits, before.bufferHits, "leased+cooled retention must reduce pg_statio_user_tables block touches in the matched window")
	require.Less(t, after.tableScans, before.tableScans, "leased+cooled retention must reduce pg_stat_user_tables scan count in the matched window")
}
