// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func orphanSentinelRow(factID, scopeID, generationID string) []any {
	return []any{
		factID, scopeID, generationID, "", "", "", "", int64(0),
		"", "", "", "", "", time.Unix(0, 0).UTC(), true, []byte(nil),
	}
}

func tombstoneContentSentinelRow(factID, scopeID, generationID string) []any {
	return []any{
		factID, scopeID, generationID, "content", "", "", "", int64(0),
		"", "", "", "", "", time.Unix(0, 0).UTC(), true, []byte(nil),
	}
}

func blankKindSentinelRow(factID, scopeID, generationID string) []any {
	return []any{
		factID, scopeID, generationID, "", "", "", "", int64(0),
		"", "", "", "", "", time.Unix(0, 0).UTC(), false, []byte(nil),
	}
}

const defaultStreamFakeMaxQueries = 32

type partitionStreamFakeQueryer struct {
	ready           bool
	v2Ready         bool
	readyErr        error
	readyProbes     int
	totalQueries    int
	maxQueries      int
	querySleep      time.Duration
	queryACalls     []fakeQueryCall
	queryBKeyedCall []fakeQueryCall
	legacyCalls     []fakeQueryCall
	queryAPages     [][][]any
	queryBPages     [][][]any
	legacyPages     [][][]any
}

