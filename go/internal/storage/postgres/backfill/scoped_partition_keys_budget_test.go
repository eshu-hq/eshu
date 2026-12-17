// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

func sharedLibCatalog() []relationships.CatalogEntry {
	return []relationships.CatalogEntry{
		{RepoID: "repository:r_shared", Aliases: []string{"repository:r_shared", "shared-lib"}},
	}
}

const sharedLibPayload = `{"content_path":"app.yaml","content_body":"shared-lib"}`

func noopVisit(context.Context, ScopeGenerationPartition, []facts.Envelope) error { return nil }

// TestStreamKeyedPartitionsBudgetIsPerPartition pins that budget.MaxBytes caps
// one partition, never the fleet: three partitions that each fit succeed even
// though their sum is three times the budget.
func TestStreamKeyedPartitionsBudgetIsPerPartition(t *testing.T) {
	t.Parallel()

	rowBytes := int64(len(sharedLibPayload))
	q := &keyedStreamFakeQueryer{
		queryBKeys: [][]any{keyRow("s-1", "g-1", "f-1"), keyRow("s-2", "g-2", "f-2"), keyRow("s-3", "g-3", "f-3")},
		facts: factsByID(
			contentFactRow("f-1", "s-1", "g-1", "content", sharedLibPayload),
			contentFactRow("f-2", "s-2", "g-2", "content", sharedLibPayload),
			contentFactRow("f-3", "s-3", "g-3", "content", sharedLibPayload),
		),
	}
	var visits []visitedPartition
	stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), q, sharedLibCatalog(), RelationshipFactLoadBudget{MaxBytes: rowBytes}, 10, recordVisits(&visits),
	)
	if err != nil {
		t.Fatalf("per-partition budget stream failed: %v", err)
	}
	if len(visits) != 3 || stats.Rows != 3 || stats.Bytes != 3*rowBytes {
		t.Fatalf("visits=%d stats=%+v, want 3 partitions rows=3 bytes=%d", len(visits), stats, 3*rowBytes)
	}
}

