// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphowner

import (
	"context"
	"reflect"
	"testing"
)

type stubCloudflareGraphTarget struct {
	propRows        []map[string]any
	edges           []map[string]any
	retractScopeIDs []string
	staleScopeID    string
	generationID    string
	evidenceSource  string
}

func (s *stubCloudflareGraphTarget) WriteCloudflareNodeProperties(_ context.Context, nodes []map[string]any, _, generationID, evidenceSource string) error {
	s.propRows = nodes
	s.generationID = generationID
	s.evidenceSource = evidenceSource
	return nil
}

func (s *stubCloudflareGraphTarget) WriteCloudflareEdges(_ context.Context, edges []map[string]any, _, generationID, evidenceSource string) error {
	s.edges = edges
	s.generationID = generationID
	s.evidenceSource = evidenceSource
	return nil
}

func (s *stubCloudflareGraphTarget) RetractCloudflareEdges(_ context.Context, scopeIDs []string, generationID, evidenceSource string) error {
	s.retractScopeIDs = scopeIDs
	s.generationID = generationID
	s.evidenceSource = evidenceSource
	return nil
}

func (s *stubCloudflareGraphTarget) RetractStaleCloudflareEdges(_ context.Context, scopeID, generationID, evidenceSource string) error {
	s.staleScopeID = scopeID
	s.generationID = generationID
	s.evidenceSource = evidenceSource
	return nil
}

func TestCloudflareGraphLockedWriterLocksUIDsOnWriteAndForwardsEdgesAndRetracts(t *testing.T) {
	t.Parallel()

	target := &stubCloudflareGraphTarget{}
	store := &fakeLockOnlyStore{}
	beginner := &fakeChunkBeginner{}
	gate := &LockOnlyGate{database: beginner, store: store}
	locked := NewCloudflareGraphLockedWriter(gate, target)

	rows := []map[string]any{{"uid": "cf-uid-2"}, {"uid": "cf-uid-1"}}
	if err := locked.WriteCloudflareNodeProperties(context.Background(), rows, "scope-1", "gen-1", "reducer/cloudflare-resource"); err != nil {
		t.Fatalf("WriteCloudflareNodeProperties() error = %v", err)
	}
	if len(store.calls) != 1 || !reflect.DeepEqual(store.calls[0], []string{"cf-uid-2", "cf-uid-1"}) {
		t.Fatalf("LockUIDs calls = %#v, want [[cf-uid-2 cf-uid-1]]", store.calls)
	}
	if !reflect.DeepEqual(target.propRows, rows) {
		t.Fatalf("propRows = %#v, want %#v", target.propRows, rows)
	}

	edges := []map[string]any{{"relationship_type": "ROUTES_TO", "source_uid": "cf-uid-1", "target_uid": "alb-1"}}
	if err := locked.WriteCloudflareEdges(context.Background(), edges, "scope-1", "gen-1", "reducer/cloudflare-resource"); err != nil {
		t.Fatalf("WriteCloudflareEdges() error = %v", err)
	}
	if len(store.calls) != 1 {
		t.Fatalf("WriteCloudflareEdges unexpectedly locked node uids: %#v", store.calls)
	}
	if !reflect.DeepEqual(target.edges, edges) {
		t.Fatalf("edges = %#v, want %#v", target.edges, edges)
	}
	if err := locked.RetractCloudflareEdges(context.Background(), []string{"scope-1"}, "gen-1", "reducer/cloudflare-resource"); err != nil {
		t.Fatalf("RetractCloudflareEdges() error = %v", err)
	}
	if err := locked.RetractStaleCloudflareEdges(context.Background(), "scope-1", "gen-2", "reducer/cloudflare-resource"); err != nil {
		t.Fatalf("RetractStaleCloudflareEdges() error = %v", err)
	}
	if len(store.calls) != 1 {
		t.Fatalf("retract methods unexpectedly locked node uids: %#v", store.calls)
	}
}

func TestCloudflareGraphLockedWriterNilGateWritesThrough(t *testing.T) {
	t.Parallel()

	target := &stubCloudflareGraphTarget{}
	locked := NewCloudflareGraphLockedWriter(nil, target)
	rows := []map[string]any{{"uid": "cf-uid-1"}}
	if err := locked.WriteCloudflareNodeProperties(context.Background(), rows, "scope-1", "gen-1", "reducer/cloudflare-resource"); err != nil {
		t.Fatalf("WriteCloudflareNodeProperties() error = %v", err)
	}
	if !reflect.DeepEqual(target.propRows, rows) {
		t.Fatalf("propRows = %#v, want %#v", target.propRows, rows)
	}
}
