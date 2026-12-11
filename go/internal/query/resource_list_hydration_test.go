// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// cloudResourceStageBarrierWait bounds how long one stage waits for its
// sibling; a sequential handler never lets the sibling start, so it times out.
const cloudResourceStageBarrierWait = 2 * time.Second

// barrierCloudGraph answers the page hydration read after waiting on
// enrichmentStarted, and any other read (graph ownership) directly.
type barrierCloudGraph struct {
	rows              []map[string]any
	err               error
	hydrationStarted  chan struct{}
	enrichmentStarted chan struct{}
	waitForEnrichment bool
}

func (g *barrierCloudGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	if !strings.Contains(cypher, "MATCH (n:CloudResource)\n\t\tWHERE n.uid IN $uids") {
		return nil, nil
	}
	close(g.hydrationStarted)
	if g.waitForEnrichment {
		select {
		case <-g.enrichmentStarted:
		case <-time.After(cloudResourceStageBarrierWait):
			return nil, errors.New("graph hydration did not overlap enrichment")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if g.err != nil {
		return nil, g.err
	}
	return (&stubCloudGraphQuery{rows: g.rows}).Run(ctx, cypher, params)
}

func (g *barrierCloudGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, errors.New("RunSingle not used by cloud resources")
}

// barrierEnrichmentStore signals enrichmentStarted and waits for the
// hydration read to start (or for its context to be cancelled) before
// answering.
type barrierEnrichmentStore struct {
	stubCloudResourceListStore
	graph           *barrierCloudGraph
	enrichment      map[string]CloudResourceEnrichment
	err             error
	waitForGraph    bool
	waitForCancel   bool
	observedCancel  atomic.Bool
	enrichmentCalls atomic.Int32
}

func (s *barrierEnrichmentStore) EnrichCloudResources(
	ctx context.Context, _ []CloudResourceListIdentity, _ bool, _ []string, _ []string,
) (map[string]CloudResourceEnrichment, error) {
	s.enrichmentCalls.Add(1)
	close(s.graph.enrichmentStarted)
	if s.waitForGraph {
		select {
		case <-s.graph.hydrationStarted:
		case <-time.After(cloudResourceStageBarrierWait):
			return nil, errors.New("enrichment did not overlap graph hydration")
		}
	}
	if s.waitForCancel {
		select {
		case <-ctx.Done():
			s.observedCancel.Store(true)
			return nil, ctx.Err()
		case <-time.After(cloudResourceStageBarrierWait):
			return nil, errors.New("enrichment was not cancelled after the graph read failed")
		}
	}
	if s.err != nil {
		return nil, s.err
	}
	return s.enrichment, nil
}

func newBarrierCloudFixture() (*barrierCloudGraph, *barrierEnrichmentStore) {
	graph := &barrierCloudGraph{
		rows:              []map[string]any{cloudRowWithUID("a1", "aws_iam_role", "role-a")},
		hydrationStarted:  make(chan struct{}),
		enrichmentStarted: make(chan struct{}),
	}
	store := &barrierEnrichmentStore{
		stubCloudResourceListStore: stubCloudResourceListStore{rows: []CloudResourceListIdentity{{UID: "a1", ResourceType: "aws_iam_role"}}},
		graph:                      graph,
		enrichment:                 map[string]CloudResourceEnrichment{"a1": {OwningRepoID: "repository:infra", ManagementOrigin: "declared"}},
	}
	return graph, store
}

// TestListCloudResourcesHydratesGraphAndEnrichmentConcurrently pins #12489:
// the Neo4j page hydration and the Postgres enrichment both depend only on
// the selected identities, so they overlap. Each stub waits for the other to
// start; a sequential handler would let neither finish in time.
func TestListCloudResourcesHydratesGraphAndEnrichmentConcurrently(t *testing.T) {
	t.Parallel()

	graph, store := newBarrierCloudFixture()
	graph.waitForEnrichment = true
	store.waitForGraph = true
	w := httptest.NewRecorder()
	newPagedCloudHandler(graph, store).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources", nil))
	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	first := decodeCloudBody(t, w)["resources"].([]any)[0].(map[string]any)
	if got, want := first["owning_repo_id"], "repository:infra"; got != want {
		t.Fatalf("owning_repo_id = %v, want %v (enrichment must still merge)", got, want)
	}
}

// TestListCloudResourcesConcurrentStageErrorPrecedence pins the failure
// contract of the overlapped stages: a graph hydration failure wins (as when
// the stages ran in order and enrichment never started) and cancels the
// in-flight enrichment; an enrichment failure alone reports the store
// failure.
func TestListCloudResourcesConcurrentStageErrorPrecedence(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name          string
		graphErr      error
		enrichErr     error
		waitForCancel bool
		wantMessage   string
	}{
		{name: "graph fails, enrichment cancelled", graphErr: errors.New("neo4j down"), waitForCancel: true, wantMessage: cloudResourceGraphHydrationFailedMessage},
		{name: "both fail", graphErr: errors.New("neo4j down"), enrichErr: errors.New("postgres down"), wantMessage: cloudResourceGraphHydrationFailedMessage},
		{name: "enrichment fails", enrichErr: errors.New("postgres down"), wantMessage: cloudResourcePageSelectionFailedMessage},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			graph, store := newBarrierCloudFixture()
			graph.err = tc.graphErr
			store.err = tc.enrichErr
			store.waitForCancel = tc.waitForCancel
			w := httptest.NewRecorder()
			newPagedCloudHandler(graph, store).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources", nil))
			if got, want := w.Code, http.StatusInternalServerError; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
			}
			if body := w.Body.String(); !strings.Contains(body, tc.wantMessage) {
				t.Fatalf("body = %s, want message %q", body, tc.wantMessage)
			}
			if tc.waitForCancel && !store.observedCancel.Load() {
				t.Fatal("graph failure did not cancel the in-flight enrichment")
			}
			if got := store.enrichmentCalls.Load(); got != 1 {
				t.Fatalf("enrichment calls = %d, want 1", got)
			}
		})
	}
}