func (f *partitionStreamFakeQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	f.totalQueries++
	limit := f.maxQueries
	if limit <= 0 {
		limit = defaultStreamFakeMaxQueries
	}
	if f.totalQueries > limit {
		return nil, fmt.Errorf("partitionStreamFakeQueryer exceeded maxQueries=%d", limit)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch query {
	case RelationshipReferenceCandidateKeysReadySQL:
		f.readyProbes++
		if f.readyErr != nil {
			return nil, f.readyErr
		}
		marker, _ := args[0].(string)
		switch marker {
		case RelationshipReferenceCandidateKeyBackfillMarker:
			return &queueFakeRows{rows: [][]any{{f.ready}}}, nil
		case RelationshipReferenceCandidateKeyV2BackfillMarker:
			return &queueFakeRows{rows: [][]any{{f.v2Ready}}}, nil
		default:
			return &queueFakeRows{rows: [][]any{{false}}}, nil
		}
	case ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionFirstPageQuery,
		ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionCursorPageQuery:
		if f.querySleep > 0 {
			select {
			case <-time.After(f.querySleep):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		f.queryACalls = append(f.queryACalls, fakeQueryCall{query: query, args: args})
		if len(f.queryAPages) == 0 {
			return &queueFakeRows{}, nil
		}
		page := f.queryAPages[0]
		f.queryAPages = f.queryAPages[1:]
		return &queueFakeRows{rows: page}, nil
	case ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionFirstPageQuery,
		ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionCursorPageQuery:
		if f.querySleep > 0 {
			select {
			case <-time.After(f.querySleep):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		f.queryBKeyedCall = append(f.queryBKeyedCall, fakeQueryCall{query: query, args: args})
		if len(f.queryBPages) == 0 {
			return &queueFakeRows{}, nil
		}
		page := f.queryBPages[0]
		f.queryBPages = f.queryBPages[1:]
		return &queueFakeRows{rows: page}, nil
	case ListOnboardedRepoScopedRelationshipFactRecordsByPartitionFirstPageQuery,
		ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery:
		if f.querySleep > 0 {
			select {
			case <-time.After(f.querySleep):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		f.legacyCalls = append(f.legacyCalls, fakeQueryCall{query: query, args: args})
		if len(f.legacyPages) == 0 {
			return &queueFakeRows{}, nil
		}
		page := f.legacyPages[0]
		f.legacyPages = f.legacyPages[1:]
		return &queueFakeRows{rows: page}, nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

func TestPartitionOrderedQueryShapesAndCursorPushdown(t *testing.T) {
	t.Parallel()

	for name, q := range map[string]string{
		"qa_first":  ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionFirstPageQuery,
		"qa_cursor": ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionCursorPageQuery,
		"qb_first":  ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionFirstPageQuery,
		"qb_cursor": ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionCursorPageQuery,
	} {
		// Cursor and LIMIT MUST appear inside the materialized candidate CTE BEFORE joining fact_records.
		joinIdx := strings.Index(q, "LEFT JOIN LATERAL")
		orderIdx := strings.Index(q, `ORDER BY ref.scope_id COLLATE "C" ASC, ref.generation_id COLLATE "C" ASC, ref.fact_id COLLATE "C" ASC`)
		limitIdx := strings.Index(q, "\n    LIMIT $")
		if joinIdx < 0 || orderIdx < 0 || limitIdx < 0 {
			t.Fatalf("%s missing CTE pushdown pieces (join=%d order=%d limit=%d):\n%s", name, joinIdx, orderIdx, limitIdx, q)
		}
		if orderIdx >= limitIdx || limitIdx >= joinIdx {
			t.Fatalf("%s must push ORDER BY and LIMIT inside CTE before LEFT JOIN LATERAL (order=%d limit=%d join=%d)", name, orderIdx, limitIdx, joinIdx)
		}
		if strings.Contains(q, "domain_family") {
			t.Fatalf("%s must not filter on domain_family (pre-524 compatibility)", name)
		}
		for _, want := range []string{
			"AS MATERIALIZED (",
			"WHERE f.fact_id = candidate.fact_id",
			"ON fact.scope_id = candidate.scope_id",
			"AND fact.generation_id = candidate.generation_id",
			"AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')",
			"AND fact.is_tombstone = FALSE",
			`ORDER BY candidate.scope_id COLLATE "C" ASC, candidate.generation_id COLLATE "C" ASC, candidate.fact_id COLLATE "C" ASC`,
		} {
			if !strings.Contains(q, want) {
				t.Fatalf("%s missing %q", name, want)
			}
		}
		if strings.HasSuffix(name, "_cursor") {
			cursorIdx := strings.Index(q, `((ref.scope_id COLLATE "C", ref.generation_id COLLATE "C", ref.fact_id COLLATE "C") > (`)
			if cursorIdx < 0 || cursorIdx >= orderIdx {
				t.Fatalf("%s cursor predicate must appear inside CTE before ORDER BY (cursor=%d order=%d)", name, cursorIdx, orderIdx)
			}
			if strings.Contains(q, "IS NULL OR") {
				t.Fatalf("%s must not fold NULL-guard OR into cursor predicate", name)
			}
		}
	}

	for name, q := range map[string]string{
		"legacy_first":  ListOnboardedRepoScopedRelationshipFactRecordsByPartitionFirstPageQuery,
		"legacy_cursor": ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery,
	} {
		for _, want := range []string{
			"FROM fact_records AS fact",
			"AND fact.is_tombstone = FALSE",
			`ORDER BY fact.scope_id COLLATE "C" ASC, fact.generation_id COLLATE "C" ASC, fact.fact_id COLLATE "C" ASC`,
			"LIMIT $",
		} {
			if !strings.Contains(q, want) {
				t.Fatalf("%s missing %q", name, want)
			}
		}
		if name == "legacy_cursor" && !strings.Contains(q, `((fact.scope_id COLLATE "C", fact.generation_id COLLATE "C", fact.fact_id COLLATE "C") > (`) {
			t.Fatalf("%s missing partition cursor predicate", name)
		}
	}
}

func TestStreamAnchorScopedRelationshipFactsPerPartitionBudget(t *testing.T) {
	t.Parallel()

	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "shared-workflows"}},
	}
	payload := `{"content_path":"ci.yaml","content_body":"uses: acme/shared-workflows/.github/workflows/ci.yml@main"}`
	rowBytes := int64(len(payload))
	budget := RelationshipFactLoadBudget{MaxBytes: rowBytes + 10}

	// 3 partitions each under budget, total 3*rowBytes >> budget.MaxBytes: MUST SUCCEED.
	q := &partitionStreamFakeQueryer{
		ready: true,
		queryBPages: [][][]any{
			{
				contentFactRow("f-1", "scope-1", "gen-1", "content", payload),
				contentFactRow("f-2", "scope-2", "gen-2", "content", payload),
			},
			{
				contentFactRow("f-3", "scope-3", "gen-3", "content", payload),
			},
		},
	}
	var visited []ScopeGenerationPartition
	stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), q, catalog, budget, 2,
		func(_ context.Context, partition ScopeGenerationPartition, group []facts.Envelope) error {
			visited = append(visited, partition)
			if len(group) != 1 {
				t.Fatalf("partition %+v got %d facts, want 1", partition, len(group))
			}
			return nil
		},
	)
	if err != nil {
		t.Fatalf("multi-partition stream under per-partition budget failed: %v", err)
	}
	wantParts := []ScopeGenerationPartition{
		{ScopeID: "scope-1", GenerationID: "gen-1"},
		{ScopeID: "scope-2", GenerationID: "gen-2"},
		{ScopeID: "scope-3", GenerationID: "gen-3"},
	}
	if len(visited) != len(wantParts) {
		t.Fatalf("visited %d partitions, want %d", len(visited), len(wantParts))
	}
	for i, want := range wantParts {
		if visited[i] != want {
			t.Fatalf("visited[%d] = %+v, want %+v", i, visited[i], want)
		}
	}
	if stats.Rows != 3 || stats.Bytes != 3*rowBytes {
		t.Fatalf("stats = %+v, want rows=3 bytes=%d", stats, 3*rowBytes)
	}

	// Single partition exceeding budget within one stream: MUST FAIL LOUDLY
	// inside fetchNextPage before scanning subsequent rows, naming the partition.
	qSingle := &partitionStreamFakeQueryer{
		ready: true,
		queryBPages: [][][]any{
			{
				contentFactRow("f-1", "scope-big", "gen-1", "content", payload),
				contentFactRow("f-2", "scope-big", "gen-1", "content", payload),
				// Malformed 3rd row: only reached if in-page fast-fail did not trigger on f-2.
				{"f-3-must-not-scan"},
			},
		},
	}
	stats, err = StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qSingle, catalog, budget, 10,
		func(context.Context, ScopeGenerationPartition, []facts.Envelope) error { return nil },
	)
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("single-partition breach err = %v, want ErrRelationshipFactLoadBudgetExceeded", err)
	}
	if !strings.Contains(err.Error(), "scope-big/gen-1") {
		t.Fatalf("single-partition breach err = %v, want partition scope-big/gen-1", err)
	}
	if stats.Rows == 0 || stats.Bytes <= budget.MaxBytes {
		t.Fatalf("single-partition breach stats = %+v, want crossing bytes > %d", stats, budget.MaxBytes)
	}

	// Single partition exceeding budget only when Query A + Query B combine: MUST FAIL LOUDLY.
	qCombined := &partitionStreamFakeQueryer{
		ready: true,
		queryAPages: [][][]any{
			{contentFactRow("f-a", "scope-combo", "gen-1", "content", payload)},
		},
		queryBPages: [][][]any{
			{contentFactRow("f-b", "scope-combo", "gen-1", "content", payload)},
		},
	}
	stats, err = StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qCombined, catalog, budget, 10,
		func(context.Context, ScopeGenerationPartition, []facts.Envelope) error { return nil },
	)
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("cross-stream single-partition breach err = %v, want ErrRelationshipFactLoadBudgetExceeded", err)
	}
	if !strings.Contains(err.Error(), "scope-combo/gen-1") {
		t.Fatalf("cross-stream single-partition breach err = %v, want partition scope-combo/gen-1", err)
	}
	if stats.Rows != 2 || stats.Bytes != 2*rowBytes {
		t.Fatalf("cross-stream breach stats = %+v, want rows=2 bytes=%d", stats, 2*rowBytes)
	}
}

