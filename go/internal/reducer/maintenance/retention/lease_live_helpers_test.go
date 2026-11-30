// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retention"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type liveRetentionBenchResult struct {
	maxConcurrent     int32
	overlapPasses     int32
	passesCompleted   int32
	generationsPruned int64
	factRowsPruned    int64
	contentionSkips   int
	avgInterBatch     time.Duration
	sharedBlockHits   int64
	sharedBlockReads  int64
	idxScans          int64
	explainSummary    string
}

type liveSQLRetentionPruner struct {
	db            *sql.DB
	batchSize     int
	active        *atomic.Int32
	maxConcurrent *atomic.Int32
	overlapPasses *atomic.Int32
	passes        *atomic.Int32
	gensPruned    *atomic.Int64
	factsPruned   *atomic.Int64
	mu            *sync.Mutex
	passStarts    *[]time.Time
}

func (p *liveSQLRetentionPruner) PruneSupersededGenerations(
	ctx context.Context,
	_ retention.Policy,
) (retention.Result, error) {
	cur := p.active.Add(1)
	if cur > 1 {
		p.overlapPasses.Add(1)
	}
	for {
		prev := p.maxConcurrent.Load()
		if cur <= prev || p.maxConcurrent.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer p.active.Add(-1)

	p.mu.Lock()
	*p.passStarts = append(*p.passStarts, time.Now())
	p.mu.Unlock()

	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return retention.Result{}, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT scope_id, generation_id
		FROM scope_generations
		WHERE status = 'superseded'
		ORDER BY superseded_at ASC, generation_id ASC
		LIMIT $1
		FOR UPDATE SKIP LOCKED`, p.batchSize)
	if err != nil {
		return retention.Result{}, err
	}
	var scopes, gens []string
	for rows.Next() {
		var s, g string
		if scanErr := rows.Scan(&s, &g); scanErr != nil {
			_ = rows.Close()
			return retention.Result{}, scanErr
		}
		scopes = append(scopes, s)
		gens = append(gens, g)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return retention.Result{}, err
	}
	_ = rows.Close()
	if len(gens) == 0 {
		if err := tx.Commit(); err != nil {
			return retention.Result{}, err
		}
		return retention.Result{}, nil
	}

	var factCount int64
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*)
		FROM fact_records f
		JOIN unnest($1::text[], $2::text[]) AS target(scope_id, generation_id)
		  ON f.scope_id = target.scope_id AND f.generation_id = target.generation_id`,
		scopes, gens,
	).Scan(&factCount); err != nil {
		return retention.Result{}, err
	}

	delFacts, err := tx.ExecContext(ctx, `
		DELETE FROM fact_records f
		USING unnest($1::text[], $2::text[]) AS target(scope_id, generation_id)
		WHERE f.scope_id = target.scope_id AND f.generation_id = target.generation_id`,
		scopes, gens,
	)
	if err != nil {
		return retention.Result{}, err
	}
	deletedFacts, _ := delFacts.RowsAffected()

	if _, err := tx.ExecContext(ctx, `
		DELETE FROM scope_generations sg
		USING unnest($1::text[], $2::text[]) AS target(scope_id, generation_id)
		WHERE sg.scope_id = target.scope_id AND sg.generation_id = target.generation_id`,
		scopes, gens,
	); err != nil {
		return retention.Result{}, err
	}
	if err := tx.Commit(); err != nil {
		return retention.Result{}, err
	}

	p.passes.Add(1)
	p.gensPruned.Add(int64(len(gens)))
	p.factsPruned.Add(deletedFacts)
	return retention.Result{
		GenerationsPruned: len(gens),
		RowsPruned: map[string]int64{
			"scope_generations": int64(len(gens)),
			"fact_records":      factCount,
		},
	}, nil
}

