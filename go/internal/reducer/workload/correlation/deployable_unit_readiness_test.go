// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// stubResolutionActiveLookup reports generation activation from a fixed map.
// A generation missing from the map reports inactive, matching the
// fail-safe contract of the production PK lookup.
func stubResolutionActiveLookup(active map[string]bool) func(string) (bool, error) {
	return func(generationID string) (bool, error) {
		return active[strings.TrimSpace(generationID)], nil
	}
}

// dockerfileCandidateEnvelopesEquations builds the Dockerfile-candidate fixture
// used across the readiness tests: one candidate-bearing scope with no foreign
// repos linked, so the gate exercises the own-generation check.
func dockerfileCandidateEnvelopes() []facts.Envelope {
	return deployableUnitCorrelationEnvelopes(
		"repo-edge-api",
		"edge-api",
		[]map[string]any{
			{
				"repo_id":       "repo-edge-api",
				"language":      "dockerfile",
				"relative_path": "Dockerfile",
				"parsed_file_data": map[string]any{
					"dockerfile_stages": []any{
						map[string]any{"name": "runtime"},
					},
				},
			},
		},
	)
}

func TestDeployableUnitCorrelationHandleDefersWhenOwnResolutionInactive(t *testing.T) {
	t.Parallel()

	resolvedLoader := &stubDeployableUnitResolvedLoader{}
	handler := DeployableUnitCorrelationHandler{
		FactLoader:     &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader: resolvedLoader,
		// Own generation intentionally absent: resolution has not activated it.
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{}),
	}

	_, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err == nil {
		t.Fatal("Handle() error = nil, want resolution-not-ready deferral")
	}
	var deferral deployableUnitCorrelationResolutionNotReadyError
	if !errors.As(err, &deferral) {
		t.Fatalf("Handle() error type = %T, want deployableUnitCorrelationResolutionNotReadyError", err)
	}
	if !deferral.Retryable() {
		t.Fatal("deferral Retryable() = false, want true so the queue re-runs after activation")
	}
	if got, want := deferral.FailureClass(), DeployableUnitCorrelationResolutionNotReadyFailureClass; got != want {
		t.Fatalf("deferral FailureClass() = %q, want %q", got, want)
	}
	if resolvedLoader.calls != 0 {
		t.Fatalf("resolved loader calls = %d, want 0: the gate must fire before the fail-open read", resolvedLoader.calls)
	}
}

func TestDeployableUnitCorrelationHandleProceedsWhenOwnResolutionActive(t *testing.T) {
	t.Parallel()

	handler := DeployableUnitCorrelationHandler{
		FactLoader:             &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader:         &stubDeployableUnitResolvedLoader{},
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"generation-1": true}),
	}

	got, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil when own generation is active", err)
	}
	if got.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Handle().Status = %q, want %q", got.Status, reducercontract.ResultStatusSucceeded)
	}
}

func TestDeployableUnitCorrelationHandleGateOpenWithoutLookup(t *testing.T) {
	t.Parallel()

	// No ResolutionActiveLookup wired: the gate stays open so existing unit
	// wiring and the direct-call seam keep their behavior.
	handler := DeployableUnitCorrelationHandler{
		FactLoader:     &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader: &stubDeployableUnitResolvedLoader{},
	}

	got, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil with the gate unwired", err)
	}
	if got.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Handle().Status = %q, want %q", got.Status, reducercontract.ResultStatusSucceeded)
	}
}