func TestStreamKeyedPartitionsBudgetBreaches(t *testing.T) {
	t.Parallel()

	rowBytes := int64(len(sharedLibPayload))
	budget := RelationshipFactLoadBudget{MaxBytes: rowBytes + rowBytes/2}

	// Mid-chunk: the breaching row fails the chunk before the next row scans.
	qMid := &keyedStreamFakeQueryer{
		queryBKeys: [][]any{keyRow("scope-big", "gen-1", "f-1"), keyRow("scope-big", "gen-1", "f-2"), keyRow("scope-big", "gen-1", "f-3")},
		hydratePages: [][][]any{{
			contentFactRow("f-1", "scope-big", "gen-1", "content", sharedLibPayload),
			contentFactRow("f-2", "scope-big", "gen-1", "content", sharedLibPayload),
			{"f-3-must-not-scan"},
		}},
	}
	visited := 0
	stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qMid, sharedLibCatalog(), budget, 10,
		func(context.Context, ScopeGenerationPartition, []facts.Envelope) error { visited++; return nil },
	)
	assertPartitionBudgetBreach(t, "mid-chunk", err, "scope-big/gen-1")
	if visited != 0 || stats.Rows != 2 || stats.Bytes != 2*rowBytes {
		t.Fatalf("mid-chunk visited=%d stats=%+v, want 0 visits rows=2 bytes=%d", visited, stats, 2*rowBytes)
	}

	// Cross-chunk: one partition split over two pageSize=1 chunks breaches on
	// the second chunk; the stream's own partition total carries across chunks.
	qChunks := &keyedStreamFakeQueryer{
		queryAKeys: [][]any{keyRow("scope-big", "gen-1", "f-1"), keyRow("scope-big", "gen-1", "f-2"), keyRow("scope-later", "gen-9", "f-9")},
		facts: factsByID(
			contentFactRow("f-1", "scope-big", "gen-1", "content", sharedLibPayload),
			contentFactRow("f-2", "scope-big", "gen-1", "content", sharedLibPayload),
			contentFactRow("f-9", "scope-later", "gen-9", "content", sharedLibPayload),
		),
	}
	stats, err = StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qChunks, sharedLibCatalog(), budget, 1, noopVisit,
	)
	assertPartitionBudgetBreach(t, "cross-chunk", err, "scope-big/gen-1")
	if stats.Rows != 2 || stats.Bytes != 2*rowBytes || len(qChunks.hydrateCalls) != 2 {
		t.Fatalf("cross-chunk stats=%+v chunks=%d, want rows=2 bytes=%d after 2 chunks", stats, len(qChunks.hydrateCalls), 2*rowBytes)
	}

	// Spanning chunk: one chunk holds two partitions. The first fits, the
	// running total resets at the partition change, and the breach lands on
	// the second partition's second row; every scanned row of the failed
	// chunk is counted and no later row scans.
	qSpan := &keyedStreamFakeQueryer{
		queryBKeys: [][]any{keyRow("scope-a", "gen-a", "f-a1"), keyRow("scope-b", "gen-b", "f-b1"), keyRow("scope-b", "gen-b", "f-b2"), keyRow("scope-b", "gen-b", "f-b3")},
		hydratePages: [][][]any{{
			contentFactRow("f-a1", "scope-a", "gen-a", "content", sharedLibPayload),
			contentFactRow("f-b1", "scope-b", "gen-b", "content", sharedLibPayload),
			contentFactRow("f-b2", "scope-b", "gen-b", "content", sharedLibPayload),
			{"f-b3-must-not-scan"},
		}},
	}
	stats, err = StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qSpan, sharedLibCatalog(), budget, 10, noopVisit,
	)
	assertPartitionBudgetBreach(t, "spanning chunk", err, "scope-b/gen-b")
	if stats.Rows != 3 || stats.Bytes != 3*rowBytes || len(qSpan.hydrateCalls) != 1 {
		t.Fatalf("spanning chunk stats=%+v chunks=%d, want rows=3 bytes=%d in 1 chunk", stats, len(qSpan.hydrateCalls), 3*rowBytes)
	}

	// Cross-stream: keyed and oversized legacy rows of one partition breach
	// together in the merge even though each stream alone fits.
	oversized := strings.Repeat("z", relationships.MaxCatalogReferenceTokenBytes+8)
	catalog := []relationships.CatalogEntry{{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "shared-lib", oversized}}}
	qCombo := &keyedStreamFakeQueryer{
		queryBKeys:  [][]any{keyRow("scope-combo", "gen-1", "f-k")},
		facts:       factsByID(contentFactRow("f-k", "scope-combo", "gen-1", "content", sharedLibPayload)),
		legacyPages: [][][]any{{contentFactRow("f-l", "scope-combo", "gen-1", "content", sharedLibPayload)}},
	}
	stats, err = StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qCombo, catalog, budget, 10, noopVisit,
	)
	assertPartitionBudgetBreach(t, "cross-stream", err, "scope-combo/gen-1")
	if stats.Rows != 2 || stats.Bytes != 2*rowBytes {
		t.Fatalf("cross-stream stats=%+v, want rows=2 bytes=%d", stats, 2*rowBytes)
	}
}

// TestStreamKeyedPartitionsFailureStatsCountAllScannedRows pins the #12941
// failure-stats contract on the keyed path: a breach reports every row
// scanned so far, including a hydrated chunk still buffered unmerged.
func TestStreamKeyedPartitionsFailureStatsCountAllScannedRows(t *testing.T) {
	t.Parallel()

	rowBytes := int64(len(sharedLibPayload))
	oversized := strings.Repeat("w", relationships.MaxCatalogReferenceTokenBytes+8)
	catalog := []relationships.CatalogEntry{{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "shared-lib", oversized}}}
	// The keyed stream buffers scope-b (2 rows, exactly the budget) unmerged;
	// the legacy page then breaches inside scope-a on its third row:
	// 2 buffered + 3 scanned on the failed page = 5.
	q := &keyedStreamFakeQueryer{
		queryBKeys: [][]any{keyRow("scope-b", "gen-b", "f-b1"), keyRow("scope-b", "gen-b", "f-b2")},
		facts: factsByID(
			contentFactRow("f-b1", "scope-b", "gen-b", "content", sharedLibPayload),
			contentFactRow("f-b2", "scope-b", "gen-b", "content", sharedLibPayload),
		),
		legacyPages: [][][]any{{
			contentFactRow("f-a1", "scope-a", "gen-a", "content", sharedLibPayload),
			contentFactRow("f-a2", "scope-a", "gen-a", "content", sharedLibPayload),
			contentFactRow("f-a3", "scope-a", "gen-a", "content", sharedLibPayload),
			{"f-a4-must-not-scan"},
		}},
	}
	stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), q, catalog, RelationshipFactLoadBudget{MaxBytes: 2 * rowBytes}, 10, noopVisit,
	)
	assertPartitionBudgetBreach(t, "buffered", err, "scope-a/gen-a")
	if stats.Rows != 5 || stats.Bytes != 5*rowBytes {
		t.Fatalf("buffered breach stats = %+v, want rows=5 bytes=%d", stats, 5*rowBytes)
	}
}