func runRetentionBeforeAfterLivePostgres(t *testing.T, dsn string, statsDB *sql.DB) {
	const (
		window       = 1500 * time.Millisecond
		pollInterval = 500 * time.Millisecond
		batchSize    = 5
		numScopes    = 30
		gensPerScope = 10  // 300 superseded generations total
		factsPerGen  = 200 // 60,000 superseded fact_records total
	)

	before := measureRetentionLiveScenario(t, dsn, statsDB, "before_unleased", false, 0, pollInterval, window, batchSize, numScopes, gensPerScope, factsPerGen)
	after := measureRetentionLiveScenario(t, dsn, statsDB, "after_leased_paced", true, 200*time.Millisecond, pollInterval, window, batchSize, numScopes, gensPerScope, factsPerGen)

	t.Logf("BEFORE (2 un-leased runners, BatchCooldown=0, poll=%s, window=%s, dataset=%d superseded gens / %d fact_records): max_concurrent=%d overlap_passes=%d passes=%d gens_pruned=%d facts_pruned=%d avg_inter_batch=%s shared_blks_hit=%d shared_blks_read=%d idx_scans=%d explain=%s",
		pollInterval, window, numScopes*gensPerScope, numScopes*gensPerScope*factsPerGen,
		before.maxConcurrent, before.overlapPasses, before.passesCompleted, before.generationsPruned, before.factRowsPruned,
		before.avgInterBatch.Round(time.Millisecond), before.sharedBlockHits, before.sharedBlockReads, before.idxScans, before.explainSummary)
	t.Logf("AFTER  (2 leased runners, PartitionLease + BatchCooldown=200ms, poll=%s, window=%s, dataset=%d superseded gens / %d fact_records): max_concurrent=%d overlap_passes=%d contention_skips=%d passes=%d gens_pruned=%d facts_pruned=%d avg_inter_batch=%s shared_blks_hit=%d shared_blks_read=%d idx_scans=%d explain=%s",
		pollInterval, window, numScopes*gensPerScope, numScopes*gensPerScope*factsPerGen,
		after.maxConcurrent, after.overlapPasses, after.contentionSkips, after.passesCompleted, after.generationsPruned, after.factRowsPruned,
		after.avgInterBatch.Round(time.Millisecond), after.sharedBlockHits, after.sharedBlockReads, after.idxScans, after.explainSummary)

	require.Equal(t, int32(2), before.maxConcurrent, "before: two un-leased runners must run concurrently")
	require.GreaterOrEqual(t, before.overlapPasses, int32(1), "before: must observe overlapping prune passes")
	require.Equal(t, int32(1), after.maxConcurrent, "after: partition lease must enforce strict mutual exclusion")
	require.Zero(t, after.overlapPasses, "after: zero overlapping prune passes allowed under partition lease")
	require.GreaterOrEqual(t, after.contentionSkips, 1, "after: second runner must record lease contention skip")
	require.Less(t, after.passesCompleted, before.passesCompleted, "after: batch cooldown must reduce pass rate in fixed window")
	require.GreaterOrEqual(t, after.avgInterBatch, 90*time.Millisecond, "after: average inter-batch interval must reflect cooldown pacing")
	require.Less(t, after.sharedBlockHits+after.sharedBlockReads, before.sharedBlockHits+before.sharedBlockReads, "after: paced single-owner runner must touch fewer Postgres blocks in fixed window")
}