func TestStreamAnchorScopedRelationshipFactsCrossStreamMergeDedupAndOrphans(t *testing.T) {
	t.Parallel()

	oversized := strings.Repeat("x", relationships.MaxCatalogReferenceTokenBytes+8)
	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api", oversized}},
	}
	t1 := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	pOverlap := `{"content_path":"app.yaml","content_body":"kind: Application\npayments-api"}`
	pMarker := `{"content_path":"m.yaml","content_body":"kind: Application"}`
	pAnchor := `{"content_path":"a.tf","content_body":"payments-api"}`
	pOver := `{"content_path":"o.tf","content_body":"` + oversized + `"}`

	q := &partitionStreamFakeQueryer{
		ready: true,
		queryAPages: [][][]any{
			// Page 1: 100% orphan sentinels (pageSize=2) — must advance cursor without terminating!
			{
				orphanSentinelRow("f-orphan-1", "scope-0", "gen-0"),
				orphanSentinelRow("f-orphan-2", "scope-0", "gen-0"),
			},
			// Page 2: live rows in scope-1 + orphan sentinel
			{
				contentFactRowAt("f-marker", "scope-1", "gen-1", "content", t3, pMarker),
				contentFactRowAt("f-overlap", "scope-1", "gen-1", "content", t2, pOverlap),
			},
			// Page 3: empty terminating page
			{},
		},
		queryBPages: [][][]any{
			// Overlaps f-overlap in scope-1 and also has f-anchor in scope-1.
			{
				contentFactRowAt("f-anchor", "scope-1", "gen-1", "content", t1, pAnchor),
				contentFactRowAt("f-overlap", "scope-1", "gen-1", "content", t2, pOverlap),
			},
			// Cover both sides of (IsTombstone || FactKind == "") sentinel filtering.
			{
				tombstoneContentSentinelRow("f-tombstone-kind", "scope-2", "gen-2"),
				blankKindSentinelRow("f-blank-kind", "scope-2", "gen-2"),
			},
			{
				orphanSentinelRow("f-orphan-3", "scope-2", "gen-2"),
			},
		},
		legacyPages: [][][]any{
			{contentFactRowAt("f-over", "scope-1", "gen-1", "content", t1, pOver)},
		},
	}

	exactPartBytes := int64(len(pMarker) + len(pOverlap) + len(pAnchor) + len(pOver))
	var gotParts []ScopeGenerationPartition
	var gotIDs [][]string
	stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), q, catalog, RelationshipFactLoadBudget{MaxBytes: exactPartBytes}, 2,
		func(_ context.Context, partition ScopeGenerationPartition, group []facts.Envelope) error {
			gotParts = append(gotParts, partition)
			ids := make([]string, len(group))
			for i, env := range group {
				if env.IsTombstone {
					t.Fatalf("tombstone sentinel leaked into callback: %+v", env)
				}
				ids[i] = env.FactID
			}
			gotIDs = append(gotIDs, ids)
			return nil
		},
	)
	if err != nil {
		t.Fatalf("stream merge failed: %v", err)
	}
	if len(gotParts) != 1 || gotParts[0] != (ScopeGenerationPartition{ScopeID: "scope-1", GenerationID: "gen-1"}) {
		t.Fatalf("visited partitions = %+v, want single merged [scope-1/gen-1]", gotParts)
	}
	// Sorted by (ObservedAt ASC, FactID ASC): t1(f-anchor, f-over), t2(f-overlap), t3(f-marker).
	wantIDs := []string{"f-anchor", "f-over", "f-overlap", "f-marker"}
	if strings.Join(gotIDs[0], ",") != strings.Join(wantIDs, ",") {
		t.Fatalf("group fact IDs = %v, want %v", gotIDs[0], wantIDs)
	}
	if stats.Rows != 4 || stats.Bytes != exactPartBytes {
		t.Fatalf("stats = %+v, want rows=4 bytes=%d (duplicate charged once, orphans excluded)", stats, exactPartBytes)
	}
	// Verify cursor advanced past page 1's orphan sentinel (scope-0, gen-0, f-orphan-2).
	if len(q.queryACalls) != 3 {
		t.Fatalf("Query A calls = %d, want 3 (orphan page + live page + eof page)", len(q.queryACalls))
	}
	if got := q.queryACalls[1].args; len(got) != 4 || got[0] != "scope-0" || got[1] != "gen-0" || got[2] != "f-orphan-2" {
		t.Fatalf("Query A cursor args after orphan page = %#v, want [scope-0 gen-0 f-orphan-2 2]", got)
	}
	if len(q.legacyCalls) != 1 {
		t.Fatalf("oversized legacy calls = %d, want 1", len(q.legacyCalls))
	}
	if terms := q.legacyCalls[0].args[0].(array.StringArray); len(terms) != 1 || terms[0] != "%"+oversized+"%" {
		t.Fatalf("oversized legacy terms = %v, want [%%%s%%]", []string(terms), oversized)
	}
}