func assertPartitionBudgetBreach(t *testing.T, label string, err error, partition string) {
	t.Helper()
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("%s err = %v, want ErrRelationshipFactLoadBudgetExceeded", label, err)
	}
	if !strings.Contains(err.Error(), "partition "+partition+":") {
		t.Fatalf("%s err = %v, want partition %s", label, err, partition)
	}
}

func TestStreamKeyedPartitionsQueryErrors(t *testing.T) {
	t.Parallel()

	keyErr := errors.New("key scan failed")
	qKey := &keyedStreamFakeQueryer{keyErr: keyErr}
	stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qKey, sharedLibCatalog(), RelationshipFactLoadBudget{}, 10, noopVisit,
	)
	if !errors.Is(err, keyErr) || stats != (RelationshipFactLoadStats{}) || len(qKey.queryBCalls) != 0 {
		t.Fatalf("key error got (stats=%+v, err=%v, B=%d), want (zero, %v, 0)", stats, err, len(qKey.queryBCalls), keyErr)
	}

	qBadKey := &keyedStreamFakeQueryer{queryAKeys: [][]any{{"only-one-column"}}}
	if _, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qBadKey, sharedLibCatalog(), RelationshipFactLoadBudget{}, 10, noopVisit,
	); err == nil || len(qBadKey.hydrateCalls) != 0 {
		t.Fatalf("malformed key row err=%v hydrations=%d, want scan error before hydration", err, len(qBadKey.hydrateCalls))
	}

	qBadBKey := &keyedStreamFakeQueryer{queryBKeys: [][]any{{"only-one-column"}}}
	if _, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qBadBKey, sharedLibCatalog(), RelationshipFactLoadBudget{}, 10, noopVisit,
	); err == nil || len(qBadBKey.hydrateCalls) != 0 {
		t.Fatalf("malformed Query B key row err=%v hydrations=%d, want scan error before hydration", err, len(qBadBKey.hydrateCalls))
	}

	hydrateErr := errors.New("hydrate failed")
	qHydrate := &keyedStreamFakeQueryer{queryAKeys: [][]any{keyRow("s-1", "g-1", "f-1")}, hydrateErr: hydrateErr}
	if _, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qHydrate, sharedLibCatalog(), RelationshipFactLoadBudget{}, 10, noopVisit,
	); !errors.Is(err, hydrateErr) {
		t.Fatalf("hydrate error got %v, want %v", err, hydrateErr)
	}

	qBadFact := &keyedStreamFakeQueryer{queryAKeys: [][]any{keyRow("s-1", "g-1", "f-1")}, hydratePages: [][][]any{{{"bad"}}}}
	if _, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qBadFact, sharedLibCatalog(), RelationshipFactLoadBudget{}, 10, noopVisit,
	); err == nil {
		t.Fatal("malformed hydrated row must fail the stream")
	}
}

