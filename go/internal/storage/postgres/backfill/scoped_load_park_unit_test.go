// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestSortedParkDeterministicOrder pins that sortedPark returns nil for an
// empty set and orders partitions deterministically by (ScopeID, GenerationID).
func TestSortedParkDeterministicOrder(t *testing.T) {
	if got := sortedPark(nil); got != nil {
		t.Fatalf("sortedPark(nil) = %+v, want nil", got)
	}
	if got := sortedPark(map[ScopeGenerationPartition]struct{}{}); got != nil {
		t.Fatalf("sortedPark(empty) = %+v, want nil", got)
	}

	input := map[ScopeGenerationPartition]struct{}{
		{ScopeID: "scope-b", GenerationID: "gen-2"}: {},
		{ScopeID: "scope-a", GenerationID: "gen-2"}: {},
		{ScopeID: "scope-a", GenerationID: "gen-1"}: {},
		{ScopeID: "scope-b", GenerationID: "gen-1"}: {},
	}
	got := sortedPark(input)
	want := []ScopeGenerationPartition{
		{ScopeID: "scope-a", GenerationID: "gen-1"},
		{ScopeID: "scope-a", GenerationID: "gen-2"},
		{ScopeID: "scope-b", GenerationID: "gen-1"},
		{ScopeID: "scope-b", GenerationID: "gen-2"},
	}
	if got == nil || !reflect.DeepEqual(got.Partitions, want) {
		t.Fatalf("sortedPark() = %+v, want %+v", got, want)
	}
}

type partitionListFailQueryer struct {
	err error
}

func (q partitionListFailQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	return nil, q.err
}

// TestLoadDeferredAnchorScopedWrapsPartitionListError pins that a partition
// listing failure in loadDeferredAnchorScopedRelationshipFacts preserves the
// underlying sentinel via %w.
func TestLoadDeferredAnchorScopedWrapsPartitionListError(t *testing.T) {
	sentinel := errors.New("partition listing failed")
	catalog := []relationships.CatalogEntry{
		{RepoID: "repo-a", Aliases: []string{"repo-a", "service-a"}},
	}
	store := Store{}
	_, _, _, _, err := store.LoadDeferredAnchorScopedRelationshipFacts(
		context.Background(),
		partitionListFailQueryer{err: sentinel},
		catalog,
		nil,
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("LoadDeferredAnchorScopedRelationshipFacts() err = %v, want errors.Is(_, %v)", err, sentinel)
	}
}
