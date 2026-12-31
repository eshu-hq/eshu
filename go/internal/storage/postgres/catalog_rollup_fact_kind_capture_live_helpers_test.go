// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openAdvisoryRollupCaptureLiveDB(t *testing.T, prefix string) (context.Context, *sql.DB, time.Time) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN or ESHU_POSTGRES_TEST_DSN to run #12104 advisory rollup dirty-capture live proofs")
	}
	database := postgresproof.OpenIsolatedSchema(t, dsn, prefix, func(ctx context.Context, db *sql.DB) error {
		return ApplyBootstrap(ctx, SQLDB{DB: db})
	})
	database.SetMaxOpenConns(24)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := database.ExecContext(ctx, `INSERT INTO package_manifest_consumption_key_backfill_markers (marker_name, completed_at) VALUES ($1, $2)`,
		supplyimpact.PackageManifestConsumptionKeyBackfillMarker, now); err != nil {
		t.Fatalf("seed package manifest marker: %v", err)
	}
	return ctx, database, now
}

func commitAndAckScopeGeneration(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	now time.Time,
	scopeID string,
	scopeKind scope.ScopeKind,
	sourceSystem string,
	generationID string,
	envelopes []facts.Envelope,
) {
	t.Helper()

	ing := NewIngestionStore(SQLDB{DB: db})
	ing.SkipRelationshipBackfill = true
	ing.Now = func() time.Time { return now }

	sc := scope.IngestionScope{
		ScopeID:       scopeID,
		ScopeKind:     scopeKind,
		SourceSystem:  sourceSystem,
		CollectorKind: scope.CollectorKind("component_extension"),
		PartitionKey:  scopeID,
	}
	gen := scope.ScopeGeneration{
		GenerationID: generationID,
		ScopeID:      scopeID,
		TriggerKind:  scope.TriggerKindSnapshot,
		ObservedAt:   now,
		IngestedAt:   now,
		Status:       scope.GenerationStatusPending,
	}
	ch := make(chan facts.Envelope, len(envelopes))
	for _, env := range envelopes {
		ch <- env
	}
	close(ch)
	if err := ing.CommitScopeGeneration(ctx, sc, gen, ch); err != nil {
		t.Fatalf("CommitScopeGeneration(%s, %s): %v", scopeID, generationID, err)
	}

	queue := projectorqueue.NewProjectorQueue(SQLDB{DB: db}, "proof-projector-1", time.Minute)
	queue.Now = func() time.Time { return now }
	work, ok, err := queue.Claim(ctx)
	if err != nil {
		t.Fatalf("projectorqueue.ProjectorQueue.Claim(%s, %s): %v", scopeID, generationID, err)
	}
	if !ok {
		t.Fatalf("projectorqueue.ProjectorQueue.Claim(%s, %s): no work claimed", scopeID, generationID)
	}
	if work.Scope.ScopeID != scopeID || work.Generation.GenerationID != generationID {
		t.Fatalf("projectorqueue.ProjectorQueue.Claim returned (%s, %s), want (%s, %s)",
			work.Scope.ScopeID, work.Generation.GenerationID, scopeID, generationID)
	}
	if err := queue.Ack(ctx, work, runtime.Result{}); err != nil {
		t.Fatalf("projectorqueue.ProjectorQueue.Ack(%s, %s): %v", scopeID, generationID, err)
	}
}

func makeAdvisoryEnvelope(
	now time.Time,
	scopeID, generationID, factID, factKind, sourceSystem string,
	payload map[string]any,
) facts.Envelope {
	return facts.Envelope{
		FactID:           factID,
		ScopeID:          scopeID,
		GenerationID:     generationID,
		FactKind:         factKind,
		StableFactKey:    factID,
		SchemaVersion:    "1.0.0",
		CollectorKind:    "component_extension",
		SourceConfidence: facts.SourceConfidenceObserved,
		ObservedAt:       now,
		Payload:          payload,
		SourceRef: facts.Ref{
			SourceSystem: sourceSystem,
			ScopeID:      scopeID,
			GenerationID: generationID,
			FactKey:      factID,
		},
	}
}