func TestStreamKeyedPartitionsFetchBudgetScope(t *testing.T) {
	t.Parallel()

	twoPartitions := func() *keyedStreamFakeQueryer {
		return &keyedStreamFakeQueryer{
			queryBKeys: [][]any{keyRow("s-1", "g-1", "f-1"), keyRow("s-2", "g-2", "f-2")},
			facts: factsByID(
				contentFactRow("f-1", "s-1", "g-1", "content", sharedLibPayload),
				contentFactRow("f-2", "s-2", "g-2", "content", sharedLibPayload),
			),
		}
	}
	type ctxKey struct{}

	// A slow visit never charges the fetch budget, and visit gets the caller ctx.
	callerCtx := context.WithValue(context.Background(), ctxKey{}, "caller")
	var seen []string
	_, err := streamAnchorScopedRelationshipFactsByPartitionPaged(
		callerCtx, twoPartitions(), sharedLibCatalog(), RelationshipFactLoadBudget{}, 10, 60*time.Millisecond,
		func(visitCtx context.Context, part ScopeGenerationPartition, _ []facts.Envelope) error {
			if _, has := visitCtx.Deadline(); has || visitCtx.Value(ctxKey{}) != "caller" {
				t.Fatal("visit must receive the caller ctx without the fetch deadline")
			}
			seen = append(seen, part.ScopeID)
			time.Sleep(100 * time.Millisecond)
			return nil
		},
	)
	if err != nil || strings.Join(seen, ",") != "s-1,s-2" {
		t.Fatalf("slow visit got (err=%v, seen=%v), want (nil, [s-1 s-2])", err, seen)
	}

	// Slow key scans trip the fetch budget (2 x 40ms > 50ms).
	qSlowKeys := twoPartitions()
	qSlowKeys.keySleep = 40 * time.Millisecond
	_, err = streamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qSlowKeys, sharedLibCatalog(), RelationshipFactLoadBudget{}, 10, 50*time.Millisecond, noopVisit,
	)
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) || len(qSlowKeys.hydrateCalls) != 0 {
		t.Fatalf("slow key scans err=%v hydrations=%d, want budget exceeded before hydration", err, len(qSlowKeys.hydrateCalls))
	}

	// Slow hydration chunks trip the fetch budget (2 x 35ms > 50ms); pageSize 1
	// puts each partition's key in its own chunk.
	qSlowHydrate := twoPartitions()
	qSlowHydrate.hydrateSleep = 35 * time.Millisecond
	_, err = streamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qSlowHydrate, sharedLibCatalog(), RelationshipFactLoadBudget{}, 1, 50*time.Millisecond, noopVisit,
	)
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("slow hydration err = %v, want ErrRelationshipFactLoadBudgetExceeded", err)
	}

	// Caller cancel during the first visit propagates context.Canceled
	// unwrapped from the next hydration (partition 2 is already hydrated when
	// partition 1 flushes, so partition 3's chunk observes the cancel).
	cancelCtx, cancel := context.WithCancel(context.Background())
	qCancel := twoPartitions()
	qCancel.queryBKeys = append(qCancel.queryBKeys, keyRow("s-3", "g-3", "f-3"))
	qCancel.facts["f-3"] = contentFactRow("f-3", "s-3", "g-3", "content", sharedLibPayload)
	_, err = streamAnchorScopedRelationshipFactsByPartitionPaged(
		cancelCtx, qCancel, sharedLibCatalog(), RelationshipFactLoadBudget{}, 1, anchorScopedOverallTimeout,
		func(context.Context, ScopeGenerationPartition, []facts.Envelope) error { cancel(); return nil },
	)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("canceled caller err = %v, want bare context.Canceled", err)
	}

	// A visit error propagates verbatim, never as a fetch-budget error.
	visitErr := context.DeadlineExceeded
	_, err = streamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), twoPartitions(), sharedLibCatalog(), RelationshipFactLoadBudget{}, 10, anchorScopedOverallTimeout,
		func(context.Context, ScopeGenerationPartition, []facts.Envelope) error { return visitErr },
	)
	if !errors.Is(err, visitErr) || errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("visit error got %v, want verbatim %v", err, visitErr)
	}
}

