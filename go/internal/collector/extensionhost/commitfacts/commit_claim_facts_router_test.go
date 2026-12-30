// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package commitfacts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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

// commitRouterSafeCommitter is a concurrency-safe fenced recording
// committer: the router dispatches in parallel, so the recording state
// the dispatch tests assert on must not race with itself.
type commitRouterSafeCommitter struct {
	mu        sync.Mutex
	calls     int
	instances []string
}

func (c *commitRouterSafeCommitter) ClaimPlaneFenced() bool { return true }

func (c *commitRouterSafeCommitter) CommitScopeGeneration(
	context.Context,
	scope.IngestionScope,
	scope.ScopeGeneration,
	<-chan facts.Envelope,
) error {
	return errors.New("generic commit should not be used")
}

func (c *commitRouterSafeCommitter) CommitClaimedScopeGeneration(
	_ context.Context,
	_ workflow.ClaimMutation,
	scopeValue scope.IngestionScope,
	_ scope.ScopeGeneration,
	factStream <-chan facts.Envelope,
) error {
	for range factStream {
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.instances = append(c.instances, scopeValue.Metadata["instance_id"])
	return nil
}

func (c *commitRouterSafeCommitter) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// commitRouterInstance wires one handler bound to instanceID against its
// own hit-counting plane stub, so a test can prove which instance a
// routed request reached (and that a refused one reached none).
type commitRouterInstance struct {
	handler   *CommitHandler
	hits      *commitHandlerPlaneHits
	committer *commitRouterSafeCommitter
	now       time.Time
}

func mustNewCommitRouterInstance(t *testing.T, instanceID, sourceSystem string) *commitRouterInstance {
	t.Helper()
	now := time.Date(2026, time.November, 7, 12, 0, 0, 0, time.UTC)
	hits := &commitHandlerPlaneHits{}
	server := commitHandlerOKPlaneStub(t, hits)
	committer := &commitRouterSafeCommitter{}
	handler, err := NewCommitHandler(CommitHandlerConfig{
		Manifest:            commitTestManifest(),
		SourceSystem:        sourceSystem,
		ScopeKind:           scope.KindRepository,
		CollectorInstanceID: instanceID,
		ControlStore:        claimplane.NewClaimPlaneClient(server.URL, server.Client()),
		Committer:           committer,
		Clock:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewCommitHandler(%q) error = %v, want nil", instanceID, err)
	}
	return &commitRouterInstance{handler: handler, hits: hits, committer: committer, now: now}
}

// commitRouterBodyFor builds one valid wire body whose result echo names
// instanceID: the fenced epoch is the shared test epoch, only the echo
// identity moves, so admission differences come from routing alone.
func commitRouterBodyFor(t *testing.T, now time.Time, instanceID, sourceSystem string) []byte {
	t.Helper()
	workItem := commitTestWorkItem()
	workItem.CollectorInstanceID = instanceID
	workItem.SourceSystem = sourceSystem
	_, mutation := commitHandlerPlanned(now)
	result := commitHandlerResult(workItem, commitCapFact(workItem))
	return commitHandlerBody(t, mutation, result)
}

func mustNewCommitRouter(t *testing.T, handlers map[string]*CommitHandler) *CommitRouter {
	t.Helper()
	router, err := NewCommitRouter(handlers)
	if err != nil {
		t.Fatalf("NewCommitRouter() error = %v, want nil", err)
	}
	return router
}

// TestNewCommitRouterRejectsInvalidMaps proves construction fails closed:
// a router that cannot prove which handler serves an instance must never
// exist to guess at request time.
func TestNewCommitRouterRejectsInvalidMaps(t *testing.T) {
	t.Parallel()

	inst := mustNewCommitRouterInstance(t, "scorecard-instance", "git")
	dupA := mustNewCommitRouterInstance(t, "alpha-instance", "git")
	dupB := mustNewCommitRouterInstance(t, "alpha-instance", "git")
	cases := map[string]map[string]*CommitHandler{
		"nil map":              nil,
		"empty map":            {},
		"blank key":            {"  ": inst.handler},
		"nil handler":          {"scorecard-instance": nil},
		"mismatched id":        {"other-instance": inst.handler},
		"duplicate after trim": {"alpha-instance": dupA.handler, " alpha-instance ": dupB.handler},
	}
	for name, handlers := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := NewCommitRouter(handlers); err == nil {
				t.Fatalf("NewCommitRouter(%s) error = nil, want fail-closed refusal", name)
			}
		})
	}
}

