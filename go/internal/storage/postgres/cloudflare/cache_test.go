// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"context"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// primedCacheStore returns a store whose cache already holds facts endpoint
// rows, so every later LoadOriginCandidates call is a cache hit that only reads
// the (stubbed) watermark.
func primedCacheStore(t *testing.T, facts int) *OriginCandidateStore {
	t.Helper()
	observed := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	payload := []byte(`{"resource_type":"aws_cloudfront_distribution","arn":"arn:aws:cloudfront::1:distribution/E1"}`)
	rows := make([][]any, facts)
	for i := range rows {
		rows[i] = []any{fmt.Sprintf("f-%05d", i), "aws:1:us-east-1:cloudfront", "g-1", "aws_resource", payload, observed}
	}
	store := NewOriginCandidateStore(&queryDispatchStub{fn: func(query string) db.Rows {
		if strings.Contains(query, "AS watermark") {
			return &stubRows{data: [][]any{{"1|aws:1:us-east-1:cloudfront=g-1"}}}
		}
		return &stubRows{data: rows}
	}})
	store.now = func() time.Time { return observed }
	if _, err := store.LoadOriginCandidates(context.Background()); err != nil {
		t.Fatalf("prime cache: %v", err)
	}
	return store
}

// cacheHitCost returns the average heap allocations and bytes of one cache hit.
func cacheHitCost(t *testing.T, store *OriginCandidateStore) (allocs float64, bytes uint64) {
	t.Helper()
	const runs = 100
	hit := func() {
		if _, err := store.LoadOriginCandidates(context.Background()); err != nil {
			t.Fatalf("cache hit: %v", err)
		}
	}
	allocs = testing.AllocsPerRun(runs, hit)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range runs {
		hit()
	}
	runtime.ReadMemStats(&after)
	return allocs, (after.TotalAlloc - before.TotalAlloc) / runs
}

// The cache hands one snapshot to every caller, which is only safe while nothing
// a caller receives can be written through. A []byte, slice, map, or pointer
// field, or an exported list field, would reopen cache poisoning.
func TestOriginCandidateTypesShareNoWritableMemory(t *testing.T) {
	t.Parallel()

	fact := reflect.TypeFor[OriginCandidateFact]()
	for i := range fact.NumField() {
		field := fact.Field(i)
		if field.Type.Kind() != reflect.String && field.Type != reflect.TypeFor[time.Time]() {
			t.Errorf("OriginCandidateFact.%s is %s: only strings and time.Time are safe to share", field.Name, field.Type)
		}
	}
	set := reflect.TypeFor[OriginCandidateSet]()
	for i := range set.NumField() {
		field := set.Field(i)
		if field.Type.Kind() != reflect.Bool && field.Type != reflect.TypeFor[OriginCandidateFacts]() {
			t.Errorf("OriginCandidateSet.%s is %s: only bools and OriginCandidateFacts are safe to share", field.Name, field.Type)
		}
	}
	list := reflect.TypeFor[OriginCandidateFacts]()
	for i := range list.NumField() {
		if field := list.Field(i); field.IsExported() {
			t.Errorf("OriginCandidateFacts.%s is exported: the cached backing array must stay private", field.Name)
		}
	}
	// A new method could hand out the backing array (for example an Items()
	// []OriginCandidateFact accessor), so the exported method set is pinned to
	// the two that only yield copies.
	for _, typ := range []reflect.Type{list, reflect.PointerTo(list)} {
		var methods []string
		for i := range typ.NumMethod() {
			methods = append(methods, typ.Method(i).Name)
		}
		if !slices.Equal(methods, []string{"All", "Len"}) {
			t.Errorf("%s exports methods %q, want only [All Len]: any other accessor must be checked for sharing the cached backing array", typ, methods)
		}
	}
}

func TestNewOriginCandidateFactsCopiesItsInput(t *testing.T) {
	t.Parallel()

	input := []OriginCandidateFact{{FactID: "a"}, {FactID: "b"}}
	list := NewOriginCandidateFacts(input...)
	input[0].FactID = "changed"

	got := slices.Collect(list.All())
	if list.Len() != 2 || len(got) != 2 || got[0].FactID != "a" || got[1].FactID != "b" {
		t.Fatalf("list = %+v (Len %d), want the two facts it was built from", got, list.Len())
	}
}

// A cache hit must cost the same whatever the cached set holds: copying it made
// every hit scale with the number of facts (eshu#12547). Not parallel, because
// the allocation counters are process-wide.
func TestOriginCandidateStoreCacheHitCostDoesNotScaleWithCachedFacts(t *testing.T) {
	smallAllocs, smallBytes := cacheHitCost(t, primedCacheStore(t, 1))
	largeAllocs, largeBytes := cacheHitCost(t, primedCacheStore(t, 2000))

	if largeAllocs > smallAllocs+2 {
		t.Errorf("cache hit allocations grow with cached facts: 1 fact=%.0f, 2000 facts=%.0f", smallAllocs, largeAllocs)
	}
	if largeBytes > smallBytes+8*1024 {
		t.Errorf("cache hit bytes grow with cached facts: 1 fact=%d B, 2000 facts=%d B", smallBytes, largeBytes)
	}
}
