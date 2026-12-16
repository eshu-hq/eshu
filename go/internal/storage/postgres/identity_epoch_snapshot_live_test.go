// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestIdentityEpochRepeatableReadSnapshotPreventsTearingAndUnstableRetriesLive
// proves #12035 on live PostgreSQL 18: under simultaneous aperiodic multi-scope
// generation commits spanning multiple 500-row keyset pages, both cached and
// uncached ListActiveContainerImageIdentityFacts runs execute inside one
// REPEATABLE READ READ ONLY snapshot, producing zero intra-load page tearing,
// zero identity_epoch_unstable errors, zero load retries, and zero passthroughs.
func TestIdentityEpochRepeatableReadSnapshotPreventsTearingAndUnstableRetriesLive(t *testing.T) {
	sqlDB, ctx := openIdentityEpochScopeGenProofDB(t)
	sqlDB.SetMaxOpenConns(16)

	const (
		scopeCount    = 20
		factsPerScope = 60 // 1,200 active identity rows = 3 keyset pages (500/page)
		totalWant     = scopeCount * factsPerScope
	)
	baseTime := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)

	seedScopeGen := func(tx *sql.Tx, scopeIdx, genNum int) error {
		scopeID := fmt.Sprintf("scope-rr-%02d", scopeIdx)
		genID := fmt.Sprintf("gen-rr-%02d-%04d", scopeIdx, genNum)
		if genNum == 0 {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
				 VALUES ($1, 'repository', 'oci_registry', $1, 'oci_registry', $1, $2, $2, 'active', $3)`,
				scopeID, baseTime, genID); err != nil {
				return err
			}
		} else {
			prevGen := fmt.Sprintf("gen-rr-%02d-%04d", scopeIdx, genNum-1)
			if _, err := tx.ExecContext(ctx,
				`UPDATE scope_generations SET status = 'superseded', superseded_at = now() WHERE scope_id = $1 AND generation_id = $2`,
				scopeID, prevGen); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
			 VALUES ($1, $2, 'scheduled', $3, now(), 'active', now())`,
			genID, scopeID, baseTime); err != nil {
			return err
		}
		if genNum > 0 {
			if _, err := tx.ExecContext(ctx,
				`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`,
				scopeID, genID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
			 SELECT $1 || '-' || lpad(i::text, 3, '0'), $2, $1, 'oci_registry.image_tag_observation', 'sk-' || $2 || '-' || i,
			        'oci_registry', 'src-' || $2 || '-' || i, $3::timestamptz + ((i * 100 + $4) * interval '1 millisecond'), now(), FALSE,
			        '{"registry":"example.com","repository":"repo","tag":"latest"}'::jsonb, fact_domain_family('oci_registry.image_tag_observation')
			 FROM generate_series(0, $5 - 1) AS i`,
			genID, scopeID, baseTime, scopeIdx, factsPerScope)
		return err
	}

	initTx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin initial seed: %v", err)
	}
	for s := range scopeCount {
		if err := seedScopeGen(initTx, s, 0); err != nil {
			_ = initTx.Rollback()
			t.Fatalf("seed scope %d: %v", s, err)
		}
	}
	if err := initTx.Commit(); err != nil {
		t.Fatalf("commit initial seed: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `ANALYZE ingestion_scopes, scope_generations, fact_records`); err != nil {
		t.Fatalf("analyze: %v", err)
	}

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("identity-rr-live"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	cache, err := NewIdentityEpochCache(inst, 0, WithHeartbeatInterval(30*time.Second))
	if err != nil {
		t.Fatalf("NewIdentityEpochCache: %v", err)
	}
	cachedStore := NewFactStoreWithIdentityCache(SQLDB{DB: sqlDB}, cache)
	uncachedStore := NewFactStore(SQLDB{DB: sqlDB})

	stopWriter := make(chan struct{})
	var writerCommits atomic.Int64
	var writerErr atomic.Value
	var writerWG sync.WaitGroup
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		gens := make([]int, scopeCount)
		for step := 0; ; step++ {
			select {
			case <-stopWriter:
				return
			default:
			}
			scopeIdx := (step * 7) % scopeCount
			gens[scopeIdx]++
			tx, txErr := sqlDB.BeginTx(ctx, nil)
			if txErr != nil {
				writerErr.Store(txErr)
				return
			}
			if flipErr := seedScopeGen(tx, scopeIdx, gens[scopeIdx]); flipErr != nil {
				_ = tx.Rollback()
				writerErr.Store(flipErr)
				return
			}
			if commitErr := tx.Commit(); commitErr != nil {
				writerErr.Store(commitErr)
				return
			}
			writerCommits.Add(1)
			time.Sleep(time.Duration(1+(step%4)) * time.Millisecond)
		}
	}()

	var readerWG sync.WaitGroup
	var totalReads atomic.Int64
	errCh := make(chan error, 64)
	deadline := time.Now().Add(15 * time.Second)
	for r := range 4 {
		readerWG.Add(1)
		go func(id int) {
			defer readerWG.Done()
			store := cachedStore
			if id%2 == 1 {
				store = uncachedStore
			}
			for iter := 0; iter < 8 || (writerCommits.Load() < 15 && time.Now().Before(deadline)); iter++ {
				if time.Now().After(deadline) {
					break
				}
				rows, loadErr := store.ListActiveContainerImageIdentityFacts(ctx)
				if loadErr != nil {
					errCh <- fmt.Errorf("reader %d iter %d: %w", id, iter, loadErr)
					return
				}
				if tearErr := assertUntornIdentitySnapshot(rows, scopeCount, factsPerScope, totalWant); tearErr != nil {
					errCh <- fmt.Errorf("reader %d iter %d: %w", id, iter, tearErr)
					return
				}
				totalReads.Add(1)
			}
		}(r)
	}
	readerWG.Wait()
	close(stopWriter)
	writerWG.Wait()
	close(errCh)

	if wErr := writerErr.Load(); wErr != nil {
		t.Fatalf("background generation writer failed: %v", wErr)
	}
	for rErr := range errCh {
		t.Fatalf("concurrent identity read failed: %v", rErr)
	}
	if commits := writerCommits.Load(); commits < 10 {
		t.Fatalf("writer commits = %d, want >= 10 concurrent flips during reads", commits)
	}

	reloadTotal := sumByAttribute(t, reader, "eshu_dp_identity_cache_reload_total", "")[""]
	retryTotal := sumByAttribute(t, reader, "eshu_dp_identity_cache_load_retry_total", "")[""]
	passthroughByReason := sumByAttribute(t, reader, "eshu_dp_identity_cache_passthrough_total", "reason")
	var passthroughTotal int64
	for _, n := range passthroughByReason {
		passthroughTotal += n
	}
	if reloadTotal < 1 {
		t.Fatalf("eshu_dp_identity_cache_reload_total = %d, want >= 1", reloadTotal)
	}
	if retryTotal != 0 {
		t.Fatalf("eshu_dp_identity_cache_load_retry_total = %d, want 0", retryTotal)
	}
	if passthroughTotal != 0 {
		t.Fatalf("eshu_dp_identity_cache_passthrough_total = %d (by reason: %v), want 0", passthroughTotal, passthroughByReason)
	}
	t.Logf("live RR snapshot concurrency proof: commits=%d untorn_reads=%d reload_total=%d load_retry_total=%d passthrough_total=%d",
		writerCommits.Load(), totalReads.Load(), reloadTotal, retryTotal, passthroughTotal)
}

func assertUntornIdentitySnapshot(rows []facts.Envelope, scopeCount, factsPerScope, totalWant int) error {
	if len(rows) != totalWant {
		return fmt.Errorf("torn total row count = %d, want %d", len(rows), totalWant)
	}
	perScopeGen := make(map[string]string, scopeCount)
	perScopeCount := make(map[string]int, scopeCount)
	for _, env := range rows {
		if prev, ok := perScopeGen[env.ScopeID]; ok && prev != env.GenerationID {
			return fmt.Errorf("torn scope %s: mixed generations %q and %q in one load", env.ScopeID, prev, env.GenerationID)
		}
		perScopeGen[env.ScopeID] = env.GenerationID
		perScopeCount[env.ScopeID]++
	}
	for s := range scopeCount {
		scopeID := fmt.Sprintf("scope-rr-%02d", s)
		if perScopeCount[scopeID] != factsPerScope {
			return fmt.Errorf("torn scope %s: got %d rows, want %d", scopeID, perScopeCount[scopeID], factsPerScope)
		}
	}
	return nil
}

type explainAnalyzeSummary struct {
	planningMS  float64
	executionMS float64
	actualRows  int64
	sharedHit   int64
	sharedRead  int64
}

func decodeExplainAnalyzeSummary(t *testing.T, raw []byte) explainAnalyzeSummary {
	t.Helper()
	var docs []struct {
		Plan          map[string]any `json:"Plan"`
		PlanningTime  float64        `json:"Planning Time"`
		ExecutionTime float64        `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode EXPLAIN (ANALYZE, BUFFERS): %v (%d docs)\n%s", err, len(docs), raw)
	}
	num := func(m map[string]any, k string) int64 {
		v, _ := m[k].(float64)
		return int64(v)
	}
	return explainAnalyzeSummary{
		planningMS:  docs[0].PlanningTime,
		executionMS: docs[0].ExecutionTime,
		actualRows:  num(docs[0].Plan, "Actual Rows"),
		sharedHit:   num(docs[0].Plan, "Shared Hit Blocks"),
		sharedRead:  num(docs[0].Plan, "Shared Read Blocks"),
	}
}

// TestIdentityPageQueryPlanUnderRepeatableReadLive proves on live PostgreSQL 18
// that executing listActiveContainerImageIdentityFactsQuery through a prepared
// statement under default plan_cache_mode = auto inside a REPEATABLE READ READ
// ONLY transaction (#12035) stays on custom plans past the 5-execution
// generic-plan threshold (generic_plans == 0 && custom_plans >= 6) and that
// EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) preserves the ordered Index Scan on
// fact_records_identity_epoch_idx_v2 with a hashed SubPlan active-generation
// filter and keyset Index Cond on a mid-load page (no Sort, no Seq Scan).
func TestIdentityPageQueryPlanUnderRepeatableReadLive(t *testing.T) {
	sqlDB, ctx := openIdentityEpochScopeGenProofDB(t)
	exec := func(q string) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatalf("exec %.80q: %v", q, err)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
	      SELECT 'scope-'||n, 'src', 'oci_registry', 'key-'||n, 'col', 'p'||n, now(), now(), 'active', 'gen-'||n||'-a' FROM generate_series(1,150) n`)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
	      SELECT 'gen-'||n||'-'||g, 'scope-'||n, 'sched', now(), now(), CASE g WHEN 'a' THEN 'active' ELSE 'superseded' END
	      FROM generate_series(1,150) n, (VALUES ('a'),('s')) gs(g)`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
	      SELECT 'f-'||n||'-'||g||'-'||i, 'scope-'||n, 'gen-'||n||'-'||g, 'oci_registry.image_tag_observation',
	             'k'||n||'-'||g||'-'||i, 'oci_registry', 'sk'||i, now() - (random() * interval '30 days'), now(), '{}'::jsonb, fact_domain_family('oci_registry.image_tag_observation')
	      FROM generate_series(1,150) n, (VALUES ('a',500),('s',400)) gs(g,cnt), LATERAL generate_series(1,gs.cnt) i`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
	      SELECT 'b-'||n||'-'||i, 'scope-'||n, 'gen-'||n||'-a', 'file', 'b'||n||'-'||i, 'git', 'bk'||i, now(), now(), '{}'::jsonb, fact_domain_family('file')
	      FROM generate_series(1,150) n, generate_series(1,800) i`)
	exec(`ANALYZE ingestion_scopes, scope_generations, fact_records`)

	var cursorObservedAt time.Time
	var cursorFactID string
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT observed_at, fact_id FROM fact_records
		  WHERE fact_kind = 'oci_registry.image_tag_observation' AND generation_id LIKE '%-a'
		  ORDER BY observed_at, fact_id OFFSET 30000 LIMIT 1`).Scan(&cursorObservedAt, &cursorFactID); err != nil {
		t.Fatalf("pick mid-load cursor: %v", err)
	}

	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated connection: %v", err)
	}
	defer func() { _ = conn.Close() }()

	var mode string
	if err := conn.QueryRowContext(ctx, `SHOW plan_cache_mode`).Scan(&mode); err != nil || mode != "auto" {
		t.Fatalf("plan_cache_mode = %q (err %v), want auto", mode, err)
	}
	const statement = "identity_page_rr_auto_probe"
	if _, err := conn.ExecContext(ctx, "PREPARE "+statement+"(timestamptz, text, int) AS "+
		listActiveContainerImageIdentityFactsQuery); err != nil {
		t.Fatalf("prepare page query: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "DEALLOCATE "+statement) }()

	tx, err := conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		t.Fatalf("begin repeatable-read read-only tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	var isolation, readOnly string
	if err := tx.QueryRowContext(ctx, `SHOW transaction_isolation`).Scan(&isolation); err != nil || isolation != "repeatable read" {
		t.Fatalf("transaction_isolation = %q (err %v), want repeatable read", isolation, err)
	}
	if err := tx.QueryRowContext(ctx, `SHOW transaction_read_only`).Scan(&readOnly); err != nil || readOnly != "on" {
		t.Fatalf("transaction_read_only = %q (err %v), want on", readOnly, err)
	}

	cursorLiteral, factLiteral := "NULL", "''"
	pages, rowsSeen := 0, 0
	for {
		pages++
		if pages > 1000 {
			t.Fatalf("RR keyset walk did not finish after %d pages", pages)
		}
		rows, execErr := tx.QueryContext(ctx, fmt.Sprintf("EXECUTE %s(%s, %s, %d)",
			statement, cursorLiteral, factLiteral, listFactsByKindPageSize))
		if execErr != nil {
			t.Fatalf("execute RR page %d: %v", pages, execErr)
		}
		n := 0
		for rows.Next() {
			var factID string
			var observedAt time.Time
			dest := make([]any, 16)
			for i := range dest {
				dest[i] = new(any)
			}
			dest[0], dest[13] = &factID, &observedAt
			if scanErr := rows.Scan(dest...); scanErr != nil {
				_ = rows.Close()
				t.Fatalf("scan RR page %d: %v", pages, scanErr)
			}
			cursorLiteral = "'" + observedAt.UTC().Format(time.RFC3339Nano) + "'"
			factLiteral = "'" + strings.ReplaceAll(factID, "'", "''") + "'"
			n++
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			t.Fatalf("read RR page %d: %v", pages, rowsErr)
		}
		_ = rows.Close()
		rowsSeen += n
		if n < listFactsByKindPageSize {
			break
		}
	}

	var genericPlans, customPlans int
	if err := tx.QueryRowContext(ctx,
		`SELECT generic_plans, custom_plans FROM pg_prepared_statements WHERE name = $1`, statement,
	).Scan(&genericPlans, &customPlans); err != nil {
		t.Fatalf("read pg_prepared_statements inside RR tx: %v", err)
	}
	t.Logf("RR auto-plan-cache proof: pages=%d rows=%d generic_plans=%d custom_plans=%d",
		pages, rowsSeen, genericPlans, customPlans)
	if genericPlans != 0 || customPlans < 6 {
		t.Fatalf("pg_prepared_statements under REPEATABLE READ: generic_plans=%d custom_plans=%d, want generic_plans=0 and custom_plans>=6",
			genericPlans, customPlans)
	}
	if rowsSeen != 75000 {
		t.Fatalf("RR full keyset walk rows = %d, want 75000", rowsSeen)
	}

	for _, tc := range []struct {
		name       string
		cursor     any
		factID     string
		wantKeyset bool
	}{
		{name: "first page (REPEATABLE READ)", cursor: nil, factID: "", wantKeyset: false},
		{name: "mid-load page (REPEATABLE READ)", cursor: cursorObservedAt.UTC(), factID: cursorFactID, wantKeyset: true},
	} {
		var raw []byte
		if err := tx.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) `+listActiveContainerImageIdentityFactsQuery,
			tc.cursor, tc.factID, listFactsByKindPageSize).Scan(&raw); err != nil {
			t.Fatalf("explain analyze %s: %v", tc.name, err)
		}
		plan := decodeIdentityPagePlan(t, raw)
		assertIdentityPageShape(t, tc.name, tc.wantKeyset, plan)
		summary := decodeExplainAnalyzeSummary(t, raw)
		if summary.actualRows != listFactsByKindPageSize {
			t.Fatalf("%s actual rows = %d, want %d", tc.name, summary.actualRows, listFactsByKindPageSize)
		}
		t.Logf("%s EXPLAIN (ANALYZE, BUFFERS): planning_ms=%.3f execution_ms=%.3f actual_rows=%d shared_hit=%d shared_read=%d index_cond=%q",
			tc.name, summary.planningMS, summary.executionMS, summary.actualRows, summary.sharedHit, summary.sharedRead, plan.identityIndexCond)
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("commit repeatable-read explain tx: %v", err)
	}
}