type rollupRowSnapshot struct {
	Found      bool
	CVSSScore  float64
	PackageIDs []string
	Ecosystems []string
	KEV        bool
}

func readRollupRow(t *testing.T, ctx context.Context, db *sql.DB, advisoryKey string) rollupRowSnapshot {
	t.Helper()
	var (
		cvss float64
		pkgs array.StringArray
		ecos array.StringArray
		kev  bool
	)
	err := db.QueryRowContext(ctx, `
		SELECT cvss_score, package_ids, ecosystems, kev
		FROM advisory_catalog_rollup
		WHERE advisory_key = $1
	`, advisoryKey).Scan(&cvss, &pkgs, &ecos, &kev)
	if errors.Is(err, sql.ErrNoRows) {
		return rollupRowSnapshot{Found: false}
	}
	if err != nil {
		t.Fatalf("query advisory_catalog_rollup(%s): %v", advisoryKey, err)
	}
	return rollupRowSnapshot{
		Found:      true,
		CVSSScore:  cvss,
		PackageIDs: []string(pkgs),
		Ecosystems: []string(ecos),
		KEV:        kev,
	}
}

func seedAdvisoryCaptureScaleCorpus(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()
	seedStmts := []string{
		`INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		SELECT
			'repo://scale/r-' || g, 'repository', 'git', 'repo://scale/r-' || g, 'git', 'repo://scale/r-' || g,
			$1, $1, 'active', 'gen:scale-r-' || g || '-1'
		FROM generate_series(1, 200) AS g`,
		`INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		SELECT
			'gen:scale-r-' || g || '-1', 'repo://scale/r-' || g, 'snapshot', $1, $1, 'active', $1
		FROM generate_series(1, 200) AS g`,
		`INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT
			'repo-f-' || s || '-' || f,
			'repo://scale/r-' || s,
			'gen:scale-r-' || s || '-1',
			CASE WHEN f % 2 = 0 THEN 'file' ELSE 'content' END,
			fact_domain_family(CASE WHEN f % 2 = 0 THEN 'file' ELSE 'content' END),
			'repo-f-' || s || '-' || f,
			'git',
			'repo-f-' || s || '-' || f,
			$1, $1, FALSE,
			jsonb_build_object('relative_path', 'pkg/file_' || f || '.go')
		FROM generate_series(1, 200) AS s
		CROSS JOIN generate_series(1, 200) AS f`,
		`INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		SELECT
			'vuln-intel://scale/v-' || g, 'vulnerability_intelligence', 'vulnerability_intelligence',
			'vuln-intel://scale/v-' || g, 'vulnerability_intelligence', 'vuln-intel://scale/v-' || g,
			$1, $1, 'active', 'gen:scale-v-' || g || '-1'
		FROM generate_series(1, 10) AS g`,
		`INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		SELECT
			'gen:scale-v-' || g || '-1', 'vuln-intel://scale/v-' || g, 'snapshot', $1, $1, 'active', $1
		FROM generate_series(1, 10) AS g`,
		`INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT
			'vuln-cve-' || s || '-' || f,
			'vuln-intel://scale/v-' || s,
			'gen:scale-v-' || s || '-1',
			'vulnerability.cve',
			fact_domain_family('vulnerability.cve'),
			'vuln-cve-' || s || '-' || f,
			'vulnerability_intelligence',
			'vuln-cve-' || s || '-' || f,
			$1, $1, FALSE,
			jsonb_build_object('cve_id', 'CVE-2026-' || lpad(((s-1)*500 + f)::text, 5, '0'), 'source', 'nvd', 'cvss_score', 7.5, 'severity_label', 'HIGH')
		FROM generate_series(1, 10) AS s
		CROSS JOIN generate_series(1, 500) AS f`,
		`INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT
			'vuln-pkg-' || s || '-' || f,
			'vuln-intel://scale/v-' || s,
			'gen:scale-v-' || s || '-1',
			'vulnerability.affected_package',
			fact_domain_family('vulnerability.affected_package'),
			'vuln-pkg-' || s || '-' || f,
			'vulnerability_intelligence',
			'vuln-pkg-' || s || '-' || f,
			$1, $1, FALSE,
			jsonb_build_object('cve_id', 'CVE-2026-' || lpad(((s-1)*500 + f)::text, 5, '0'), 'source', 'nvd', 'ecosystem', 'npm', 'package_id', 'pkg:npm/lib-' || f)
		FROM generate_series(1, 10) AS s
		CROSS JOIN generate_series(1, 500) AS f`,
		`INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT
			'vuln-kev-' || s || '-' || f,
			'vuln-intel://scale/v-' || s,
			'gen:scale-v-' || s || '-1',
			'vulnerability.known_exploited',
			fact_domain_family('vulnerability.known_exploited'),
			'vuln-kev-' || s || '-' || f,
			'vulnerability_intelligence',
			'vuln-kev-' || s || '-' || f,
			$1, $1, FALSE,
			jsonb_build_object('cve_id', 'CVE-2026-' || lpad(((s-1)*500 + f)::text, 5, '0'), 'source', 'cisa')
		FROM generate_series(1, 10) AS s
		CROSS JOIN generate_series(1, 50) AS f`,
	}
	for i, stmt := range seedStmts {
		if _, err := db.ExecContext(ctx, stmt, now); err != nil {
			t.Fatalf("seed production-shaped corpus stmt %d: %v", i, err)
		}
	}
}