func TestDeployableUnitCorrelationHandleDefersWhileCanonicalReposRebuild(t *testing.T) {
	t.Parallel()

	resolvedLoader := &stubDeployableUnitResolvedLoader{
		resolved: []relationships.ResolvedRelationship{
			{
				SourceRepoID:     "repo-deployments",
				TargetRepoID:     "repo-edge-api",
				RelationshipType: relationships.RelDeploysFrom,
				Confidence:       0.94,
			},
		},
	}
	writer := &recordingDeployableUnitEdgeWriter{}
	publisher := &recordingGraphProjectionPhasePublisher{}
	handler := DeployableUnitCorrelationHandler{
		FactLoader:             &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader:         resolvedLoader,
		PhasePublisher:         publisher,
		EdgeWriter:             writer,
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"generation-1": true}),
		CanonicalQuiescence:    staticReducerGraphDrain{uncommittedCanonical: true},
	}

	_, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err == nil {
		t.Fatal("Handle() error = nil, want canonical-nodes-not-ready deferral")
	}
	var deferral interface {
		Retryable() bool
		FailureClass() string
	}
	if !errors.As(err, &deferral) {
		t.Fatalf("Handle() error type = %T, want retryable canonical-nodes deferral", err)
	}
	if !deferral.Retryable() {
		t.Fatal("deferral Retryable() = false, want true so the queue re-runs after projector convergence")
	}
	if got, want := deferral.FailureClass(), dependency.DeployableUnitCorrelationCanonicalNodesNotReadyFailureClass; got != want {
		t.Fatalf("deferral FailureClass() = %q, want %q", got, want)
	}
	if !strings.Contains(err.Error(), "repository:test-scope") || !strings.Contains(err.Error(), "generation-1") {
		t.Fatalf("deferral error = %q, want repository:test-scope and generation-1", err.Error())
	}
	if resolvedLoader.calls != 0 {
		t.Fatalf("resolved loader calls = %d, want 0 before canonical repository quiescence", resolvedLoader.calls)
	}
	if len(writer.retractCalls) != 0 || len(writer.writeCalls) != 0 {
		t.Fatalf("edge calls while projector can detach Repository nodes = retract:%d write:%d, want 0/0",
			len(writer.retractCalls), len(writer.writeCalls))
	}
	if len(publisher.calls) != 0 {
		t.Fatalf("phase publisher calls = %d, want 0 before canonical repository quiescence", len(publisher.calls))
	}
}

func TestDeployableUnitCorrelationHandleWritesAfterCanonicalReposQuiesce(t *testing.T) {
	t.Parallel()

	writer := &recordingDeployableUnitEdgeWriter{}
	handler := DeployableUnitCorrelationHandler{
		FactLoader: &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader: &stubDeployableUnitResolvedLoader{
			resolved: []relationships.ResolvedRelationship{
				{
					SourceRepoID:     "repo-deployments",
					TargetRepoID:     "repo-edge-api",
					RelationshipType: relationships.RelDeploysFrom,
					Confidence:       0.94,
					Details: map[string]any{
						"evidence_kinds": []string{string(relationships.EvidenceKindArgoCDAppSource)},
					},
				},
			},
		},
		PhasePublisher:         &recordingGraphProjectionPhasePublisher{},
		EdgeWriter:             writer,
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"generation-1": true}),
		CanonicalQuiescence:    staticReducerGraphDrain{},
	}

	got, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil after canonical repository quiescence", err)
	}
	if got.CanonicalWrites != 1 || len(writer.retractCalls) != 1 || len(writer.writeCalls) != 1 {
		t.Fatalf("post-quiescence writes = canonical:%d retract:%d write:%d, want 1/1/1",
			got.CanonicalWrites, len(writer.retractCalls), len(writer.writeCalls))
	}
}

func TestDeployableUnitCorrelationHandleFailsClosedOnCanonicalQuiescenceError(t *testing.T) {
	t.Parallel()

	writer := &recordingDeployableUnitEdgeWriter{}
	handler := DeployableUnitCorrelationHandler{
		FactLoader:             &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader:         &stubDeployableUnitResolvedLoader{},
		EdgeWriter:             writer,
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"generation-1": true}),
		CanonicalQuiescence:    staticReducerGraphDrain{err: errors.New("quiescence unavailable")},
	}

	_, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err == nil || !strings.Contains(err.Error(), "check canonical repository quiescence") {
		t.Fatalf("Handle() error = %v, want canonical repository quiescence failure", err)
	}
	if len(writer.retractCalls) != 0 || len(writer.writeCalls) != 0 {
		t.Fatalf("edge calls after quiescence error = retract:%d write:%d, want 0/0",
			len(writer.retractCalls), len(writer.writeCalls))
	}
}