func TestStreamAnchorScopedRelationshipFactsV2LegacyAndGuards(t *testing.T) {
	t.Parallel()

	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api"}},
	}

	// Nil visit fails fast.
	if _, err := StreamAnchorScopedRelationshipFactsByPartition(
		context.Background(), &partitionStreamFakeQueryer{ready: true}, catalog, RelationshipFactLoadBudget{}, nil,
	); err == nil {
		t.Fatal("nil visit callback must return an error")
	}

	// Empty anchors issues zero queries.
	qEmpty := &partitionStreamFakeQueryer{ready: true}
	if stats, err := StreamAnchorScopedRelationshipFactsByPartition(
		context.Background(), qEmpty, nil, RelationshipFactLoadBudget{},
		func(context.Context, ScopeGenerationPartition, []facts.Envelope) error { return nil },
	); err != nil || stats.Rows != 0 || qEmpty.readyProbes != 0 {
		t.Fatalf("empty anchors got stats=%+v err=%v probes=%d, want zero/nil/0", stats, err, qEmpty.readyProbes)
	}

	// V2 tier: keyed Query A + partition-ordered legacy Query B.
	qV2 := &partitionStreamFakeQueryer{
		v2Ready:     true,
		queryAPages: [][][]any{{contentFactRow("f-um", "s-1", "g-1", "content", `{"content_body":"kind: Application"}`)}},
		legacyPages: [][][]any{{contentFactRow("f-anc", "s-2", "g-2", "content", `{"content_body":"payments-api"}`)}},
	}
	var count int
	if _, err := StreamAnchorScopedRelationshipFactsByPartition(
		context.Background(), qV2, catalog, RelationshipFactLoadBudget{},
		func(_ context.Context, _ ScopeGenerationPartition, group []facts.Envelope) error {
			count += len(group)
			return nil
		},
	); err != nil {
		t.Fatalf("v2 stream failed: %v", err)
	}
	if count != 2 || len(qV2.queryACalls) != 1 || len(qV2.queryBKeyedCall) != 0 || len(qV2.legacyCalls) != 1 {
		t.Fatalf("v2 count=%d A=%d B=%d legacy=%d, want 2/1/0/1", count, len(qV2.queryACalls), len(qV2.queryBKeyedCall), len(qV2.legacyCalls))
	}

	// Per-page tx guards via fakePageConnProvider (legacy tier) + statement timeout mapping.
	payload := anchorPayload()
	provider := &fakePageConnProvider{
		maxQueries: defaultStreamFakeMaxQueries,
		pages: []queueFakeRows{
			{rows: [][]any{
				contentFactRow("f-1", "s-1", "g-1", "content", payload),
				contentFactRow("f-2", "s-2", "g-2", "content", payload),
			}},
			{rows: [][]any{contentFactRow("f-3", "s-3", "g-3", "content", payload)}},
		},
		registry: newFakeSnapshotRegistry(),
	}
	ctx := WithBackfillApplicationName(context.Background(), BackfillApplicationNameTargeted)
	var visited int
	stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		ctx, provider, catalog, RelationshipFactLoadBudget{}, 2,
		func(context.Context, ScopeGenerationPartition, []facts.Envelope) error {
			visited++
			return nil
		},
	)
	if err != nil {
		t.Fatalf("guarded stream failed: %v", err)
	}
	if visited != 3 || stats.Rows != 3 {
		t.Fatalf("visited=%d rows=%d, want 3/3", visited, stats.Rows)
	}
	if len(provider.txns) != 2 {
		t.Fatalf("page transactions = %d, want 2", len(provider.txns))
	}
	for _, tx := range provider.txns {
		assertPageGuards(t, tx, "300s", BackfillApplicationNameTargeted)
		if !tx.committed {
			t.Fatal("each page transaction must commit before the next page begins")
		}
	}
}

