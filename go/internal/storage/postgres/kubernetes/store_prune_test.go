// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

// pruneMarker matches every prune statement shape.
const pruneMarker = "NOT (object_id = ANY($3::text[]))"

// generationAwarePrune is the generation-aware prune predicate upserts
// and tombstones use, bound by ($4 generation_id, $5 token, $6 watermark).
var generationAwarePrune = fenced.WinsSQL("generation_id", "fencing_token", "observed_at", "$4", "$5", "$6", false)

func lastPrune(t *testing.T, fake *fakeTxDB) (string, []any) {
	t.Helper()
	for i := len(fake.execs) - 1; i >= 0; i-- {
		if strings.Contains(fake.execs[i], pruneMarker) {
			return fake.execs[i], fake.execArgs[i]
		}
	}
	t.Fatalf("no prune executed: %v", fake.execs)
	return "", nil
}

func TestPruneUsesGenerationAwareFencePredicate(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{affected: map[string]int64{pruneMarker: 2}}
	write := baseWrite()
	write.Complete = true
	write.FencingToken = 6
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	query, args := lastPrune(t, fake)
	if !strings.Contains(query, generationAwarePrune) {
		t.Fatalf("prune SQL = %q, want generation-aware predicate %q", query, generationAwarePrune)
	}
	if args[3] != "gen-2" || args[4] != int64(6) {
		t.Fatalf("prune fence args = %v, want generation gen-2 token 6", args)
	}
	if result.Pruned != 2 || result.PruneFenceSource != PruneFenceSourceWrite {
		t.Fatalf("result = %+v, want pruned=2 fence source %q", result, PruneFenceSourceWrite)
	}
}

// An empty complete generation carries no envelope token. The store resolves
// the generation's fence from generation_commit_fences instead of bounding
// the prune by token 0, which would keep every fenced prior row.
func TestEmptyCompletePruneResolvesCommitFence(t *testing.T) {
	t.Parallel()
	watermark := time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC)
	fake := &fakeTxDB{
		affected:  map[string]int64{pruneMarker: 4},
		watermark: []time.Time{watermark},
		fence:     []sql.NullInt64{{Int64: 9, Valid: true}},
	}
	write := baseWrite()
	write.Objects, write.Complete, write.HasFencingToken = nil, true, false
	write.PruneWatermark = time.Time{}
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	query, args := lastPrune(t, fake)
	if !strings.Contains(query, generationAwarePrune) || args[4] != int64(9) {
		t.Fatalf("prune = %q args=%v, want generation-aware bound at fence token 9", query, args)
	}
	if got, _ := args[5].(time.Time); !got.Equal(watermark) {
		t.Fatalf("prune watermark = %v, want %v", args[5], watermark)
	}
	if result.Pruned != 4 || result.PruneStatus != PruneStatusApplied || result.PruneFenceSource != PruneFenceSourceCommitFence {
		t.Fatalf("result = %+v, want pruned=4 applied via commit fence", result)
	}
}

// With no envelope token and no commit fence, the generation (already active
// under the cluster lock) prunes by its watermark alone; a token bound of 0
// would keep every fenced prior row.
func TestEmptyCompletePruneWithoutFenceUsesWatermarkOnly(t *testing.T) {
	t.Parallel()
	watermark := time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC)
	fake := &fakeTxDB{
		affected:  map[string]int64{pruneMarker: 5},
		watermark: []time.Time{watermark},
		active:    []sql.NullString{{String: "gen-2", Valid: true}},
	}
	write := baseWrite()
	write.Objects, write.Complete, write.HasFencingToken = nil, true, false
	write.PruneWatermark = time.Time{}
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	query, args := lastPrune(t, fake)
	if strings.Contains(query, "fencing_token") {
		t.Fatalf("watermark-only prune carries a token bound: %q", query)
	}
	if len(args) != 4 {
		t.Fatalf("watermark-only prune args = %v, want scope, cluster, ids, watermark", args)
	}
	if got, _ := args[3].(time.Time); !got.Equal(watermark) {
		t.Fatalf("prune watermark = %v, want %v", args[3], watermark)
	}
	if result.Pruned != 5 || result.PruneFenceSource != PruneFenceSourceWatermarkOnly {
		t.Fatalf("result = %+v, want pruned=5 watermark-only", result)
	}
}

func TestPartialWriteReportsNoFenceSource(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{}
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), baseWrite())
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	if result.PruneFenceSource != "" {
		t.Fatalf("partial write fence source = %q, want empty", result.PruneFenceSource)
	}
	for _, q := range fake.queries {
		if strings.Contains(q, "generation_commit_fences") {
			t.Fatal("partial write read generation_commit_fences")
		}
	}
}

// Driver iteration errors keep their cause and gain the failing step.
func TestActiveGenerationRowsErrIsWrapped(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("driver iteration failed")
	fake := &fakeTxDB{rowsErr: sentinel}
	_, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), baseWrite())
	if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), "active generation") {
		t.Fatalf("err = %v, want wrapped sentinel naming the active generation read", err)
	}
}

// Without a token bound, the watermark-only prune requires the generation to
// be the scope's recorded active generation. With no active generation
// recorded, a late empty retry could otherwise prune a newer generation's
// rows whose observed_at is earlier than its watermark.
func TestWatermarkOnlyPruneRequiresActiveGeneration(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{watermark: []time.Time{time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC)}}
	write := baseWrite()
	write.Objects, write.Complete, write.HasFencingToken = nil, true, false
	write.PruneWatermark = time.Time{}
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	if strings.Contains(strings.Join(fake.execs, "\n"), "DELETE") {
		t.Fatalf("unfenced prune ran without a recorded active generation: %v", fake.execs)
	}
	if result.PruneStatus != PruneStatusNotActive || result.Pruned != 0 {
		t.Fatalf("result = %+v, want prune status %q", result, PruneStatusNotActive)
	}
}