// dockerfileLoaderIntent builds a workload-materialization intent over the
// same Dockerfile-candidate fixture the CDU gate tests use: candidates exist
// pre-admission, so the loader gate exercises the own-generation check.
func dockerfileLoaderIntent() reducercontract.Intent {
	now := time.Now().UTC()
	return reducercontract.Intent{
		IntentID:        "intent-loader-1",
		ScopeID:         "scope-service",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadMaterialization,
		Cause:           "test",
		EntityKeys:      []string{"repo-service"},
		RelatedScopeIDs: []string{"scope-service"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          reducercontract.IntentStatusPending,
	}
}

func dockerfileLoaderEnvelopes() []facts.Envelope {
	now := time.Now().UTC()
	return []facts.Envelope{
		{
			FactID:   "fact-repo-1",
			ScopeID:  "scope-service",
			FactKind: "repository",
			Payload: map[string]any{
				"graph_id": "repo-service",
				"name":     "service-repo",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-1",
			ScopeID:  "scope-service",
			FactKind: "file",
			Payload: map[string]any{
				"repo_id":       "repo-service",
				"language":      "dockerfile",
				"relative_path": "Dockerfile",
				"parsed_file_data": map[string]any{
					"dockerfile_stages": []any{map[string]any{"name": "runtime"}},
				},
			},
			ObservedAt: now,
		},
	}
}

func TestWorkloadProjectionInputsDeferWhenOwnResolutionInactive(t *testing.T) {
	t.Parallel()

	resolvedLoader := &stubResolvedRelationshipLoader{}
	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader:     &stubFactLoader{envelopes: dockerfileLoaderEnvelopes()},
		ResolvedLoader: resolvedLoader,
		// Own generation intentionally absent: resolution has not activated it.
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{}),
	}

	_, _, err := loader.LoadWorkloadProjectionInputs(context.Background(), dockerfileLoaderIntent())
	if err == nil {
		t.Fatal("LoadWorkloadProjectionInputs() error = nil, want resolution-not-ready deferral")
	}
	var deferral workloadMaterializationResolutionNotReadyError
	if !errors.As(err, &deferral) {
		t.Fatalf("LoadWorkloadProjectionInputs() error type = %T, want workloadMaterializationResolutionNotReadyError", err)
	}
	if !deferral.Retryable() {
		t.Fatal("deferral Retryable() = false, want true so the queue re-runs after activation")
	}
	if got, want := deferral.FailureClass(), WorkloadMaterializationResolutionNotReadyFailureClass; got != want {
		t.Fatalf("deferral FailureClass() = %q, want %q", got, want)
	}
	if resolvedLoader.calls != 0 || resolvedLoader.repoCalls != 0 {
		t.Fatalf("resolved loader calls = %d/%d, want 0/0: the gate must fire before the fail-open read",
			resolvedLoader.calls, resolvedLoader.repoCalls)
	}
}

func TestWorkloadProjectionInputsProceedWhenOwnResolutionActive(t *testing.T) {
	t.Parallel()

	loader := CorrelatedWorkloadProjectionInputLoader{
		FactLoader:             &stubFactLoader{envelopes: dockerfileLoaderEnvelopes()},
		ResolvedLoader:         &stubResolvedRelationshipLoader{},
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"gen-1": true}),
	}

	_, _, err := loader.LoadWorkloadProjectionInputs(context.Background(), dockerfileLoaderIntent())
	if err != nil {
		t.Fatalf("LoadWorkloadProjectionInputs() error = %v, want nil when own generation is active", err)
	}
}