func TestStreamAnchorScopedRelationshipFactsMultiStreamMultiPartitionOrderAndVisitErrors(t *testing.T) {
	t.Parallel()

	// Direct unit check of every comparePartitionFactKey branch.
	cases := []struct {
		name string
		a, b partitionFactKey
		want int
	}{
		{"scope_lt", partitionFactKey{"s-a", "g-9", "f-9"}, partitionFactKey{"s-b", "g-1", "f-1"}, -1},
		{"scope_gt", partitionFactKey{"s-b", "g-1", "f-1"}, partitionFactKey{"s-a", "g-9", "f-9"}, 1},
		{"gen_lt", partitionFactKey{"s-a", "g-1", "f-9"}, partitionFactKey{"s-a", "g-2", "f-1"}, -1},
		{"gen_gt", partitionFactKey{"s-a", "g-2", "f-1"}, partitionFactKey{"s-a", "g-1", "f-9"}, 1},
		{"fact_lt", partitionFactKey{"s-a", "g-1", "f-1"}, partitionFactKey{"s-a", "g-1", "f-2"}, -1},
		{"fact_gt", partitionFactKey{"s-a", "g-1", "f-2"}, partitionFactKey{"s-a", "g-1", "f-1"}, 1},
		{"equal", partitionFactKey{"s-a", "g-1", "f-1"}, partitionFactKey{"s-a", "g-1", "f-1"}, 0},
	}
	for _, tc := range cases {
		if got := comparePartitionFactKey(tc.a, tc.b); got != tc.want {
			t.Fatalf("comparePartitionFactKey(%s) = %d, want %d", tc.name, got, tc.want)
		}
	}

	// End-to-end 2-stream multi-partition merge exercising scope order (< and >),
	// inverted generation order within the same scope (< and >), and fact order
	// (<, >, and == dedup) across distinct (scope_id, generation_id) pairs.
	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api"}},
	}
	payload := `{"content_path":"app.yaml","content_body":"payments-api"}`
	q := &partitionStreamFakeQueryer{
		ready: true,
		queryAPages: [][][]any{
			{
				contentFactRow("f-a9", "scope-a", "gen-9", "content", payload),
				contentFactRow("f-d1", "scope-d", "gen-1", "content", payload),
				contentFactRow("f-e2", "scope-e", "gen-2", "content", payload),
			},
			{
				contentFactRow("f-f1", "scope-f", "gen-1", "content", payload),
				contentFactRow("f-g2", "scope-g", "gen-1", "content", payload),
				contentFactRow("f-g3", "scope-g", "gen-1", "content", payload),
			},
			{
				contentFactRow("f-g5", "scope-g", "gen-1", "content", payload),
			},
		},
		queryBPages: [][][]any{
			{
				contentFactRow("f-b1", "scope-b", "gen-1", "content", payload),
				contentFactRow("f-c9", "scope-c", "gen-9", "content", payload),
				contentFactRow("f-e1", "scope-e", "gen-1", "content", payload),
			},
			{
				contentFactRow("f-f2", "scope-f", "gen-2", "content", payload),
				contentFactRow("f-g1", "scope-g", "gen-1", "content", payload),
				contentFactRow("f-g4", "scope-g", "gen-1", "content", payload),
			},
			{
				contentFactRow("f-g5", "scope-g", "gen-1", "content", payload),
			},
		},
	}

	var gotParts []ScopeGenerationPartition
	var gFactIDs []string
	stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), q, catalog, RelationshipFactLoadBudget{}, 3,
		func(_ context.Context, partition ScopeGenerationPartition, group []facts.Envelope) error {
			gotParts = append(gotParts, partition)
			if partition.ScopeID == "scope-g" {
				for _, env := range group {
					gFactIDs = append(gFactIDs, env.FactID)
				}
			}
			return nil
		},
	)
	if err != nil {
		t.Fatalf("multi-stream multi-partition merge failed: %v", err)
	}
	wantParts := []ScopeGenerationPartition{
		{ScopeID: "scope-a", GenerationID: "gen-9"},
		{ScopeID: "scope-b", GenerationID: "gen-1"},
		{ScopeID: "scope-c", GenerationID: "gen-9"},
		{ScopeID: "scope-d", GenerationID: "gen-1"},
		{ScopeID: "scope-e", GenerationID: "gen-1"},
		{ScopeID: "scope-e", GenerationID: "gen-2"},
		{ScopeID: "scope-f", GenerationID: "gen-1"},
		{ScopeID: "scope-f", GenerationID: "gen-2"},
		{ScopeID: "scope-g", GenerationID: "gen-1"},
	}
	if len(gotParts) != len(wantParts) {
		t.Fatalf("visited %d partitions (%+v), want %d (%+v)", len(gotParts), gotParts, len(wantParts), wantParts)
	}
	for i, want := range wantParts {
		if gotParts[i] != want {
			t.Fatalf("partition[%d] = %+v, want %+v", i, gotParts[i], want)
		}
	}
	if got, want := strings.Join(gFactIDs, ","), "f-g1,f-g2,f-g3,f-g4,f-g5"; got != want {
		t.Fatalf("scope-g merged fact IDs = %s, want %s", got, want)
	}
	if stats.Rows != 13 {
		t.Fatalf("stats.Rows = %d, want 13 (f-g5 deduped once)", stats.Rows)
	}

	// Non-final partition visit error aborts immediately without visiting later partitions.
	firstErr := errors.New("first partition visit failed")
	qFirstErr := &partitionStreamFakeQueryer{
		ready: true,
		queryBPages: [][][]any{{
			contentFactRow("f-1", "scope-1", "gen-1", "content", payload),
			contentFactRow("f-2", "scope-2", "gen-2", "content", payload),
		}},
	}
	visitedOnFirstErr := 0
	_, err = StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qFirstErr, catalog, RelationshipFactLoadBudget{}, 10,
		func(_ context.Context, _ ScopeGenerationPartition, _ []facts.Envelope) error {
			visitedOnFirstErr++
			return firstErr
		},
	)
	if !errors.Is(err, firstErr) || visitedOnFirstErr != 1 {
		t.Fatalf("first visit error got (err=%v, visited=%d), want (%v, 1)", err, visitedOnFirstErr, firstErr)
	}

	// Final partition visit error (flushed after stream exhaustion) must propagate verbatim.
	finalErr := errors.New("final partition visit failed")
	qFinalErr := &partitionStreamFakeQueryer{
		ready: true,
		queryBPages: [][][]any{{
			contentFactRow("f-1", "scope-1", "gen-1", "content", payload),
			contentFactRow("f-2", "scope-2", "gen-2", "content", payload),
		}},
	}
	_, err = StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qFinalErr, catalog, RelationshipFactLoadBudget{}, 10,
		func(_ context.Context, partition ScopeGenerationPartition, _ []facts.Envelope) error {
			if partition.ScopeID == "scope-2" {
				return finalErr
			}
			return nil
		},
	)
	if !errors.Is(err, finalErr) {
		t.Fatalf("final visit error got %v, want %v", err, finalErr)
	}
}

