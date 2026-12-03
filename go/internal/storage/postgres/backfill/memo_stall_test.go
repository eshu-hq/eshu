// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	lockstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
)

// TestLatestGenerationCTEDistinctOnSubqueryBeforeScopesJoin pins #11918 fix 1:
// LatestGenerationCTE must collapse scope_generations with DISTINCT ON inside
// a subquery BEFORE LEFT JOIN ingestion_scopes so Postgres does not sort every
// wide ingestion_scopes row (TOAST quicksort) to satisfy Merge Left Join.
func TestLatestGenerationCTEDistinctOnSubqueryBeforeScopesJoin(t *testing.T) {
	t.Parallel()

	subqueryIdx := strings.Index(LatestGenerationCTE, "SELECT DISTINCT ON (generation.scope_id)")
	closeSubqueryIdx := strings.Index(LatestGenerationCTE, ") AS latest_gen")
	joinIdx := strings.Index(LatestGenerationCTE, "LEFT JOIN ingestion_scopes AS scope")
	if subqueryIdx < 0 || closeSubqueryIdx < 0 || joinIdx < 0 {
		t.Fatalf("LatestGenerationCTE missing DISTINCT ON subquery before LEFT JOIN ingestion_scopes:\n%s", LatestGenerationCTE)
	}
	if subqueryIdx >= closeSubqueryIdx || closeSubqueryIdx >= joinIdx {
		t.Fatalf("LatestGenerationCTE must close DISTINCT ON subquery before LEFT JOIN ingestion_scopes:\n%s", LatestGenerationCTE)
	}
}

// TestActiveRepositoryGenerationsQueryPushesScopeKindFilterIntoCTE pins #11918
// fix 2 + #11986 LATERAL rewrite: latest_generations must drive from
// ingestion_scopes filtered by scope_kind with a single-row LATERAL lookup and
// no redundant outer LEFT JOIN on ingestion_scopes.
func TestActiveRepositoryGenerationsQueryPushesScopeKindFilterIntoCTE(t *testing.T) {
	t.Parallel()

	if got := strings.Count(ActiveRepositoryGenerationsQuery, "FROM ingestion_scopes AS scope"); got != 1 {
		t.Fatalf("ActiveRepositoryGenerationsQuery has %d FROM ingestion_scopes clauses, want 1 (inside latest_generations):\n%s",
			got, ActiveRepositoryGenerationsQuery)
	}
	if strings.Contains(ActiveRepositoryGenerationsQuery, "LEFT JOIN ingestion_scopes") {
		t.Fatalf("ActiveRepositoryGenerationsQuery must not have a redundant LEFT JOIN ingestion_scopes:\n%s",
			ActiveRepositoryGenerationsQuery)
	}
	if !strings.Contains(ActiveRepositoryGenerationsQuery, "JOIN LATERAL (") {
		t.Fatalf("ActiveRepositoryGenerationsQuery must resolve fallback generation via JOIN LATERAL:\n%s",
			ActiveRepositoryGenerationsQuery)
	}
	selectIdx := strings.Index(ActiveRepositoryGenerationsQuery, "SELECT DISTINCT ON (repo_id)")
	filterIdx := strings.Index(ActiveRepositoryGenerationsQuery, "scope.scope_kind NOT IN (")
	if selectIdx < 0 || filterIdx < 0 || filterIdx > selectIdx {
		t.Fatalf("ActiveRepositoryGenerationsQuery must filter scope_kind inside latest_generations before outer SELECT:\n%s",
			ActiveRepositoryGenerationsQuery)
	}
}