func TestDeployableUnitCorrelationHandleDefersWhileCorpusResolutionIncomplete(t *testing.T) {
	t.Parallel()

	resolvedLoader := &stubDeployableUnitResolvedLoader{}
	handler := DeployableUnitCorrelationHandler{
		FactLoader:     &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader: resolvedLoader,
		// Own generation is active, but a foreign scope's resolution has not
		// activated yet: the by-repos read would serve a partial set (#6184).
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"generation-1": true}),
		ResolutionsCompleteLookup: func(context.Context) (bool, error) {
			return false, nil
		},
	}

	_, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err == nil {
		t.Fatal("Handle() error = nil, want resolution-not-ready deferral while a foreign generation is inactive")
	}
	var deferral deployableUnitCorrelationResolutionNotReadyError
	if !errors.As(err, &deferral) {
		t.Fatalf("Handle() error type = %T, want deployableUnitCorrelationResolutionNotReadyError", err)
	}
	if !deferral.Retryable() {
		t.Fatal("deferral Retryable() = false, want true so the queue re-runs after activation")
	}
	if got, want := deferral.FailureClass(), DeployableUnitCorrelationResolutionNotReadyFailureClass; got != want {
		t.Fatalf("deferral FailureClass() = %q, want %q", got, want)
	}
	if resolvedLoader.calls != 0 {
		t.Fatalf("resolved loader calls = %d, want 0: the gate must fire before the fail-open read", resolvedLoader.calls)
	}
}

func TestDeployableUnitCorrelationHandleProceedsWhenCorpusResolutionComplete(t *testing.T) {
	t.Parallel()

	handler := DeployableUnitCorrelationHandler{
		FactLoader:             &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader:         &stubDeployableUnitResolvedLoader{},
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"generation-1": true}),
		ResolutionsCompleteLookup: func(context.Context) (bool, error) {
			return true, nil
		},
	}

	got, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil when own and corpus resolution are complete", err)
	}
	if got.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Handle().Status = %q, want %q", got.Status, reducercontract.ResultStatusSucceeded)
	}
}

// TestDeployableUnitCorrelationHandleSurfacesFenceLookupError pins the #6730
// owner finding: when the corpus-wide fence lookup itself fails, the
// deferral must name the fence failure instead of swallowing it into a
// generic not-ready message — otherwise a Postgres outage at 3 AM reads
// exactly like healthy backpressure.
func TestDeployableUnitCorrelationHandleSurfacesFenceLookupError(t *testing.T) {
	t.Parallel()

	handler := DeployableUnitCorrelationHandler{
		FactLoader:             &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader:         &stubDeployableUnitResolvedLoader{},
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"generation-1": true}),
		ResolutionsCompleteLookup: func(context.Context) (bool, error) {
			return false, errors.New("fence store unavailable")
		},
	}

	_, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err == nil {
		t.Fatal("Handle() error = nil, want resolution-not-ready deferral on fence lookup failure")
	}
	var deferral deployableUnitCorrelationResolutionNotReadyError
	if !errors.As(err, &deferral) {
		t.Fatalf("Handle() error type = %T, want deployableUnitCorrelationResolutionNotReadyError", err)
	}
	if !deferral.Retryable() {
		t.Fatal("deferral Retryable() = false, want true: a fence outage must requeue, not terminalize")
	}
	if !strings.Contains(err.Error(), "fence store unavailable") {
		t.Fatalf("Handle() error = %q, want it to name the fence lookup failure", err.Error())
	}
}

// TestDeployableUnitCorrelationHandleNamesHoldingScopes pins the #6730
// owner finding: a fence deferral must name the scopes holding the fence,
// so the error is actionable instead of opaque at 3 AM.
func TestDeployableUnitCorrelationHandleNamesHoldingScopes(t *testing.T) {
	t.Parallel()

	handler := DeployableUnitCorrelationHandler{
		FactLoader:             &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader:         &stubDeployableUnitResolvedLoader{},
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"generation-1": true}),
		ResolutionsCompleteLookup: func(context.Context) (bool, error) {
			return false, nil
		},
		IncompleteScopesLookup: func(context.Context) ([]string, error) {
			return []string{"scope-holding-a", "scope-holding-b"}, nil
		},
	}

	_, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err == nil {
		t.Fatal("Handle() error = nil, want resolution-not-ready deferral")
	}
	if !strings.Contains(err.Error(), "holding scopes: scope-holding-a,scope-holding-b") {
		t.Fatalf("Handle() error = %q, want it to name the holding scopes", err.Error())
	}
}