func TestStreamAnchorScopedRelationshipFactsTimeoutScopedToFetchesOnly(t *testing.T) {
	t.Parallel()

	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api"}},
	}
	payload := `{"content_path":"app.yaml","content_body":"payments-api"}`
	type callerCtxKey struct{}

	// 1. visit receives the caller's ctx (no anchorScopedOverallTimeout deadline),
	// and slow visit work exceeding fetchTimeout does NOT expire later page fetches.
	qSlowVisit := &partitionStreamFakeQueryer{
		ready: true,
		queryBPages: [][][]any{
			{contentFactRow("f-1", "scope-1", "gen-1", "content", payload)},
			{contentFactRow("f-2", "scope-2", "gen-2", "content", payload)},
		},
	}
	callerCtx := context.WithValue(context.Background(), callerCtxKey{}, "caller-marker")
	var visited []string
	_, err := streamAnchorScopedRelationshipFactsByPartitionPaged(
		callerCtx, qSlowVisit, catalog, RelationshipFactLoadBudget{}, 1, 60*time.Millisecond,
		func(visitCtx context.Context, partition ScopeGenerationPartition, _ []facts.Envelope) error {
			if _, hasDeadline := visitCtx.Deadline(); hasDeadline {
				t.Fatal("visit callback must not inherit anchorScopedOverallTimeout deadline")
			}
			if got := visitCtx.Value(callerCtxKey{}); got != "caller-marker" {
				t.Fatalf("visit callback ctx value = %v, want caller-marker", got)
			}
			visited = append(visited, partition.ScopeID)
			if partition.ScopeID == "scope-1" {
				time.Sleep(100 * time.Millisecond)
			}
			return nil
		},
	)
	if err != nil {
		t.Fatalf("slow visit should not consume page-fetch timeout, got: %v", err)
	}
	if got := strings.Join(visited, ","); got != "scope-1,scope-2" {
		t.Fatalf("visited = %s, want scope-1,scope-2", got)
	}

	// 2. visit returning context.DeadlineExceeded or context.Canceled propagates
	// directly without being wrapped as ErrRelationshipFactLoadBudgetExceeded.
	for _, wantErr := range []error{context.DeadlineExceeded, context.Canceled} {
		qVisitErr := &partitionStreamFakeQueryer{
			ready:       true,
			queryBPages: [][][]any{{contentFactRow("f-1", "scope-1", "gen-1", "content", payload)}},
		}
		_, err = streamAnchorScopedRelationshipFactsByPartitionPaged(
			context.Background(), qVisitErr, catalog, RelationshipFactLoadBudget{}, 10, anchorScopedOverallTimeout,
			func(context.Context, ScopeGenerationPartition, []facts.Envelope) error {
				return wantErr
			},
		)
		if !errors.Is(err, wantErr) {
			t.Fatalf("visit error got %v, want %v", err, wantErr)
		}
		if errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
			t.Fatalf("visit error %v must not be wrapped as ErrRelationshipFactLoadBudgetExceeded", err)
		}
	}

	// 3. Cumulative DB page-fetch time exceeding fetchTimeout DOES fail loudly
	// with ErrRelationshipFactLoadBudgetExceeded.
	qSlowFetch := &partitionStreamFakeQueryer{
		ready:      true,
		querySleep: 35 * time.Millisecond,
		queryBPages: [][][]any{
			{contentFactRow("f-1", "scope-1", "gen-1", "content", payload)},
			{contentFactRow("f-2", "scope-2", "gen-2", "content", payload)},
		},
	}
	_, err = streamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qSlowFetch, catalog, RelationshipFactLoadBudget{}, 1, 50*time.Millisecond,
		func(context.Context, ScopeGenerationPartition, []facts.Envelope) error { return nil },
	)
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("slow page fetches err = %v, want ErrRelationshipFactLoadBudgetExceeded", err)
	}

	// 4. Caller context cancellation before a page fetch propagates context.Canceled,
	// never wrapped as ErrRelationshipFactLoadBudgetExceeded.
	cancelCtx, cancel := context.WithCancel(context.Background())
	qCanceled := &partitionStreamFakeQueryer{
		ready: true,
		queryBPages: [][][]any{
			{contentFactRow("f-1", "scope-1", "gen-1", "content", payload)},
			{contentFactRow("f-2", "scope-2", "gen-2", "content", payload)},
		},
	}
	_, err = streamAnchorScopedRelationshipFactsByPartitionPaged(
		cancelCtx, qCanceled, catalog, RelationshipFactLoadBudget{}, 1, anchorScopedOverallTimeout,
		func(_ context.Context, partition ScopeGenerationPartition, _ []facts.Envelope) error {
			if partition.ScopeID == "scope-1" {
				cancel()
			}
			return nil
		},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled caller ctx err = %v, want context.Canceled", err)
	}
	if errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("canceled caller ctx err = %v must not map to ErrRelationshipFactLoadBudgetExceeded", err)
	}
}