// TestListArgoCDBearingPartitionsQueryBoundsScopeAndUsesLateralLimit1 pins
// #11918 fix 3: ListArgoCDBearingPartitionsQuery must bound latest_generations
// to $1::text[] and probe fact_records through short-circuiting EXISTS +
// CROSS JOIN LATERAL (... LIMIT 1) per fact_kind so fact_records_scope_generation_idx
// keeps (scope_id, generation_id, fact_kind) in Index Cond under generic plans.
func TestListArgoCDBearingPartitionsQueryBoundsScopeAndUsesLateralLimit1(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"WHERE generation.scope_id = ANY($1::text[])",
		"AND EXISTS (",
		"unnest(ARRAY['content', 'file', 'gcp_cloud_relationship']::text[]) AS kinds(fact_kind)",
		"CROSS JOIN LATERAL (",
		"fact.fact_kind = kinds.fact_kind",
		"LIMIT 1",
	} {
		if !strings.Contains(ListArgoCDBearingPartitionsQuery, want) {
			t.Fatalf("ListArgoCDBearingPartitionsQuery missing %q:\n%s", want, ListArgoCDBearingPartitionsQuery)
		}
	}
}

type preLockProbeStubDB struct {
	mu                sync.Mutex
	preGen            string
	preStatus         string
	txGen             string
	txStatus          string
	argoCDBearing     bool
	argoCDProbeDelay  time.Duration
	baseArgoCDProbes  int
	txArgoCDProbes    int
	memoUpsertExecs   int
	events            []string
	onBaseArgoCDProbe func()
}

func (d *preLockProbeStubDB) record(event string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, event)
}

func (d *preLockProbeStubDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch query {
	case ActiveScopeGenerationStateQuery:
		d.record("base:gen_state")
		d.mu.Lock()
		gen, status := d.preGen, d.preStatus
		d.mu.Unlock()
		if gen == "" {
			return &queueFakeRows{}, nil
		}
		return &queueFakeRows{rows: [][]any{{gen, status}}}, nil
	case LookupArgoCDManifestScopeIndexQuery:
		d.record("base:argocd_probe")
		if d.argoCDProbeDelay > 0 {
			time.Sleep(d.argoCDProbeDelay)
		}
		d.mu.Lock()
		d.baseArgoCDProbes++
		bearing := d.argoCDBearing
		hook := d.onBaseArgoCDProbe
		d.mu.Unlock()
		if hook != nil {
			hook()
		}
		return &queueFakeRows{rows: [][]any{{"scope-1", "gen-1", true, bearing}}}, nil
	case ListArgoCDBearingPartitionsQuery:
		d.record("base:argocd_probe")
		if d.argoCDProbeDelay > 0 {
			time.Sleep(d.argoCDProbeDelay)
		}
		d.mu.Lock()
		d.baseArgoCDProbes++
		bearing := d.argoCDBearing
		hook := d.onBaseArgoCDProbe
		d.mu.Unlock()
		if hook != nil {
			hook()
		}
		if bearing {
			return &queueFakeRows{rows: [][]any{{"scope-1", "gen-1"}}}, nil
		}
		return &queueFakeRows{}, nil
	default:
		return nil, fmt.Errorf("unexpected base query: %s", firstLine(query))
	}
}

func (d *preLockProbeStubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult{}, nil
}

func (d *preLockProbeStubDB) Begin(context.Context) (db.Transaction, error) {
	d.record("tx:begin")
	return &preLockProbeStubTx{db: d}, nil
}

type preLockProbeStubTx struct {
	db *preLockProbeStubDB
}

func (tx *preLockProbeStubTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	switch query {
	case ActiveScopeGenerationStateQuery:
		tx.db.record("tx:gen_state")
		tx.db.mu.Lock()
		gen, status := tx.db.txGen, tx.db.txStatus
		tx.db.mu.Unlock()
		if gen == "" {
			return &queueFakeRows{}, nil
		}
		return &queueFakeRows{rows: [][]any{{gen, status}}}, nil
	case LookupArgoCDManifestScopeIndexQuery:
		tx.db.record("tx:argocd_probe")
		tx.db.mu.Lock()
		tx.db.txArgoCDProbes++
		bearing := tx.db.argoCDBearing
		tx.db.mu.Unlock()
		return &queueFakeRows{rows: [][]any{{"scope-1", "gen-1", true, bearing}}}, nil
	case ListArgoCDBearingPartitionsQuery:
		tx.db.record("tx:argocd_probe")
		tx.db.mu.Lock()
		tx.db.txArgoCDProbes++
		bearing := tx.db.argoCDBearing
		tx.db.mu.Unlock()
		if bearing {
			return &queueFakeRows{rows: [][]any{{"scope-1", "gen-1"}}}, nil
		}
		return &queueFakeRows{}, nil
	default:
		return nil, fmt.Errorf("unexpected tx query: %s", firstLine(query))
	}
}

