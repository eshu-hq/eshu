// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package commitfacts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// inMemoryPlaneClient returns a ClaimPlaneClient backed by an in-memory
// RoundTripper so benchmarks and hermetic convergence tests run without
// binding loopback sockets.
func inMemoryPlaneClient() *claimplane.ClaimPlaneClient {
	client := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader([]byte(`{"ok":true}`))),
			}, nil
		}),
	}
	return claimplane.NewClaimPlaneClient("http://claim-plane.test", client)
}

// idempotentRouterCommitter models Postgres generation-id deduplication on
// CommitClaimedScopeGeneration: repeated deliveries of the same generation
// converge to one durable write while remaining idempotent.
type idempotentRouterCommitter struct {
	mu          sync.Mutex
	attempts    int
	persisted   map[string]int
	lastFactLen int
}

func (c *idempotentRouterCommitter) ClaimPlaneFenced() bool { return true }

func (c *idempotentRouterCommitter) CommitScopeGeneration(
	context.Context,
	scope.IngestionScope,
	scope.ScopeGeneration,
	<-chan facts.Envelope,
) error {
	return errors.New("generic commit should not be used")
}

func (c *idempotentRouterCommitter) CommitClaimedScopeGeneration(
	_ context.Context,
	_ workflow.ClaimMutation,
	_ scope.IngestionScope,
	generation scope.ScopeGeneration,
	factStream <-chan facts.Envelope,
) error {
	count := 0
	for range factStream {
		count++
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.attempts++
	c.lastFactLen = count
	if c.persisted == nil {
		c.persisted = make(map[string]int)
	}
	if _, seen := c.persisted[generation.GenerationID]; !seen {
		c.persisted[generation.GenerationID] = count
	}
	return nil
}

// TestCommitRouterDuplicateDeliveryConverges proves that re-delivering the
// exact same CommitClaimFacts envelope (identical idempotency_key and
// generation_id) through CommitRouter routes to the same instance handler,
// returns HTTP 200 on both deliveries, converges to a single persisted
// generation, and leaves sibling handlers untouched.
func TestCommitRouterDuplicateDeliveryConverges(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 7, 12, 0, 0, 0, time.UTC)
	alphaCommitter := &idempotentRouterCommitter{}
	betaCommitter := &idempotentRouterCommitter{}

	newHandler := func(instanceID string, committer *idempotentRouterCommitter) *CommitHandler {
		t.Helper()
		h, err := NewCommitHandler(CommitHandlerConfig{
			Manifest:            commitTestManifest(),
			SourceSystem:        "git",
			ScopeKind:           scope.KindRepository,
			CollectorInstanceID: instanceID,
			ControlStore:        inMemoryPlaneClient(),
			Committer:           committer,
			Clock:               func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewCommitHandler(%q) error = %v", instanceID, err)
		}
		return h
	}

	router := mustNewCommitRouter(t, map[string]*CommitHandler{
		"alpha-instance": newHandler("alpha-instance", alphaCommitter),
		"beta-instance":  newHandler("beta-instance", betaCommitter),
	})
	mux := NewCommitClaimFactsRouterMux(router)
	body := commitRouterBodyFor(t, now, "alpha-instance", "git")

	for attempt := 1; attempt <= 2; attempt++ {
		rec := commitHandlerPost(t, mux, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d status = %d, want 200 (body=%q)", attempt, rec.Code, rec.Body.String())
		}
	}

	if alphaCommitter.attempts != 2 {
		t.Fatalf("alpha commit attempts = %d, want 2", alphaCommitter.attempts)
	}
	if len(alphaCommitter.persisted) != 1 {
		t.Fatalf("alpha persisted distinct generations = %d, want 1 (converged)", len(alphaCommitter.persisted))
	}
	if betaCommitter.attempts != 0 {
		t.Fatalf("beta commit attempts = %d, want 0 (no cross-instance bleed)", betaCommitter.attempts)
	}
}

func buildRouterBenchBody(b *testing.B, now time.Time, instanceID string, factCount int) []byte {
	b.Helper()
	workItem := commitTestWorkItem()
	workItem.CollectorInstanceID = instanceID
	workItem.SourceSystem = "git"
	_, mutation := commitHandlerPlanned(now)
	baseFact := commitCapFact(workItem)
	factList := make([]sdkcollector.Fact, factCount)
	for i := range factList {
		factList[i] = baseFact
	}
	result := commitHandlerResult(workItem, factList...)
	rawResult, err := json.Marshal(result)
	if err != nil {
		b.Fatalf("marshal bench result: %v", err)
	}
	wire := workflowv1.CommitClaimFactsRequest{
		ClaimMutation: workflowv1.ClaimMutation{
			WorkItemID:    mutation.WorkItemID,
			ClaimID:       mutation.ClaimID,
			FencingToken:  mutation.FencingToken,
			OwnerID:       mutation.OwnerID,
			ObservedAt:    mutation.ObservedAt,
			LeaseDuration: mutation.LeaseDuration,
		},
		IdempotencyKey: "bench-idempotency-key",
		ScopeID:        mutation.ScopeID,
		SourceRunID:    mutation.SourceRunID,
		GenerationID:   mutation.GenerationID,
		ResultJSON:     rawResult,
	}
	body, err := json.Marshal(wire)
	if err != nil {
		b.Fatalf("marshal bench wire: %v", err)
	}
	return body
}

// BenchmarkCommitRouterVsDirectHandler measures the per-request overhead of
// CommitRouter (one claim.instance_id probe plus immutable map lookup) vs
// serving CommitHandler directly across 1-fact and 500-fact envelopes.
func BenchmarkCommitRouterVsDirectHandler(b *testing.B) {
	now := time.Date(2026, time.November, 7, 12, 0, 0, 0, time.UTC)
	committer := &commitRouterSafeCommitter{}
	handler, err := NewCommitHandler(CommitHandlerConfig{
		Manifest:            commitTestManifest(),
		SourceSystem:        "git",
		ScopeKind:           scope.KindRepository,
		CollectorInstanceID: "alpha-instance",
		ControlStore:        inMemoryPlaneClient(),
		Committer:           committer,
		Clock:               func() time.Time { return now },
	})
	if err != nil {
		b.Fatalf("NewCommitHandler: %v", err)
	}
	router, err := NewCommitRouter(map[string]*CommitHandler{
		"alpha-instance": handler,
	})
	if err != nil {
		b.Fatalf("NewCommitRouter: %v", err)
	}

	for _, tc := range []struct {
		name      string
		factCount int
	}{
		{"small_1_fact", 1},
		{"large_500_facts", 500},
	} {
		body := buildRouterBenchBody(b, now, "alpha-instance", tc.factCount)
		b.Run(tc.name+"/direct_handler", func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				req := httptest.NewRequest(http.MethodPost, CommitClaimFactsRoutePath(), bytes.NewReader(body))
				req.Header.Set(workflowv1.VersionHeader, "1")
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					b.Fatalf("direct status = %d", rec.Code)
				}
			}
		})
		b.Run(tc.name+"/commit_router", func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				req := httptest.NewRequest(http.MethodPost, CommitClaimFactsRoutePath(), bytes.NewReader(body))
				req.Header.Set(workflowv1.VersionHeader, "1")
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					b.Fatalf("router status = %d", rec.Code)
				}
			}
		})
	}
}