// TestStreamAnchorScopedRelationshipFactsFailureStatsCountAllScannedRows pins
// the failure-path stats contract (#12941): when a page fetch or cross-stream
// merge breaches the per-partition byte budget, stats.Rows and stats.Bytes must
// include earlier partitions on the failed page and unconsumed buffered rows
// already scanned from sibling streams, not just the breaching partition.
func TestStreamAnchorScopedRelationshipFactsFailureStatsCountAllScannedRows(t *testing.T) {
	t.Parallel()

	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_shared", Aliases: []string{"repository:r_shared", "shared-lib"}},
	}
	payload := `{"content_path":"app.yaml","content_body":"shared-lib"}`
	rowBytes := int64(len(payload))
	budget := RelationshipFactLoadBudget{MaxBytes: rowBytes}

	// Case 1: Stream A has scope-a (already merged) and scope-z (still buffered
	// unconsumed) when Stream B finishes page 1 (scope-b, merged) and fetches
	// page 2 containing scope-c (1 row, fits) followed by scope-d (2 rows,
	// breaches on the 2nd row). Total scanned rows:
	// 1 (scope-a) + 1 (scope-b) + 1 (scope-z buffered) + 1 (scope-c on failed page) + 2 (scope-d) = 6.
	qMidPage := &partitionStreamFakeQueryer{
		ready: true,
		queryAPages: [][][]any{
			{
				contentFactRow("f-a1", "scope-a", "gen-a", "content", payload),
				contentFactRow("f-z1", "scope-z", "gen-z", "content", payload),
			},
		},
		queryBPages: [][][]any{
			{
				contentFactRow("f-b0", "scope-b", "gen-b", "content", payload),
			},
			{
				contentFactRow("f-c1", "scope-c", "gen-c", "content", payload),
				contentFactRow("f-d1", "scope-d", "gen-d", "content", payload),
				contentFactRow("f-d2", "scope-d", "gen-d", "content", payload),
				{"f-d3-must-not-scan"},
			},
		},
	}
	stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qMidPage, catalog, budget, 1,
		func(context.Context, ScopeGenerationPartition, []facts.Envelope) error { return nil },
	)
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("mid-page breach err = %v, want ErrRelationshipFactLoadBudgetExceeded", err)
	}
	if !strings.Contains(err.Error(), "scope-d/gen-d") {
		t.Fatalf("mid-page breach err = %v, want partition scope-d/gen-d", err)
	}
	if stats.Rows != 6 || stats.Bytes != 6*rowBytes {
		t.Fatalf("mid-page breach stats = %+v, want rows=6 bytes=%d", stats, 6*rowBytes)
	}

	// Case 2: Cross-stream merge breach while both streams still hold buffered
	// unconsumed rows for later partitions.
	qCrossBuffered := &partitionStreamFakeQueryer{
		ready: true,
		queryAPages: [][][]any{
			{
				contentFactRow("f-1a", "scope-combo", "gen-1", "content", payload),
				contentFactRow("f-2a", "scope-later-a", "gen-2", "content", payload),
			},
		},
		queryBPages: [][][]any{
			{
				contentFactRow("f-1b", "scope-combo", "gen-1", "content", payload),
				contentFactRow("f-2b", "scope-later-b", "gen-2", "content", payload),
			},
		},
	}
	stats, err = StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), qCrossBuffered, catalog, budget, 10,
		func(context.Context, ScopeGenerationPartition, []facts.Envelope) error { return nil },
	)
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("cross-stream buffered breach err = %v, want ErrRelationshipFactLoadBudgetExceeded", err)
	}
	if !strings.Contains(err.Error(), "scope-combo/gen-1") {
		t.Fatalf("cross-stream buffered breach err = %v, want partition scope-combo/gen-1", err)
	}
	if stats.Rows != 4 || stats.Bytes != 4*rowBytes {
		t.Fatalf("cross-stream buffered breach stats = %+v, want rows=4 bytes=%d", stats, 4*rowBytes)
	}
}