func (tx *preLockProbeStubTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	if query == lockstore.DeferredMaintenancePartitionedExclusiveLockSQL {
		tx.db.record("tx:lock")
	}
	if strings.Contains(query, "deferred_backfill_partition_memo") {
		tx.db.record("tx:memo_upsert")
		tx.db.mu.Lock()
		tx.db.memoUpsertExecs++
		tx.db.mu.Unlock()
	}
	return fakeResult{}, nil
}

func (tx *preLockProbeStubTx) Commit() error {
	tx.db.record("tx:commit")
	return nil
}

func (tx *preLockProbeStubTx) Rollback() error {
	tx.db.record("tx:rollback")
	return nil
}

// TestPublishDeferredBackfillPartitionProbesActiveGenerationBeforeLock pins
// #11918 fix 4:
//   - An active generation probes ArgoCD on s.DB BEFORE Begin (zero advisory
//     locks held), records argocd_probe_seconds, and does not re-probe in tx.
//   - A pending generation probes inside tx (never trusting an unlocked read
//     of a mutable generation).
//   - An active generation that advances between the pre-lock probe and lock
//     acquisition is skipped with generation_advanced_since_batch and writes
//     no phase or memo.
func TestPublishDeferredBackfillPartitionProbesActiveGenerationBeforeLock(t *testing.T) {
	t.Parallel()

	partition := ScopeGenerationPartition{ScopeID: "scope-1", GenerationID: "gen-1"}

	t.Run("active_non_bearing_probes_before_lock_and_writes_memo", func(t *testing.T) {
		stub := &preLockProbeStubDB{
			preGen:           "gen-1",
			preStatus:        string(scope.GenerationStatusActive),
			txGen:            "gen-1",
			txStatus:         string(scope.GenerationStatusActive),
			argoCDBearing:    false,
			argoCDProbeDelay: 5 * time.Millisecond,
		}
		store, _, phases := testStore(stub)
		store.Now = func() time.Time { return time.Unix(0, 0).UTC() }

		timer := &argoCDProbeTimer{}
		ctx := withArgoCDProbeTimer(context.Background(), timer)
		outcome, err := store.publishDeferredBackfillPartition(ctx, partition, []string{"repo-1"}, nil, "fp-1")
		if err != nil {
			t.Fatalf("publishDeferredBackfillPartition() error = %v", err)
		}
		if !outcome.Published {
			t.Fatalf("outcome.Published = false, want true")
		}
		if stub.baseArgoCDProbes != 1 || stub.txArgoCDProbes != 0 {
			t.Fatalf("probes base=%d tx=%d, want base=1 tx=0", stub.baseArgoCDProbes, stub.txArgoCDProbes)
		}
		if stub.memoUpsertExecs != 1 {
			t.Fatalf("memoUpsertExecs = %d, want 1", stub.memoUpsertExecs)
		}
		if len(phases.rows) != 1 {
			t.Fatalf("published phase rows = %d, want 1", len(phases.rows))
		}
		if timer.seconds() <= 0 {
			t.Fatalf("argocd_probe_seconds = %v, want > 0", timer.seconds())
		}
		probeIdx, beginIdx := -1, -1
		for i, ev := range stub.events {
			if ev == "base:argocd_probe" {
				probeIdx = i
			}
			if ev == "tx:begin" {
				beginIdx = i
			}
		}
		if probeIdx < 0 || beginIdx < 0 || probeIdx > beginIdx {
			t.Fatalf("expected base:argocd_probe before tx:begin, got events %v", stub.events)
		}
	})

	t.Run("active_bearing_probes_before_lock_and_withholds_memo", func(t *testing.T) {
		stub := &preLockProbeStubDB{
			preGen:        "gen-1",
			preStatus:     string(scope.GenerationStatusActive),
			txGen:         "gen-1",
			txStatus:      string(scope.GenerationStatusActive),
			argoCDBearing: true,
		}
		store, _, _ := testStore(stub)
		store.Now = func() time.Time { return time.Unix(0, 0).UTC() }

		outcome, err := store.publishDeferredBackfillPartition(context.Background(), partition, []string{"repo-1"}, nil, "fp-1")
		if err != nil {
			t.Fatalf("publishDeferredBackfillPartition() error = %v", err)
		}
		if !outcome.Published {
			t.Fatalf("outcome.Published = false, want true")
		}
		if stub.baseArgoCDProbes != 1 || stub.txArgoCDProbes != 0 {
			t.Fatalf("probes base=%d tx=%d, want base=1 tx=0", stub.baseArgoCDProbes, stub.txArgoCDProbes)
		}
		if stub.memoUpsertExecs != 0 {
			t.Fatalf("memoUpsertExecs = %d, want 0 for ArgoCD-bearing partition", stub.memoUpsertExecs)
		}
	})

	t.Run("active_advances_after_probe_skips_publication", func(t *testing.T) {
		stub := &preLockProbeStubDB{
			preGen:        "gen-1",
			preStatus:     string(scope.GenerationStatusActive),
			txGen:         "gen-2",
			txStatus:      string(scope.GenerationStatusActive),
			argoCDBearing: false,
		}
		store, _, phases := testStore(stub)
		store.Now = func() time.Time { return time.Unix(0, 0).UTC() }

		outcome, err := store.publishDeferredBackfillPartition(context.Background(), partition, []string{"repo-1"}, nil, "fp-1")
		if err != nil {
			t.Fatalf("publishDeferredBackfillPartition() error = %v", err)
		}
		if outcome.Published || outcome.SkipReason != deferredFanInSkipGenerationAdvanced {
			t.Fatalf("outcome = %+v, want skip %q", outcome, deferredFanInSkipGenerationAdvanced)
		}
		if stub.memoUpsertExecs != 0 || len(phases.rows) != 0 {
			t.Fatalf("advanced generation wrote memo=%d phases=%d, want 0/0", stub.memoUpsertExecs, len(phases.rows))
		}
	})

	t.Run("pending_generation_reprobes_under_lock", func(t *testing.T) {
		stub := &preLockProbeStubDB{
			preGen:        "gen-1",
			preStatus:     string(scope.GenerationStatusPending),
			txGen:         "gen-1",
			txStatus:      string(scope.GenerationStatusPending),
			argoCDBearing: true,
		}
		store, _, _ := testStore(stub)
		store.Now = func() time.Time { return time.Unix(0, 0).UTC() }

		outcome, err := store.publishDeferredBackfillPartition(context.Background(), partition, []string{"repo-1"}, nil, "fp-1")
		if err != nil {
			t.Fatalf("publishDeferredBackfillPartition() error = %v", err)
		}
		if !outcome.Published {
			t.Fatalf("outcome.Published = false, want true")
		}
		if stub.baseArgoCDProbes != 0 || stub.txArgoCDProbes != 1 {
			t.Fatalf("pending generation probes base=%d tx=%d, want base=0 tx=1", stub.baseArgoCDProbes, stub.txArgoCDProbes)
		}
		if stub.memoUpsertExecs != 0 {
			t.Fatalf("memoUpsertExecs = %d, want 0 when pending generation became ArgoCD-bearing", stub.memoUpsertExecs)
		}
	})
}
