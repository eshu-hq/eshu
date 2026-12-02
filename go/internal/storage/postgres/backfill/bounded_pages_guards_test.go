// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestPagedAnchorLoadLegacyHoldStallsConcurrentBuild is the control for the
// pair in bounded_pages_test.go: it runs the same checkpoint-and-drain harness
// against the old behavior (one transaction held open for the whole load) and
// requires the build to stall. If this control ever goes green, the harness no
// longer discriminates and the GREEN in bounded_pages_test.go proves nothing.
func TestPagedAnchorLoadLegacyHoldStallsConcurrentBuild(t *testing.T) {
	t.Parallel()

	registry := newFakeSnapshotRegistry()
	provider := &fakePageConnProvider{registry: registry}
	conn, err := provider.OpenBackfillPageConn(context.Background())
	if err != nil {
		t.Fatalf("open dedicated connection: %v", err)
	}
	defer func() { _ = conn.Close() }()
	legacyTx, err := conn.Begin(context.Background())
	if err != nil {
		t.Fatalf("begin legacy read transaction: %v", err)
	}
	// The legacy load holds this one transaction — and therefore its
	// snapshot — across all client-side processing.
	holdDone := make(chan struct{})
	go func() {
		defer close(holdDone)
		time.Sleep(900 * time.Millisecond)
		_ = legacyTx.Rollback()
	}()

	checkpoint := registry.checkpoint()
	if len(checkpoint) != 1 {
		t.Fatalf("checkpointed %d open snapshots, want the 1 legacy hold", len(checkpoint))
	}
	if registry.waitForDrain(checkpoint, 400*time.Millisecond) {
		t.Fatal("concurrent build drained while the legacy load still held its snapshot: harness does not discriminate")
	}
	<-holdDone
}

// TestPagedAnchorLoadStatementTimeoutFailsLoudly pins scope (a): a page that
// dies to statement_timeout fails the whole load through
// ErrRelationshipFactLoadBudgetExceeded — the existing fail-loud pattern —
// with the rows and bytes read so far, never a silent truncation.
func TestPagedAnchorLoadStatementTimeoutFailsLoudly(t *testing.T) {
	t.Parallel()

	payload := anchorPayload()
	provider := &fakePageConnProvider{
		pages: []queueFakeRows{
			scriptAnchorPage(payload, "fact-1", "fact-2"),
			scriptAnchorPage(payload, "fact-3"),
		},
		queryErrs: map[int]error{1: errors.New("canceling statement due to statement timeout")},
		registry:  newFakeSnapshotRegistry(),
	}

	loaded, stats, err := loadOnboardedRepoScopedRelationshipFactsBudget(
		context.Background(), provider, []string{"payments-service"}, RelationshipFactLoadBudget{}, 2,
	)
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("err = %v, want ErrRelationshipFactLoadBudgetExceeded", err)
	}
	if loaded != nil {
		t.Fatalf("loaded = %d facts, want nil on timeout failure", len(loaded))
	}
	if stats.Rows != 2 || stats.Bytes != int64(2*len(payload)) {
		t.Fatalf("stats = %+v, want the 2 first-page rows reported", stats)
	}
	if len(provider.txns) != 2 {
		t.Fatalf("page transactions = %d, want 2 (first committed, second rolled back)", len(provider.txns))
	}
	if !provider.txns[0].committed || provider.txns[1].committed {
		t.Fatal("want first page committed and timed-out page rolled back")
	}
}

// TestPagedAnchorLoadDeadlineExceededFailsLoudly pins the ctx-timeout half of
// scope (a): when the overall load deadline fires, the load fails through the
// same budget-exceeded sentinel.
func TestPagedAnchorLoadDeadlineExceededFailsLoudly(t *testing.T) {
	t.Parallel()

	provider := &fakePageConnProvider{
		pages:    []queueFakeRows{scriptAnchorPage(anchorPayload(), "fact-1")},
		registry: newFakeSnapshotRegistry(),
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	_, _, err := loadOnboardedRepoScopedRelationshipFactsBudget(
		ctx, provider, []string{"payments-service"}, RelationshipFactLoadBudget{}, 2,
	)
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("err = %v, want ErrRelationshipFactLoadBudgetExceeded", err)
	}
}

