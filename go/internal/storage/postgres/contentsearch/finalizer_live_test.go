// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentsearch

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #9964 disposable PostgreSQL proof that the reducer content_search_index_finalize background loop publishes deferred substring indexes ready and converges without deadlock alongside EnsureContentSearchIndexes and a second replica
//eshu:readiness:env ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestMain discards the process-scoped bootstrap template databases that the
// live proofs clone. Without the proof DSN no template is built and this is a
// no-op.
func TestMain(m *testing.M) {
	code := m.Run()
	if errs := postgresproof.DiscardBootstrapTemplates(); len(errs) > 0 {
		for _, err := range errs {
			fmt.Fprintf(os.Stderr, "discard bootstrap template: %v\n", err)
		}
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

// TestFinalizerPublishesDeferredIndexesReadyLive is the #9964 proof: a
// deferred bootstrap (compose's db-migrate) leaves the substring indexes
// not_built, the queue drains, and the reducer finalizer, with nothing else
// running, publishes ready so guarded substring reads stop failing closed.
func TestFinalizerPublishesDeferredIndexesReadyLive(t *testing.T) {
	ctx, database := openFinalizerLiveDB(t)
	applyDeferredBootstrapAndSeed(t, ctx, database)

	f := NewFinalizer(postgres.SQLDB{DB: database}, Options{})
	first, err := f.Tick(ctx)
	if err != nil || first.Reason != ReasonDrainDebounce {
		t.Fatalf("first drained poll = %+v, %v; want debounce", first, err)
	}
	assertLiveState(t, database, "not_built")
	second, err := f.Tick(ctx)
	if err != nil || second.Outcome != OutcomeSuccess {
		t.Fatalf("second drained poll = %+v, %v; want success", second, err)
	}
	assertLiveReady(t, ctx, database)

	third, err := f.Tick(ctx)
	if err != nil || third.Reason != ReasonReady || third.Counted {
		t.Fatalf("poll after ready = %+v, %v; want uncounted ready", third, err)
	}
}

// TestFinalizerIgnoresTerminalNonSucceededWorkItemsLive is the #13218 proof:
// terminal fact_work_items rows that will never run again (failed,
// dead_letter, superseded) do not hold the content search index drain open.
// The queue holds the succeeded projector row plus one row in each terminal
// non-succeeded status, and two consecutive polls still debounce then build
// to ready. A negative control with one pending row stays at ReasonQueueOpen
// with no build.
func TestFinalizerIgnoresTerminalNonSucceededWorkItemsLive(t *testing.T) {
	ctx, database := openFinalizerLiveDB(t)
	applyDeferredBootstrapAndSeed(t, ctx, database)
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, payload, created_at, updated_at)
VALUES
 ('terminal-failed', 'scope-live', 'gen-live', 'reducer', 'source_local', 'succeeded', '{}'::jsonb, now(), now()),
 ('terminal-dead-letter', 'scope-live', 'gen-live', 'reducer', 'source_local', 'succeeded', '{}'::jsonb, now(), now()),
 ('terminal-superseded', 'scope-live', 'gen-live', 'reducer', 'source_local', 'succeeded', '{}'::jsonb, now(), now());
UPDATE fact_work_items SET status = 'failed' WHERE work_item_id = 'terminal-failed';
UPDATE fact_work_items SET status = 'dead_letter' WHERE work_item_id = 'terminal-dead-letter';
UPDATE fact_work_items SET status = 'superseded' WHERE work_item_id = 'terminal-superseded';
`); err != nil {
		t.Fatalf("seed terminal non-succeeded work items: %v", err)
	}

	f := NewFinalizer(postgres.SQLDB{DB: database}, Options{})
	first, err := f.Tick(ctx)
	if err != nil || first.Reason != ReasonDrainDebounce {
		t.Fatalf("first drained poll = %+v, %v; want debounce", first, err)
	}
	second, err := f.Tick(ctx)
	if err != nil || second.Outcome != OutcomeSuccess || second.Reason != ReasonBuilt {
		t.Fatalf("second drained poll = %+v, %v; want built success", second, err)
	}
	assertLiveReady(t, ctx, database)

	pendingCtx, pendingDB := openFinalizerLiveDB(t)
	applyDeferredBootstrapAndSeed(t, pendingCtx, pendingDB)
	if _, err := pendingDB.ExecContext(pendingCtx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, payload, created_at, updated_at)
VALUES ('pending-live', 'scope-live', 'gen-live', 'reducer', 'source_local', 'pending', '{}'::jsonb, now(), now());
`); err != nil {
		t.Fatalf("seed pending work item: %v", err)
	}
	pending := NewFinalizer(postgres.SQLDB{DB: pendingDB}, Options{})
	result, err := pending.Tick(pendingCtx)
	if err != nil || result.Reason != ReasonQueueOpen || result.Counted {
		t.Fatalf("pending poll = %+v, %v; want uncounted queue_open", result, err)
	}
	assertLiveState(t, pendingDB, "not_built")
}