func explainCaptureProbe(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	label, planCacheMode, query string,
	args ...any,
) string {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn for EXPLAIN (%s): %v", label, err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+planCacheMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s (%s): %v", planCacheMode, label, err)
	}
	const stmtName = "adv_cap_probe"
	_, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName)
	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" AS "+query); err != nil {
		t.Fatalf("PREPARE (%s): %v\nSQL:\n%s", label, err, query)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

	literals := make([]string, len(args))
	for i, arg := range args {
		literals[i] = fmt.Sprintf("'%s'", strings.ReplaceAll(fmt.Sprint(arg), "'", "''"))
	}
	execSQL := fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s(%s)", stmtName, strings.Join(literals, ", "))
	rows, err := conn.QueryContext(ctx, execSQL)
	if err != nil {
		t.Fatalf("EXPLAIN (%s): %v", label, err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN (%s): %v", label, err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN (%s): %v", label, err)
	}
	plan := strings.Join(lines, "\n")
	t.Logf("=== EXPLAIN %s (%s) ===\n%s", label, planCacheMode, plan)
	return plan
}

func runAdvisoryCaptureConcurrentAckBench(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	now time.Time,
	workerCount, scopeCount int,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
		INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		SELECT
			'gen:scale-r-' || g || '-2', 'repo://scale/r-' || g, 'snapshot', $1, $1, 'pending'
		FROM generate_series(1, $2) AS g
	`, now.Add(time.Minute), scopeCount); err != nil {
		t.Fatalf("seed %d pending scope_generations: %v", scopeCount, err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_work_items
			(work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, visible_at, payload, created_at, updated_at)
		SELECT
			'projector_repo://scale/r-' || g || '_gen:scale-r-' || g || '-2',
			'repo://scale/r-' || g,
			'gen:scale-r-' || g || '-2',
			'projector', 'source_local', 'pending', 0, $1, '{}'::jsonb, $1, $1
		FROM generate_series(1, $2) AS g
	`, now.Add(time.Minute), scopeCount); err != nil {
		t.Fatalf("seed %d pending projector work items: %v", scopeCount, err)
	}

	var (
		ackedTotal    atomic.Int64
		deferredTotal atomic.Int64
		latMu         sync.Mutex
		latencies     = make([]time.Duration, 0, scopeCount)
		errCh         = make(chan error, workerCount)
		wg            sync.WaitGroup
	)
	startWall := time.Now()
	for w := 0; w < workerCount; w++ {
		workerID := fmt.Sprintf("bench-projector-%d", w)
		wg.Add(1)
		go func() {
			defer wg.Done()
			q := projectorqueue.NewProjectorQueue(SQLDB{DB: db}, workerID, time.Minute)
			q.Now = func() time.Time { return now.Add(2 * time.Minute) }
			for {
				work, ok, err := q.Claim(ctx)
				if err != nil {
					errCh <- fmt.Errorf("%s Claim: %w", workerID, err)
					return
				}
				if !ok {
					return
				}
				ackStart := time.Now()
				ackErr := q.Ack(ctx, work, runtime.Result{})
				ackDur := time.Since(ackStart)
				if errors.Is(ackErr, failure.ErrWorkAckDeferred) {
					deferredTotal.Add(1)
					errCh <- fmt.Errorf("%s Ack deferred (unexpected lock wait): %w", workerID, ackErr)
					return
				}
				if ackErr != nil {
					errCh <- fmt.Errorf("%s Ack(%s, %s): %w", workerID, work.Scope.ScopeID, work.Generation.GenerationID, ackErr)
					return
				}
				ackedTotal.Add(1)
				latMu.Lock()
				latencies = append(latencies, ackDur)
				latMu.Unlock()
			}
		}()
	}
	wg.Wait()
	wall := time.Since(startWall)
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent projector worker error: %v", err)
	}
	if got := ackedTotal.Load(); got != int64(scopeCount) {
		t.Fatalf("ackedTotal = %d, want %d", got, scopeCount)
	}
	if got := deferredTotal.Load(); got != 0 {
		t.Fatalf("deferredTotal = %d, want 0 (zero lock wait)", got)
	}

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p50 := latencies[len(latencies)/2]
	p95 := latencies[(len(latencies)*95)/100]
	p99 := latencies[(len(latencies)*99)/100]
	metricsJSON, _ := json.Marshal(map[string]any{
		"workers":           workerCount,
		"acks":              scopeCount,
		"wall_ms":           float64(wall.Microseconds()) / 1000.0,
		"throughput_acks_s": float64(scopeCount) / wall.Seconds(),
		"ack_p50_ms":        float64(p50.Microseconds()) / 1000.0,
		"ack_p95_ms":        float64(p95.Microseconds()) / 1000.0,
		"ack_p99_ms":        float64(p99.Microseconds()) / 1000.0,
		"deferred_locks":    deferredTotal.Load(),
	})
	t.Logf("ACK_THROUGHPUT_METRICS %s", string(metricsJSON))
}