func measureRetentionLiveScenario(
	t *testing.T,
	dsn string,
	statsDB *sql.DB,
	label string,
	useLease bool,
	batchCooldown time.Duration,
	pollInterval time.Duration,
	window time.Duration,
	batchSize int,
	numScopes int,
	gensPerScope int,
	factsPerGen int,
) liveRetentionBenchResult {
	t.Helper()

	schemaDB := postgresproof.OpenIsolatedSchema(t, dsn, "retention_"+label, func(ctx context.Context, db *sql.DB) error {
		if _, err := db.ExecContext(ctx, postgres.SharedIntentSchemaSQL()); err != nil {
			return fmt.Errorf("apply shared intent schema: %w", err)
		}
		ddl := `
			CREATE TABLE scope_generations (
				generation_id TEXT PRIMARY KEY,
				scope_id TEXT NOT NULL,
				status TEXT NOT NULL,
				superseded_at TIMESTAMPTZ
			);
			CREATE INDEX idx_scope_generations_superseded
				ON scope_generations (status, superseded_at, generation_id);
			CREATE TABLE fact_records (
				fact_id TEXT PRIMARY KEY,
				scope_id TEXT NOT NULL,
				generation_id TEXT NOT NULL,
				payload JSONB NOT NULL
			);
			CREATE INDEX idx_fact_records_scope_gen
				ON fact_records (scope_id, generation_id);`
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			return fmt.Errorf("create retention bench tables: %w", err)
		}
		if _, err := db.ExecContext(ctx, `
			INSERT INTO scope_generations (generation_id, scope_id, status, superseded_at)
			SELECT
				'gen-' || s || '-' || g,
				'scope-' || s,
				'superseded',
				now() - ((($1 * $2) - ((s - 1) * $2 + g)) * interval '1 minute')
			FROM generate_series(1, $1) AS s
			CROSS JOIN generate_series(1, $2) AS g`,
			numScopes, gensPerScope,
		); err != nil {
			return fmt.Errorf("seed scope_generations: %w", err)
		}
		if _, err := db.ExecContext(ctx, `
			INSERT INTO fact_records (fact_id, scope_id, generation_id, payload)
			SELECT
				'f-' || s || '-' || g || '-' || f,
				'scope-' || s,
				'gen-' || s || '-' || g,
				jsonb_build_object('repo', 'repo-' || s, 'idx', f)
			FROM generate_series(1, $1) AS s
			CROSS JOIN generate_series(1, $2) AS g
			CROSS JOIN generate_series(1, $3) AS f`,
			numScopes, gensPerScope, factsPerGen,
		); err != nil {
			return fmt.Errorf("seed fact_records: %w", err)
		}
		if _, err := db.ExecContext(ctx, `ANALYZE scope_generations; ANALYZE fact_records;`); err != nil {
			return fmt.Errorf("analyze bench tables: %w", err)
		}
		return nil
	})
	schemaDB.SetMaxOpenConns(8)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var schemaName string
	require.NoError(t, schemaDB.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schemaName))

	// Capture top-level EXPLAIN (ANALYZE, BUFFERS) on one batch row-count query against the seeded schema.
	explainRows, err := schemaDB.QueryContext(ctx, `
		EXPLAIN (ANALYZE, BUFFERS)
		SELECT count(*)
		FROM fact_records f
		JOIN unnest(
			ARRAY['scope-1','scope-1','scope-1','scope-1','scope-1']::text[],
			ARRAY['gen-1-1','gen-1-2','gen-1-3','gen-1-4','gen-1-5']::text[]
		) AS target(scope_id, generation_id)
		  ON f.scope_id = target.scope_id AND f.generation_id = target.generation_id`)
	require.NoError(t, err)
	var explainLines []string
	seenBuffers := false
	for explainRows.Next() {
		var line string
		require.NoError(t, explainRows.Scan(&line))
		trimmed := strings.TrimSpace(line)
		if !seenBuffers && strings.HasPrefix(trimmed, "Buffers:") {
			explainLines = append(explainLines, trimmed)
			seenBuffers = true
		} else if strings.HasPrefix(trimmed, "Execution Time:") {
			explainLines = append(explainLines, trimmed)
		}
	}
	require.NoError(t, explainRows.Err())
	_ = explainRows.Close()

	_, err = schemaDB.ExecContext(ctx, `SELECT pg_stat_force_next_flush()`)
	require.NoError(t, err)
	baseHits, baseReads, baseIdxScans := querySchemaTableIOStats(t, ctx, statsDB, schemaName)

	var (
		active        atomic.Int32
		maxConcurrent atomic.Int32
		overlapPasses atomic.Int32
		passes        atomic.Int32
		gensPruned    atomic.Int64
		factsPruned   atomic.Int64
		startsMu      sync.Mutex
		passStarts    []time.Time
		logMu         sync.Mutex
		logBuf        bytes.Buffer
	)
	logger := slog.New(slog.NewTextHandler(&lockedWriter{mu: &logMu, w: &logBuf}, &slog.HandlerOptions{Level: slog.LevelInfo}))

	var leaseMgr retention.PartitionLeaseManager
	if useLease {
		leaseMgr = postgres.NewSharedIntentStore(postgres.SQLDB{DB: schemaDB})
	}
	newRunner := func(owner string) *retention.Runner {
		return &retention.Runner{
			Pruner: &liveSQLRetentionPruner{
				db:            schemaDB,
				batchSize:     batchSize,
				active:        &active,
				maxConcurrent: &maxConcurrent,
				overlapPasses: &overlapPasses,
				passes:        &passes,
				gensPruned:    &gensPruned,
				factsPruned:   &factsPruned,
				mu:            &startsMu,
				passStarts:    &passStarts,
			},
			LeaseManager: leaseMgr,
			Config: retention.Config{
				PollInterval:  pollInterval,
				BatchCooldown: batchCooldown,
				LeaseOwner:    owner,
				LeaseTTL:      5 * time.Minute,
			},
			Logger: logger,
		}
	}

	runnerA := newRunner("bench-general:1")
	runnerB := newRunner("bench-vulnerability:2")

	winCtx, winCancel := context.WithTimeout(ctx, window)
	defer winCancel()

	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, r := range []*retention.Runner{runnerA, runnerB} {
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

	require.NoError(t, schemaDB.Close())
	afterHits, afterReads, afterIdxScans := querySchemaTableIOStats(t, ctx, statsDB, schemaName)

	var avgGap time.Duration
	if len(passStarts) >= 2 {
		avgGap = passStarts[len(passStarts)-1].Sub(passStarts[0]) / time.Duration(len(passStarts)-1)
	}
	logMu.Lock()
	skips := strings.Count(logBuf.String(), "generation retention partition lease held by another owner")
	logMu.Unlock()

	return liveRetentionBenchResult{
		maxConcurrent:     maxConcurrent.Load(),
		overlapPasses:     overlapPasses.Load(),
		passesCompleted:   passes.Load(),
		generationsPruned: gensPruned.Load(),
		factRowsPruned:    factsPruned.Load(),
		contentionSkips:   skips,
		avgInterBatch:     avgGap,
		sharedBlockHits:   afterHits - baseHits,
		sharedBlockReads:  afterReads - baseReads,
		idxScans:          afterIdxScans - baseIdxScans,
		explainSummary:    strings.Join(explainLines, " | "),
	}
}

func querySchemaTableIOStats(t *testing.T, ctx context.Context, db *sql.DB, schema string) (hits, reads, idxScans int64) {
	t.Helper()
	err := db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(io.heap_blks_hit + io.idx_blks_hit), 0),
			COALESCE(SUM(io.heap_blks_read + io.idx_blks_read), 0),
			COALESCE(SUM(st.idx_scan), 0)
		FROM pg_statio_user_tables io
		JOIN pg_stat_user_tables st
		  ON io.relid = st.relid
		WHERE io.schemaname = $1
		  AND io.relname IN ('scope_generations', 'fact_records')`,
		schema,
	).Scan(&hits, &reads, &idxScans)
	require.NoError(t, err)
	return hits, reads, idxScans
}

type lockedWriter struct {
	mu *sync.Mutex
	w  *bytes.Buffer
}

func (lw *lockedWriter) Write(p []byte) (int, error) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	return lw.w.Write(p)
}