// TestPagedAnchorLoadCanceledContextPropagates pins that a plain cancellation
// is not misreported as a budget breach: it propagates as context.Canceled,
// still loud, never silent.
func TestPagedAnchorLoadCanceledContextPropagates(t *testing.T) {
	t.Parallel()

	provider := &fakePageConnProvider{
		pages:    []queueFakeRows{scriptAnchorPage(anchorPayload(), "fact-1")},
		registry: newFakeSnapshotRegistry(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, _, err := loadOnboardedRepoScopedRelationshipFactsBudget(
		ctx, provider, []string{"payments-service"}, RelationshipFactLoadBudget{}, 2,
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("err = %v, must not map a plain cancellation to the budget sentinel", err)
	}
}

// TestDeferredPartitionLoadUses120sGuard pins the per-partition half of scope
// (a): one partition load runs in its own short transaction with a 120s
// statement_timeout and the deferred application_name.
func TestDeferredPartitionLoadUses120sGuard(t *testing.T) {
	t.Parallel()

	provider := &fakePageConnProvider{
		pages: []queueFakeRows{
			{rows: [][]any{contentFactRow("fact-1", "scope-1", "gen-1", "content", anchorPayload())}},
		},
		registry: newFakeSnapshotRegistry(),
	}

	loaded, err := loadDeferredScopedRelationshipFactsForPartition(
		context.Background(), provider, DeferredScopedFactQueryParams{}, "scope-1", "gen-1",
	)
	if err != nil {
		t.Fatalf("partition load: %v", err)
	}
	if len(loaded) != 1 || loaded[0].FactID != "fact-1" {
		t.Fatalf("loaded = %v, want the 1 scripted fact", loaded)
	}
	if len(provider.txns) != 1 {
		t.Fatalf("page transactions = %d, want 1", len(provider.txns))
	}
	assertPageGuards(t, provider.txns[0], "120s", BackfillApplicationNameDeferred)
	if got, want := provider.txns[0].queries[0].query, ListDeferredScopedRelationshipFactRecordsQuery; got != want {
		t.Fatalf("partition query changed shape:\n%s", got)
	}
}

// TestPagedConfigLoadKeysPages pins that the phase-two ArgoCD config reload —
// the secondary suspect in the 3h37m incident — pages by the same keyset with
// the same guards instead of one unbounded corpus scan.
func TestPagedConfigLoadKeysPages(t *testing.T) {
	t.Parallel()

	payload := `{"repo_id":"repo-config","content_path":"app.yaml","content":"kind: Application"}`
	provider := &fakePageConnProvider{
		pages: []queueFakeRows{
			{rows: [][]any{
				contentFactRow("cfg-1", "scope-c", "gen-c", "content", payload),
				contentFactRow("cfg-2", "scope-c", "gen-c", "content", payload),
			}},
			{rows: [][]any{
				contentFactRow("cfg-3", "scope-c", "gen-c", "content", payload),
			}},
		},
		registry: newFakeSnapshotRegistry(),
	}
	ctx := WithBackfillApplicationName(context.Background(), BackfillApplicationNameDeferred)

	loaded, err := loadArgoCDGeneratorConfigFactsPaged(ctx, provider, []string{"repo-config"}, 2)
	if err != nil {
		t.Fatalf("paged config load: %v", err)
	}
	if len(loaded) != 3 {
		t.Fatalf("loaded %d facts, want 3", len(loaded))
	}
	for i, want := range []string{"cfg-1", "cfg-2", "cfg-3"} {
		if loaded[i].FactID != want {
			t.Fatalf("loaded[%d].FactID = %q, want %q", i, loaded[i].FactID, want)
		}
	}
	if len(provider.txns) != 2 {
		t.Fatalf("page transactions = %d, want 2", len(provider.txns))
	}
	for _, tx := range provider.txns {
		assertPageGuards(t, tx, "300s", BackfillApplicationNameDeferred)
	}
	if got := provider.txns[0].queries[0].query; got != ListArgoCDGeneratorConfigFactRecordsFirstPageQuery {
		t.Fatalf("first config page query is not the first-page shape:\n%s", got)
	}
	if got := provider.txns[1].queries[0].query; got != ListArgoCDGeneratorConfigFactRecordsCursorPageQuery {
		t.Fatalf("second config page query is not the cursor-page shape:\n%s", got)
	}
	cursorArgs := provider.txns[1].queries[0].args
	if len(cursorArgs) != 4 {
		t.Fatalf("config cursor page args = %d, want 4 (repo ids + observed_at + fact_id + LIMIT)", len(cursorArgs))
	}
	if got, want := cursorArgs[2].(string), "cfg-2"; got != want {
		t.Fatalf("config cursor fact_id = %q, want %q", got, want)
	}
}

// TestPagedFactQueryShapes pins the SQL contract for the paged statements: both
// keyset pages derive from the shipped corpus query (byte-prefix, per the
// differential rule), keep the scope-bounded LATERAL latest-generation lookup
// with COALESCE(scope.active_generation_id, latest_gen.generation_id), and
// carry the row-value cursor plus LIMIT. The planner warning from #6154 applies
// here too: the first and cursor pages stay separate statements so the row
// comparison is a plain predicate under a generic plan.
func TestPagedFactQueryShapes(t *testing.T) {
	t.Parallel()

	type pageShapes struct {
		name   string
		base   string
		first  string
		cursor string
	}
	for _, shape := range []pageShapes{
		{
			name:   "anchor",
			base:   ListOnboardedRepoScopedRelationshipFactRecordsQuery,
			first:  ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery,
			cursor: ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery,
		},
		{
			name:   "config",
			base:   ListArgoCDGeneratorConfigFactRecordsQuery,
			first:  ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
			cursor: ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
		},
	} {
		name, base, first, cursor := shape.name, shape.base, shape.first, shape.cursor
		const orderByTail = "\nORDER BY fact.observed_at ASC, fact.fact_id ASC\n"
		if !strings.HasSuffix(base, orderByTail) {
			t.Fatalf("%s shipped query does not end with the stable ORDER BY boundary", name)
		}
		body := strings.TrimSuffix(base, orderByTail)
		if !strings.HasPrefix(first, body) {
			t.Fatalf("%s first-page query is not derived from the shipped query; differentials must derive, never copy", name)
		}
		if !strings.HasPrefix(cursor, body) {
			t.Fatalf("%s cursor-page query is not derived from the shipped query", name)
		}
		for _, want := range []string{
			"JOIN LATERAL (",
			"COALESCE(scope.active_generation_id, latest_gen.generation_id)",
			"ORDER BY generation.ingested_at DESC, generation.generation_id DESC",
			"LIMIT 1",
			"((fact.observed_at, fact.fact_id) > (",
			"ORDER BY fact.observed_at ASC, fact.fact_id ASC",
			"LIMIT $",
		} {
			if !strings.Contains(cursor, want) {
				t.Fatalf("%s cursor-page query missing %q", name, want)
			}
		}
		if strings.Contains(cursor, "IS NULL OR") || strings.Contains(cursor, "($2::timestamptz IS NULL") {
			t.Fatalf("%s cursor-page query folds the first page into a NULL-guard OR (the #6154 generic-plan regression)", name)
		}
	}
}