// An explicit positive FencingToken is never discarded because the caller
// left HasFencingToken unset: it bounds the prune, so the store never widens
// it to the commit fence or the watermark-only shape.
func TestPositiveFencingTokenWithoutFlagBoundsPrune(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{
		affected: map[string]int64{pruneMarker: 1},
		active:   []sql.NullString{{String: "gen-2", Valid: true}},
	}
	write := baseWrite()
	write.Complete, write.FencingToken, write.HasFencingToken = true, 99, false
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	query, args := lastPrune(t, fake)
	if !strings.Contains(query, generationAwarePrune) || args[4] != int64(99) {
		t.Fatalf("prune = %q args=%v, want generation-aware bound at token 99", query, args)
	}
	if result.PruneFenceSource != PruneFenceSourceWrite {
		t.Fatalf("result = %+v, want fence source %q", result, PruneFenceSourceWrite)
	}
}

func TestPartialWriteWithPruneKindsPrunesOnlyNamedKinds(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{affected: map[string]int64{pruneMarker: 3}}
	write := baseWrite()
	write.Complete = false
	write.FencingToken = 6
	write.PruneKinds = []string{"Pod", " Deployment ", "Pod", "", "  "}
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	query, args := lastPrune(t, fake)
	if !strings.Contains(query, generationAwarePrune) || !strings.Contains(query, "kind = ANY($7::text[])") {
		t.Fatalf("partial prune SQL = %q, want generation-aware predicate + kind = ANY($7::text[])", query)
	}
	if len(args) != 7 {
		t.Fatalf("partial prune args len = %d, want 7", len(args))
	}
	gotKinds, ok := args[6].(array.StringArray)
	if !ok || !slices.Equal([]string(gotKinds), []string{"Deployment", "Pod"}) {
		t.Fatalf("partial prune kinds arg = %#v, want [Deployment Pod]", args[6])
	}
	if result.Pruned != 3 || result.PruneStatus != PruneStatusPartialApplied || result.PruneFenceSource != PruneFenceSourceWrite {
		t.Fatalf("result = %+v, want pruned=3 status=%q source=%q", result, PruneStatusPartialApplied, PruneFenceSourceWrite)
	}
}

func TestPartialWriteWithBlankOnlyPruneKindsSkipsPrune(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{}
	write := baseWrite()
	write.Complete = false
	write.PruneKinds = []string{"", "   "}
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	if strings.Contains(strings.Join(fake.execs, "\n"), "DELETE") {
		t.Fatalf("blank-only PruneKinds ran DELETE: %v", fake.execs)
	}
	if result.PruneStatus != PruneStatusNotComplete || result.PruneFenceSource != "" {
		t.Fatalf("result = %+v, want not_complete and empty fence source", result)
	}
}

func TestCompleteWriteIgnoresPruneKinds(t *testing.T) {
	t.Parallel()
	fake := &fakeTxDB{affected: map[string]int64{pruneMarker: 2}}
	write := baseWrite()
	write.Complete = true
	write.PruneKinds = []string{"Pod"}
	result, err := NewStore(fake).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("ReplaceClusterGeneration: %v", err)
	}
	query, _ := lastPrune(t, fake)
	if strings.Contains(query, "kind = ANY") {
		t.Fatalf("complete write restricted prune by kind: %q", query)
	}
	if result.PruneStatus != PruneStatusApplied {
		t.Fatalf("result = %+v, want status=%q", result, PruneStatusApplied)
	}
}

func TestPartialPruneWatermarkOnlyRequiresActiveGeneration(t *testing.T) {
	t.Parallel()
	watermark := time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC)

	// Without active generation recorded, watermark-only partial prune skips.
	fakeInactive := &fakeTxDB{watermark: []time.Time{watermark}}
	write := baseWrite()
	write.Objects, write.Complete, write.HasFencingToken = nil, false, false
	write.FencingToken = 0
	write.PruneWatermark = time.Time{}
	write.PruneKinds = []string{"Pod"}
	res, err := NewStore(fakeInactive).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("inactive ReplaceClusterGeneration: %v", err)
	}
	if res.PruneStatus != PruneStatusNotActive || strings.Contains(strings.Join(fakeInactive.execs, "\n"), "DELETE") {
		t.Fatalf("inactive partial watermark prune = %+v execs=%v, want not_active with no DELETE", res, fakeInactive.execs)
	}

	// With active generation matching, watermark-only partial prune runs with kind = ANY($5::text[]).
	fakeActive := &fakeTxDB{
		affected:  map[string]int64{pruneMarker: 2},
		watermark: []time.Time{watermark},
		active:    []sql.NullString{{String: "gen-2", Valid: true}},
	}
	res, err = NewStore(fakeActive).ReplaceClusterGeneration(context.Background(), write)
	if err != nil {
		t.Fatalf("active ReplaceClusterGeneration: %v", err)
	}
	query, args := lastPrune(t, fakeActive)
	if !strings.Contains(query, "kind = ANY($5::text[])") || len(args) != 5 {
		t.Fatalf("active partial watermark prune SQL=%q args=%v, want kind=ANY($5) with 5 args", query, args)
	}
	if res.Pruned != 2 || res.PruneStatus != PruneStatusPartialApplied || res.PruneFenceSource != PruneFenceSourceWatermarkOnly {
		t.Fatalf("active partial watermark prune = %+v, want pruned=2 partial_applied watermark_only", res)
	}
}