// TestDeployableUnitCorrelationHandleOmitsHoldersWithoutLookup pins the
// nil-safe contract: without a holder lookup the deferral keeps its legacy
// shape instead of failing.
func TestDeployableUnitCorrelationHandleOmitsHoldersWithoutLookup(t *testing.T) {
	t.Parallel()

	handler := DeployableUnitCorrelationHandler{
		FactLoader:             &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader:         &stubDeployableUnitResolvedLoader{},
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"generation-1": true}),
		ResolutionsCompleteLookup: func(context.Context) (bool, error) {
			return false, nil
		},
	}

	_, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err == nil {
		t.Fatal("Handle() error = nil, want resolution-not-ready deferral")
	}
	var deferral deployableUnitCorrelationResolutionNotReadyError
	if !errors.As(err, &deferral) {
		t.Fatalf("Handle() error type = %T, want deployableUnitCorrelationResolutionNotReadyError", err)
	}
	if strings.Contains(err.Error(), "holding scopes") {
		t.Fatalf("Handle() error = %q, want no holder section without a holder lookup", err.Error())
	}
}

// TestDeployableUnitCorrelationHandleOmitsHoldersOnLookupError pins the
// fail-open diagnosability contract: a holder-lookup outage must not block
// or reshape the deferral itself.
func TestDeployableUnitCorrelationHandleOmitsHoldersOnLookupError(t *testing.T) {
	t.Parallel()

	handler := DeployableUnitCorrelationHandler{
		FactLoader:             &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader:         &stubDeployableUnitResolvedLoader{},
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"generation-1": true}),
		ResolutionsCompleteLookup: func(context.Context) (bool, error) {
			return false, nil
		},
		IncompleteScopesLookup: func(context.Context) ([]string, error) {
			return nil, errors.New("holder store unavailable")
		},
	}

	_, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err == nil {
		t.Fatal("Handle() error = nil, want resolution-not-ready deferral")
	}
	var deferral deployableUnitCorrelationResolutionNotReadyError
	if !errors.As(err, &deferral) {
		t.Fatalf("Handle() error type = %T, want deployableUnitCorrelationResolutionNotReadyError", err)
	}
	if !deferral.Retryable() {
		t.Fatal("deferral Retryable() = false, want true")
	}
	if strings.Contains(err.Error(), "holding scopes") {
		t.Fatalf("Handle() error = %q, want no holder section when the holder lookup fails", err.Error())
	}
}

// TestDeployableUnitCorrelationHandleDefersWhenCorpusFenceFlipsAfterRead is
// the deployable-unit half of the #6730 Codex P1: the readiness fence passes,
// the resolved-relationship read observes a corpus that advanced mid-pass,
// and the pass must re-evaluate the fence after that read and defer rather
// than succeed on the mixed input.
func TestDeployableUnitCorrelationHandleDefersWhenCorpusFenceFlipsAfterRead(t *testing.T) {
	t.Parallel()

	calls := 0
	resolvedLoader := &stubDeployableUnitResolvedLoader{}
	handler := DeployableUnitCorrelationHandler{
		FactLoader:             &stubDeployableUnitFactLoader{envelopes: dockerfileCandidateEnvelopes()},
		ResolvedLoader:         resolvedLoader,
		ResolutionActiveLookup: stubResolutionActiveLookup(map[string]bool{"generation-1": true}),
		ResolutionsCompleteLookup: func(context.Context) (bool, error) {
			calls++
			return calls == 1, nil
		},
	}

	_, err := handler.Handle(context.Background(), deployableUnitIntent("repo:repo-edge-api"))
	if err == nil {
		t.Fatal("Handle() error = nil, want resolution-not-ready deferral when the corpus fence flips after the foreign read")
	}
	var deferral deployableUnitCorrelationResolutionNotReadyError
	if !errors.As(err, &deferral) {
		t.Fatalf("Handle() error type = %T, want deployableUnitCorrelationResolutionNotReadyError", err)
	}
	if !deferral.Retryable() {
		t.Fatal("deferral Retryable() = false, want true so the queue re-runs on the settled corpus")
	}
	if resolvedLoader.calls == 0 {
		t.Fatal("resolved loader was never consulted: the flip must happen after the foreign read, not before the pre-read fence")
	}
}