// TestStreamKeyedPartitionsExcludesPartitionsBeforeHydration proves (#12960)
// that excludePartitions drops keys before v3 PK hydration (zero probes, zero
// budget charge) and skips rows on the legacy partition stream while keeping
// keyset pagination advancing cleanly.
func TestStreamKeyedPartitionsExcludesPartitionsBeforeHydration(t *testing.T) {
	t.Parallel()

	excludedPart := ScopeGenerationPartition{ScopeID: "s-owed", GenerationID: "g-owed"}
	excluded := map[ScopeGenerationPartition]struct{}{excludedPart: {}}
	hugePayload := `{"repo_id":"repository:r_owed","content":"shared-lib ` + strings.Repeat("z", 2048) + `"}`

	t.Run("v3_filters_before_hydration_and_budget", func(t *testing.T) {
		t.Parallel()
		q := &keyedStreamFakeQueryer{
			queryAKeys: [][]any{keyRow("s-owed", "g-owed", "f-owed-a")},
			queryBKeys: [][]any{
				keyRow("s-owed", "g-owed", "f-owed-b"),
				keyRow("s-other", "g-other", "f-other-1"),
			},
			facts: factsByID(
				contentFactRow("f-owed-a", "s-owed", "g-owed", "content", hugePayload),
				contentFactRow("f-owed-b", "s-owed", "g-owed", "content", hugePayload),
				contentFactRow("f-other-1", "s-other", "g-other", "content", sharedLibPayload),
			),
		}
		var visited []string
		stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
			context.Background(), q, sharedLibCatalog(),
			RelationshipFactLoadBudget{MaxBytes: int64(len(sharedLibPayload)) + 16},
			10,
			func(_ context.Context, part ScopeGenerationPartition, group []facts.Envelope) error {
				visited = append(visited, part.ScopeID+":"+group[0].FactID)
				return nil
			},
			WithExcludedPartitions(excluded),
		)
		if err != nil {
			t.Fatalf("StreamAnchorScopedRelationshipFactsByPartitionPaged() error = %v", err)
		}
		if strings.Join(visited, ",") != "s-other:f-other-1" {
			t.Fatalf("visited = %v, want [s-other:f-other-1]", visited)
		}
		if stats.Rows != 1 || stats.Bytes != int64(len(sharedLibPayload)) {
			t.Fatalf("stats = %+v, want {Rows:1 Bytes:%d}", stats, len(sharedLibPayload))
		}
		if len(q.hydrateCalls) != 1 {
			t.Fatalf("hydrate calls = %d, want 1", len(q.hydrateCalls))
		}
		hydratedIDs := []string(q.hydrateCalls[0].args[0].(array.StringArray))
		if strings.Join(hydratedIDs, ",") != "f-other-1" {
			t.Fatalf("hydrated fact_ids = %v, want [f-other-1] (excluded partition must never hydrate)", hydratedIDs)
		}
	})

	t.Run("v3_all_excluded_issues_zero_hydrations", func(t *testing.T) {
		t.Parallel()
		q := &keyedStreamFakeQueryer{
			queryBKeys: [][]any{keyRow("s-owed", "g-owed", "f-owed-only")},
			facts:      factsByID(contentFactRow("f-owed-only", "s-owed", "g-owed", "content", hugePayload)),
		}
		visited := 0
		stats, err := StreamAnchorScopedRelationshipFactsByPartition(
			context.Background(), q, sharedLibCatalog(), RelationshipFactLoadBudget{MaxBytes: 1},
			func(context.Context, ScopeGenerationPartition, []facts.Envelope) error { visited++; return nil },
			WithExcludedPartitions(excluded),
		)
		if err != nil || visited != 0 || stats.Rows != 0 || stats.Bytes != 0 || len(q.hydrateCalls) != 0 {
			t.Fatalf("all-excluded got (err=%v visited=%d stats=%+v hydrations=%d), want clean zero",
				err, visited, stats, len(q.hydrateCalls))
		}
	})

	t.Run("legacy_skips_excluded_and_advances_cursor", func(t *testing.T) {
		t.Parallel()
		longAnchor := strings.Repeat("a", relationships.MaxCatalogReferenceTokenBytes+8)
		catalog := []relationships.CatalogEntry{{RepoID: "repository:r_long", Aliases: []string{longAnchor}}}
		q := &keyedStreamFakeQueryer{
			legacyPages: [][][]any{
				{contentFactRow("f-owed-1", "s-owed", "g-owed", "content", hugePayload)},
				{contentFactRow("f-other-1", "s-other", "g-other", "content", sharedLibPayload)},
			},
		}
		var visited []string
		stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
			context.Background(), q, catalog,
			RelationshipFactLoadBudget{MaxBytes: int64(len(sharedLibPayload)) + 16},
			1,
			func(_ context.Context, part ScopeGenerationPartition, group []facts.Envelope) error {
				visited = append(visited, part.ScopeID+":"+group[0].FactID)
				return nil
			},
			WithExcludedPartitions(excluded),
		)
		if err != nil {
			t.Fatalf("legacy excluded error = %v", err)
		}
		if strings.Join(visited, ",") != "s-other:f-other-1" || stats.Rows != 1 {
			t.Fatalf("legacy excluded got (visited=%v stats=%+v), want ([s-other:f-other-1], Rows=1)", visited, stats)
		}
	})
}