// TestCommitRouterRoutesToCorrectInstance proves the multi-instance
// dispatch: each echo commits through exactly the handler bound to its
// instance, and the sibling handler never probes or commits.
func TestCommitRouterRoutesToCorrectInstance(t *testing.T) {
	t.Parallel()

	alpha := mustNewCommitRouterInstance(t, "alpha-instance", "git")
	beta := mustNewCommitRouterInstance(t, "beta-instance", "git")
	router := mustNewCommitRouter(t, map[string]*CommitHandler{
		"alpha-instance": alpha.handler,
		"beta-instance":  beta.handler,
	})

	recorder := commitHandlerPost(t, router, commitRouterBodyFor(t, beta.now, "beta-instance", "git"))
	if recorder.Code != http.StatusOK {
		t.Fatalf("beta status = %d, want 200 (body %q)", recorder.Code, recorder.Body.String())
	}
	if beta.committer.callCount() != 1 || beta.hits.heartbeat.Load() != 1 {
		t.Fatalf("beta commits/probes = %d/%d, want 1/1", beta.committer.callCount(), beta.hits.heartbeat.Load())
	}
	if alpha.committer.callCount() != 0 || alpha.hits.heartbeat.Load() != 0 {
		t.Fatalf("alpha commits/probes = %d/%d, want 0/0", alpha.committer.callCount(), alpha.hits.heartbeat.Load())
	}

	recorder = commitHandlerPost(t, router, commitRouterBodyFor(t, alpha.now, "alpha-instance", "git"))
	if recorder.Code != http.StatusOK {
		t.Fatalf("alpha status = %d, want 200 (body %q)", recorder.Code, recorder.Body.String())
	}
	if alpha.committer.callCount() != 1 {
		t.Fatalf("alpha commits = %d, want 1", alpha.committer.callCount())
	}
	if beta.committer.callCount() != 1 {
		t.Fatalf("beta commits = %d, want still 1", beta.committer.callCount())
	}
}

// TestCommitRouterUnknownInstanceFailsClosed proves an echo naming an
// instance this listener never configured is refused 403 before any
// handler probes an epoch or commits a byte: there is no default route.
func TestCommitRouterUnknownInstanceFailsClosed(t *testing.T) {
	t.Parallel()

	alpha := mustNewCommitRouterInstance(t, "alpha-instance", "git")
	router := mustNewCommitRouter(t, map[string]*CommitHandler{"alpha-instance": alpha.handler})

	recorder := commitHandlerPost(t, router, commitRouterBodyFor(t, alpha.now, "rogue-instance", "git"))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body %q)", recorder.Code, recorder.Body.String())
	}
	if code := commitHandlerEnvelopeCode(t, recorder); code != workflowv1.CodeInvalid {
		t.Fatalf("envelope code = %q, want invalid (workflow.v1 defines no forbidden code)", code)
	}
	if alpha.hits.heartbeat.Load() != 0 || alpha.committer.callCount() != 0 {
		t.Fatalf("probe/commit calls = %d/%d, want 0/0", alpha.hits.heartbeat.Load(), alpha.committer.callCount())
	}
}

// TestCommitRouterMissingInstanceFailsBadRequest proves a result echo
// without a usable claim.instance_id is a malformed commit (400), never
// a guess: blank, empty, and undecodable result JSON all stop before
// routing.
func TestCommitRouterMissingInstanceFailsBadRequest(t *testing.T) {
	t.Parallel()

	alpha := mustNewCommitRouterInstance(t, "alpha-instance", "git")
	router := mustNewCommitRouter(t, map[string]*CommitHandler{"alpha-instance": alpha.handler})

	cases := map[string]func(*sdkcollector.Result){
		"blank instance": func(r *sdkcollector.Result) { r.Claim.InstanceID = "   " },
		"empty instance": func(r *sdkcollector.Result) { r.Claim.InstanceID = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, mutation := commitHandlerPlanned(alpha.now)
			result := commitHandlerResult(commitTestWorkItem(), commitCapFact(commitTestWorkItem()))
			mutate(&result)
			recorder := commitHandlerPost(t, router, commitHandlerBody(t, mutation, result))
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %q)", recorder.Code, recorder.Body.String())
			}
			if code := commitHandlerEnvelopeCode(t, recorder); code != workflowv1.CodeInvalid {
				t.Fatalf("envelope code = %q, want invalid", code)
			}
		})
	}

	t.Run("undecodable result", func(t *testing.T) {
		t.Parallel()
		_, mutation := commitHandlerPlanned(alpha.now)
		wire := workflowv1.CommitClaimFactsRequest{
			ClaimMutation: workflowv1.ClaimMutation{
				WorkItemID: mutation.WorkItemID, ClaimID: mutation.ClaimID,
				FencingToken: mutation.FencingToken, OwnerID: mutation.OwnerID,
				ObservedAt: mutation.ObservedAt, LeaseDuration: mutation.LeaseDuration,
			},
			IdempotencyKey: "commit-router-key-1",
			// Valid envelope JSON, wrong result shape: the probe cannot
			// read claim.instance_id out of an array.
			ResultJSON: json.RawMessage(`[]`),
			ScopeID:    mutation.ScopeID, SourceRunID: mutation.SourceRunID,
			GenerationID: mutation.GenerationID,
		}
		raw, err := json.Marshal(wire)
		if err != nil {
			t.Fatalf("marshal wire: %v", err)
		}
		recorder := commitHandlerPost(t, router, raw)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body %q)", recorder.Code, recorder.Body.String())
		}
		if code := commitHandlerEnvelopeCode(t, recorder); code != workflowv1.CodeInvalid {
			t.Fatalf("envelope code = %q, want invalid", code)
		}
	})

	if alpha.hits.heartbeat.Load() != 0 || alpha.committer.callCount() != 0 {
		t.Fatalf("probe/commit calls = %d/%d, want 0/0", alpha.hits.heartbeat.Load(), alpha.committer.callCount())
	}
}