// TestFinalizerConcurrentWithEnsureLive runs the non-waiting finalizer beside
// the waiting EnsureContentSearchIndexes (bootstrap-index's path) and a second
// finalizer replica: no deadlock, no error, one ready publication.
func TestFinalizerConcurrentWithEnsureLive(t *testing.T) {
	ctx, database := openFinalizerLiveDB(t)
	applyDeferredBootstrapAndSeed(t, ctx, database)
	if _, err := database.ExecContext(ctx, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at)
SELECT 'repo-live', 'src/bulk-' || n || '.go', repeat(md5(n::text), 64), md5(n::text), 1, clock_timestamp()
FROM generate_series(1, 20000) AS n`); err != nil {
		t.Fatalf("seed bulk content: %v", err)
	}

	finalizers := []*Finalizer{
		NewFinalizer(postgres.SQLDB{DB: database}, Options{}),
		NewFinalizer(postgres.SQLDB{DB: database}, Options{}),
	}
	for _, f := range finalizers {
		if result, err := f.Tick(ctx); err != nil || result.Reason != ReasonDrainDebounce {
			t.Fatalf("priming poll = %+v, %v; want debounce", result, err)
		}
	}

	deadline, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]Result, len(finalizers))
	errs := make([]error, len(finalizers)+1)
	for i, f := range finalizers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i], errs[i] = f.Tick(deadline)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		errs[len(finalizers)] = postgres.EnsureContentSearchIndexes(deadline, postgres.SQLDB{DB: database})
	}()
	close(start)
	waited := make(chan struct{})
	go func() { wg.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-deadline.Done():
		t.Fatal("concurrent finalizers did not finish: deadlock or unbounded wait")
	}
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent participant %d error = %v", i, err)
		}
	}
	successes := 0
	for i, result := range results {
		switch {
		case result.Outcome == OutcomeSuccess:
			successes++
		case result.Outcome == OutcomeSkipped && (result.Reason == ReasonLockBusy || result.Reason == ReasonAlreadyReady):
		case !result.Counted && (result.Reason == ReasonReady || result.Reason == ReasonBuildingLive):
		default:
			t.Fatalf("finalizer %d result = %+v, want success, a lock_busy or already_ready skip, or a ready no-op", i, result)
		}
	}
	if successes > 1 {
		t.Fatalf("finalizer successes = %d, want at most one build publication", successes)
	}
	assertLiveReady(t, ctx, database)
	t.Logf("concurrent results: finalizers=%+v ensure_error=%v", results, errs[len(finalizers)])
}

// TestFinalizerTwoReplicasSingleBuildLive runs two concurrent Finalizer
// replicas without EnsureContentSearchIndexes so exactly one replica builds
// and publishes ready while the second skips without blocking or erroring.
func TestFinalizerTwoReplicasSingleBuildLive(t *testing.T) {
	ctx, database := openFinalizerLiveDB(t)
	applyDeferredBootstrapAndSeed(t, ctx, database)
	if _, err := database.ExecContext(ctx, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at)
SELECT 'repo-live', 'src/replica-' || n || '.go', repeat(md5(n::text), 64), md5(n::text), 1, clock_timestamp()
FROM generate_series(1, 5000) AS n`); err != nil {
		t.Fatalf("seed bulk content: %v", err)
	}

	finalizers := []*Finalizer{
		NewFinalizer(postgres.SQLDB{DB: database}, Options{}),
		NewFinalizer(postgres.SQLDB{DB: database}, Options{}),
	}
	for _, f := range finalizers {
		if result, err := f.Tick(ctx); err != nil || result.Reason != ReasonDrainDebounce {
			t.Fatalf("priming poll = %+v, %v; want debounce", result, err)
		}
	}

	deadline, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]Result, len(finalizers))
	errs := make([]error, len(finalizers))
	for i, f := range finalizers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i], errs[i] = f.Tick(deadline)
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("replica %d error = %v", i, err)
		}
	}
	successes := 0
	for i, result := range results {
		switch {
		case result.Outcome == OutcomeSuccess && result.Reason == ReasonBuilt:
			successes++
		case result.Outcome == OutcomeSkipped && (result.Reason == ReasonLockBusy || result.Reason == ReasonAlreadyReady):
		case !result.Counted && (result.Reason == ReasonReady || result.Reason == ReasonBuildingLive):
		default:
			t.Fatalf("replica %d result = %+v, want built or non-blocking skip/ready", i, result)
		}
	}
	if successes != 1 {
		t.Fatalf("replica build successes = %d, want exactly 1 (results=%+v)", successes, results)
	}
	assertLiveReady(t, ctx, database)
}

func openFinalizerLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	adminDSN := os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN")
	optIn := os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE")
	template := postgresproof.OpenBootstrapTemplate(
		t,
		adminDSN,
		optIn,
		5*time.Minute,
		postgresproof.FlavourPublicWithoutContentSearchIndexes,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrapWithOptions(ctx, postgres.SQLDB{DB: database}, postgres.BootstrapOptions{DeferContentSearchIndexes: true})
		},
	)
	return postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)
}

func applyDeferredBootstrapAndSeed(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	assertLiveState(t, database, "not_built")
	if _, err := database.ExecContext(ctx, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at)
VALUES ('repo-live', 'src/needle.go', repeat('x', 4000) || 'FinalizerNeedle', 'hash-needle', 1, clock_timestamp());
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ('scope-live', 'repository', 'git', 'scope-live', 'git', 'scope-live', now(), now(), 'active', 'gen-live', '{}'::jsonb);
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ('gen-live', 'scope-live', 'snapshot', now(), now(), 'active', now());
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, payload, created_at, updated_at)
VALUES ('projector-live', 'scope-live', 'gen-live', 'projector', 'source_local', 'succeeded', '{}'::jsonb, now(), now());
`); err != nil {
		t.Fatalf("seed content and drained queue: %v", err)
	}
}

func assertLiveState(t *testing.T, database *sql.DB, want string) {
	t.Helper()
	var got string
	if err := database.QueryRow("SELECT state FROM content_substring_index_state WHERE singleton").Scan(&got); err != nil {
		t.Fatalf("read content substring index state: %v", err)
	}
	if got != want {
		t.Fatalf("content substring index state = %q, want %q", got, want)
	}
}

func assertLiveReady(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	assertLiveState(t, database, "ready")
	var valid bool
	if err := database.QueryRowContext(ctx, "SELECT eshu_content_substring_indexes_valid()").Scan(&valid); err != nil || !valid {
		t.Fatalf("eshu_content_substring_indexes_valid() = %t, %v; want true", valid, err)
	}
	if _, err := database.ExecContext(ctx, "SELECT eshu_require_content_substring_indexes_ready()"); err != nil {
		t.Fatalf("eshu_require_content_substring_indexes_ready() error = %v, want nil", err)
	}
	var matches int
	if err := database.QueryRowContext(ctx, `
SELECT count(*) FROM content_files
WHERE eshu_require_content_substring_indexes_ready() AND content ILIKE '%finalizerneedle%'`).Scan(&matches); err != nil {
		t.Fatalf("guarded substring search: %v", err)
	}
	if matches != 1 {
		t.Fatalf("guarded substring matches = %d, want 1", matches)
	}
}