func assertAdvisoryCaptureFunctionHardening(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, fn := range []struct {
		name       string
		wantSecDef bool
	}{
		{name: "advisory_catalog_capture_scope_change", wantSecDef: true},
		{name: "advisory_catalog_capture_generation_change", wantSecDef: true},
		{name: "advisory_catalog_scope_has_rollup_keys", wantSecDef: false},
		{name: "advisory_catalog_generation_has_facts", wantSecDef: false},
	} {
		var (
			secdef     bool
			configText string
			pubExec    bool
		)
		if err := db.QueryRowContext(ctx, `
			SELECT p.prosecdef,
			       COALESCE(array_to_string(p.proconfig, ','), ''),
			       has_function_privilege('public', p.oid, 'EXECUTE')
			FROM pg_proc AS p
			JOIN pg_namespace AS n ON n.oid = p.pronamespace
			WHERE n.nspname = current_schema()
			  AND p.proname = $1
		`, fn.name).Scan(&secdef, &configText, &pubExec); err != nil {
			t.Fatalf("inspect pg_proc(%s): %v", fn.name, err)
		}
		if secdef != fn.wantSecDef {
			t.Fatalf("%s prosecdef = %v, want %v", fn.name, secdef, fn.wantSecDef)
		}
		if !strings.Contains(configText, "search_path=") {
			t.Fatalf("%s proconfig = %q, want pinned search_path", fn.name, configText)
		}
		if pubExec {
			t.Fatalf("%s still grants EXECUTE to PUBLIC", fn.name)
		}
	}
}