// TestCommitRouterNeverFallsThroughOnRefusal proves the cross-instance
// spoofing guard: an echo naming beta but carrying alpha's source system
// is refused by beta's admission, and the router never retries it
// against alpha, where the source system would have matched.
func TestCommitRouterNeverFallsThroughOnRefusal(t *testing.T) {
	t.Parallel()

	alpha := mustNewCommitRouterInstance(t, "alpha-instance", "git")
	beta := mustNewCommitRouterInstance(t, "beta-instance", "terraform-bucket")
	router := mustNewCommitRouter(t, map[string]*CommitHandler{
		"alpha-instance": alpha.handler,
		"beta-instance":  beta.handler,
	})

	// Echo claims beta's instance over alpha's source system: if the
	// router fell through to alpha on beta's refusal, it would commit.
	recorder := commitHandlerPost(t, router, commitRouterBodyFor(t, beta.now, "beta-instance", "git"))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 from beta admission (body %q)", recorder.Code, recorder.Body.String())
	}
	if alpha.committer.callCount() != 0 || alpha.hits.heartbeat.Load() != 0 {
		t.Fatalf("alpha commits/probes = %d/%d, want 0/0: no fallthrough", alpha.committer.callCount(), alpha.hits.heartbeat.Load())
	}
	if beta.committer.callCount() != 0 {
		t.Fatalf("beta commits = %d, want 0", beta.committer.callCount())
	}
}

// TestCommitRouterPreservesEnvelopeGates proves routing never weakens
// the gates the single handler enforces: method, protocol version, the
// shared body cap, and strict envelope decode all refuse before any
// instance is consulted.
func TestCommitRouterPreservesEnvelopeGates(t *testing.T) {
	t.Parallel()

	alpha := mustNewCommitRouterInstance(t, "alpha-instance", "git")
	router := mustNewCommitRouter(t, map[string]*CommitHandler{"alpha-instance": alpha.handler})
	body := commitRouterBodyFor(t, alpha.now, "alpha-instance", "git")

	t.Run("method", func(t *testing.T) {
		t.Parallel()
		request := httptest.NewRequest(http.MethodGet, CommitClaimFactsRoutePath(), bytes.NewReader(body))
		request.Header.Set(workflowv1.VersionHeader, "1")
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405 (body %q)", recorder.Code, recorder.Body.String())
		}
	})

	t.Run("version", func(t *testing.T) {
		t.Parallel()
		request := httptest.NewRequest(http.MethodPost, CommitClaimFactsRoutePath(), bytes.NewReader(body))
		request.Header.Set(workflowv1.VersionHeader, "999")
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body %q)", recorder.Code, recorder.Body.String())
		}
		if code := commitHandlerEnvelopeCode(t, recorder); code != workflowv1.CodeVersionMismatch {
			t.Fatalf("envelope code = %q, want version_mismatch", code)
		}
	})

	t.Run("body cap", func(t *testing.T) {
		t.Parallel()
		oversize := bytes.Repeat([]byte("x"), workflowv1.MaxCommitBodyBytes+1)
		recorder := commitHandlerPost(t, router, oversize)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body %q)", recorder.Code, recorder.Body.String())
		}
		if code := commitHandlerEnvelopeCode(t, recorder); code != workflowv1.CodeInvalid {
			t.Fatalf("envelope code = %q, want invalid", code)
		}
	})

	t.Run("unknown envelope field", func(t *testing.T) {
		t.Parallel()
		var wire map[string]any
		if err := json.Unmarshal(body, &wire); err != nil {
			t.Fatalf("decode wire body: %v", err)
		}
		wire["smuggled"] = "nope"
		raw, err := json.Marshal(wire)
		if err != nil {
			t.Fatalf("re-marshal wire body: %v", err)
		}
		recorder := commitHandlerPost(t, router, raw)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body %q)", recorder.Code, recorder.Body.String())
		}
	})

	if alpha.hits.heartbeat.Load() != 0 || alpha.committer.callCount() != 0 {
		t.Fatalf("probe/commit calls = %d/%d, want 0/0", alpha.hits.heartbeat.Load(), alpha.committer.callCount())
	}
}

// TestCommitRouterConcurrentDispatch drives both instances in parallel
// through the production mux: every request must land on its own
// handler exactly once, with no cross-talk under -race.
func TestCommitRouterConcurrentDispatch(t *testing.T) {
	t.Parallel()

	alpha := mustNewCommitRouterInstance(t, "alpha-instance", "git")
	beta := mustNewCommitRouterInstance(t, "beta-instance", "git")
	mux := NewCommitClaimFactsRouterMux(mustNewCommitRouter(t, map[string]*CommitHandler{
		"alpha-instance": alpha.handler,
		"beta-instance":  beta.handler,
	}))
	server := httptest.NewServer(mux)
	defer server.Close()

	const perInstance = 16
	bodies := map[string][]byte{
		"alpha-instance": commitRouterBodyFor(t, alpha.now, "alpha-instance", "git"),
		"beta-instance":  commitRouterBodyFor(t, beta.now, "beta-instance", "git"),
	}
	errCh := make(chan error, 2*perInstance)
	var wg sync.WaitGroup
	for _, instanceID := range []string{"alpha-instance", "beta-instance"} {
		for range perInstance {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req, err := http.NewRequestWithContext(
					context.Background(), http.MethodPost,
					server.URL+CommitClaimFactsRoutePath(),
					bytes.NewReader(bodies[instanceID]),
				)
				if err != nil {
					errCh <- err
					return
				}
				req.Header.Set(workflowv1.VersionHeader, "1")
				req.Header.Set("Content-Type", "application/json")
				resp, err := server.Client().Do(req)
				if err != nil {
					errCh <- err
					return
				}
				defer func() { _ = resp.Body.Close() }()
				if resp.StatusCode != http.StatusOK {
					errCh <- fmt.Errorf("%s status = %d, want 200", instanceID, resp.StatusCode)
				}
			}()
		}
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
	if alpha.committer.callCount() != perInstance {
		t.Fatalf("alpha commits = %d, want %d", alpha.committer.callCount(), perInstance)
	}
	if beta.committer.callCount() != perInstance {
		t.Fatalf("beta commits = %d, want %d", beta.committer.callCount(), perInstance)
	}
	alpha.committer.mu.Lock()
	for _, got := range alpha.committer.instances {
		if got != "alpha-instance" {
			t.Fatalf("alpha committed instance %q, want only alpha-instance", got)
		}
	}
	alpha.committer.mu.Unlock()
	beta.committer.mu.Lock()
	for _, got := range beta.committer.instances {
		if got != "beta-instance" {
			t.Fatalf("beta committed instance %q, want only beta-instance", got)
		}
	}
	beta.committer.mu.Unlock()
}

// TestCommitClaimFactsRouterMuxServesProtocolRoute proves the router mux
// mounts exactly the shared protocol route: the route answers, every
// other path 404s, and a non-POST forward 405s at the mux.
func TestCommitClaimFactsRouterMuxServesProtocolRoute(t *testing.T) {
	t.Parallel()

	alpha := mustNewCommitRouterInstance(t, "alpha-instance", "git")
	mux := NewCommitClaimFactsRouterMux(mustNewCommitRouter(t, map[string]*CommitHandler{
		"alpha-instance": alpha.handler,
	}))
	body := commitRouterBodyFor(t, alpha.now, "alpha-instance", "git")

	recorder := commitHandlerPost(t, mux, body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("route status = %d, want 200 (body %q)", recorder.Code, recorder.Body.String())
	}

	request := httptest.NewRequest(http.MethodPost, "/workflow.v1/Other", bytes.NewReader(body))
	request.Header.Set(workflowv1.VersionHeader, "1")
	recorder = httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("unknown path status = %d, want 404", recorder.Code)
	}

	request = httptest.NewRequest(http.MethodGet, CommitClaimFactsRoutePath(), nil)
	recorder = httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET route status = %d, want 405", recorder.Code)
	}
	if !strings.Contains(CommitClaimFactsRoutePath(), "CommitClaimFacts") {
		t.Fatalf("route path %q drifted from the protocol table", CommitClaimFactsRoutePath())
	}
}
