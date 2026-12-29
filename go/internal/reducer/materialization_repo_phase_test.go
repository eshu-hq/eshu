// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// countingProjectedFactLoader mirrors the production Postgres FactStore surface:
// projected workload candidate reads, projected overlay environment reads,
// kind-filtered reads, and candidate-precondition probing, while recording
// every call so tests can prove zero redundant repository-only reads.
type countingProjectedFactLoader struct {
	envelopes         []facts.Envelope
	overlayByScope    map[string][]facts.Envelope
	mayHoldCandidates bool
	projectedCalls    int
	overlayCalls      int
	kindCalls         [][]string
	listFactsCalls    int
	probeCalls        int
	repoOnlyErr       error
}

func (l *countingProjectedFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	l.listFactsCalls++
	return l.envelopes, nil
}

func (l *countingProjectedFactLoader) ListFactsByKind(_ context.Context, _, _ string, kinds []string) ([]facts.Envelope, error) {
	l.kindCalls = append(l.kindCalls, slices.Clone(kinds))
	if slices.Equal(kinds, []string{factload.FactKindRepository}) && l.repoOnlyErr != nil {
		return nil, l.repoOnlyErr
	}
	var out []facts.Envelope
	for _, env := range l.envelopes {
		if slices.Contains(kinds, env.FactKind) {
			out = append(out, env)
		}
	}
	return out, nil
}

func (l *countingProjectedFactLoader) ListScopeWorkloadCandidateFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	l.projectedCalls++
	var out []facts.Envelope
	for _, env := range l.envelopes {
		if env.FactKind == factload.FactKindRepository || env.FactKind == factload.FactKindFile {
			out = append(out, env)
		}
	}
	return out, nil
}

func (l *countingProjectedFactLoader) ListScopeOverlayEnvironmentFileFacts(_ context.Context, scopeID, _ string) ([]facts.Envelope, error) {
	l.overlayCalls++
	return l.overlayByScope[scopeID], nil
}

func (l *countingProjectedFactLoader) ScopeMayHoldWorkloadCandidates(_ context.Context, _, _ string) (bool, error) {
	l.probeCalls++
	return l.mayHoldCandidates, nil
}

// countingKindOnlyFactLoader implements FactLoader + FactKindLoader (without
// projected SQL loaders) to prove reuse on the kind-filtered fallback path.
type countingKindOnlyFactLoader struct {
	envelopes []facts.Envelope
	kindCalls [][]string
}

func (l *countingKindOnlyFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	return l.envelopes, nil
}

func (l *countingKindOnlyFactLoader) ListFactsByKind(_ context.Context, _, _ string, kinds []string) ([]facts.Envelope, error) {
	l.kindCalls = append(l.kindCalls, slices.Clone(kinds))
	var out []facts.Envelope
	for _, env := range l.envelopes {
		if slices.Contains(kinds, env.FactKind) {
			out = append(out, env)
		}
	}
	return out, nil
}

type stubRestrictedFingerprintedLoader struct {
	resolved    []relationships.ResolvedRelationship
	fingerprint string
	calls       int
}

func (l *stubRestrictedFingerprintedLoader) GetResolvedRelationships(_ context.Context, _ string) ([]relationships.ResolvedRelationship, error) {
	return nil, nil
}

func (l *stubRestrictedFingerprintedLoader) GetFingerprintedResolvedRelationshipsForReposWithRestrictedFence(
	_ context.Context,
	repoIDs []string,
) ([]relationships.ResolvedRelationship, []string, bool, reducercontract.ResolvedReadFingerprint, error) {
	l.calls++
	return l.resolved, nil, true, reducercontract.ResolvedReadFingerprint{
		RepoIDs: slices.Clone(repoIDs),
		Value:   l.fingerprint,
	}, nil
}

type stubReopenFingerprintRecorder struct {
	recorded []reducercontract.ResolvedReadFingerprint
}

func (r *stubReopenFingerprintRecorder) RecordWorkloadMaterializationReopenFingerprint(
	_ context.Context,
	_ string,
	_ time.Time,
	fp reducercontract.ResolvedReadFingerprint,
) error {
	r.recorded = append(r.recorded, fp)
	return nil
}

type stubRepoPhaseScopeResolver struct {
	identities map[string]RepoScopeIdentity
}

func (r stubRepoPhaseScopeResolver) ResolveRepoActiveGenerations(_ context.Context, _ []string) (map[string]RepoScopeIdentity, error) {
	return r.identities, nil
}

// TestWorkloadMaterializationReusesLoadedRepositoryFactsPositive proves that
// when loadProjectionInputs loads repository facts through
// CorrelatedWorkloadProjectionInputLoader (default, value-wired, pointer-wired,
// projected, kind-filtered, restricted-fenced, and pre-gated), Handle reuses
// those envelopes with 0 redundant loadScopeRepositoryFacts round-trips and
// writes the exact expected workloads, deployment sources, and fingerprints.
func TestWorkloadMaterializationReusesLoadedRepositoryFactsPositive(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	claimedAt := now
	envelopes := []facts.Envelope{
		{
			FactID:   "fact-repo-pay",
			FactKind: factload.FactKindRepository,
			Payload: map[string]any{
				"graph_id": "repo-payments",
				"name":     "payments",
			},
			ObservedAt: now,
		},
		{
			FactID:   "fact-file-pay",
			FactKind: factload.FactKindFile,
			Payload: map[string]any{
				"repo_id": "repo-payments",
				"parsed_file_data": map[string]any{
					"k8s_resources": []any{
						map[string]any{
							"name":      "payments",
							"kind":      "Deployment",
							"namespace": "production",
						},
					},
				},
			},
			ObservedAt: now,
		},
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-wm-reuse-pos",
		ScopeID:         "scope-payments",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          DomainWorkloadMaterialization,
		Cause:           "facts projected",
		EntityKeys:      []string{"repo-payments"},
		RelatedScopeIDs: []string{"scope-payments"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		ClaimedAt:       &claimedAt,
		Status:          IntentStatusPending,
	}

	t.Run("production_projected_restricted_pregate_value_loader", func(t *testing.T) {
		t.Parallel()
		factLoader := &countingProjectedFactLoader{
			envelopes:         envelopes,
			mayHoldCandidates: true,
		}
		relLoader := &stubRestrictedFingerprintedLoader{
			fingerprint: "fp-payments-1",
			resolved: []relationships.ResolvedRelationship{{
				SourceRepoID:     "repo-payments",
				TargetRepoID:     "repo-deploy-gitops",
				RelationshipType: relationships.RelDeploysFrom,
				Details: map[string]any{
					"evidence_kinds": []any{string(relationships.EvidenceKindArgoCDApplicationSetDeploySource)},
				},
			}},
		}
		fpRecorder := &stubReopenFingerprintRecorder{}
		executor := &recordingCypherExecutor{}

		handler := WorkloadMaterializationHandler{
			FactLoader:                factLoader,
			ResolvedLoader:            relLoader,
			ReopenFingerprintRecorder: fpRecorder,
			InputLoader: CorrelatedWorkloadProjectionInputLoader{
				FactLoader:             factLoader,
				ResolvedLoader:         relLoader,
				ResolutionActiveLookup: func(string) (bool, error) { return true, nil },
			},
			Materializer: NewWorkloadMaterializer(executor),
		}

		res, err := handler.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.Status != ResultStatusSucceeded || res.CanonicalWrites == 0 {
			t.Fatalf("Result = %+v, want succeeded with canonical writes", res)
		}
		if factLoader.probeCalls != 1 {
			t.Fatalf("ScopeMayHoldWorkloadCandidates calls = %d, want 1 (pre-gate preserved)", factLoader.probeCalls)
		}
		if factLoader.projectedCalls != 1 {
			t.Fatalf("ListScopeWorkloadCandidateFacts calls = %d, want 1", factLoader.projectedCalls)
		}
		if len(factLoader.kindCalls) != 0 || factLoader.listFactsCalls != 0 {
			t.Fatalf("redundant repo fact calls = kind:%v listFacts:%d, want 0", factLoader.kindCalls, factLoader.listFactsCalls)
		}
		if relLoader.calls != 1 || len(fpRecorder.recorded) != 1 || fpRecorder.recorded[0].Value != "fp-payments-1" {
			t.Fatalf("restricted fence / fingerprint = (calls=%d, recorded=%+v), want 1 call and fp-payments-1", relLoader.calls, fpRecorder.recorded)
		}
		if !recordedCallContainsParam(executor.calls, "deployment_repo_id", "repo-deploy-gitops") {
			t.Fatal("missing DEPLOYMENT_SOURCE write for repo-deploy-gitops")
		}
	})

	t.Run("pointer_correlated_loader_does_not_mutate_caller_and_reuses", func(t *testing.T) {
		t.Parallel()
		factLoader := &countingKindOnlyFactLoader{envelopes: envelopes}
		inputLoader := &CorrelatedWorkloadProjectionInputLoader{FactLoader: factLoader}
		handler := WorkloadMaterializationHandler{
			FactLoader:   factLoader,
			InputLoader:  inputLoader,
			Materializer: NewWorkloadMaterializer(&recordingCypherExecutor{}),
		}

		res, err := handler.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.CanonicalWrites == 0 {
			t.Fatal("CanonicalWrites = 0, want > 0")
		}
		if inputLoader.FactLoader != factLoader {
			t.Fatal("pointer CorrelatedWorkloadProjectionInputLoader.FactLoader was mutated")
		}
		if len(factLoader.kindCalls) != 1 || !slices.Equal(factLoader.kindCalls[0], []string{factload.FactKindRepository, factload.FactKindFile}) {
			t.Fatalf("ListFactsByKind calls = %v, want single [repository file] call (0 redundant [repository] calls)", factLoader.kindCalls)
		}
	})
}

// TestWorkloadMaterializationReusesEmptyLoadedRepositoryFactsNegative proves
// the arbiter condition: when loadProjectionInputs validly loads an empty
// repository fact slice (0 repositories), repoFactsLoaded == true prevents a
// redundant DB round-trip and yields the exact negative result.
func TestWorkloadMaterializationReusesEmptyLoadedRepositoryFactsNegative(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	for _, tc := range []struct {
		name      string
		envelopes []facts.Envelope
	}{
		{name: "completely_empty_scope", envelopes: nil},
		{
			name: "file_only_scope_zero_repositories",
			envelopes: []facts.Envelope{{
				FactID:   "fact-orphan-file",
				FactKind: factload.FactKindFile,
				Payload: map[string]any{
					"repo_id":       "repo-missing",
					"relative_path": "README.md",
				},
				ObservedAt: now,
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			factLoader := &countingProjectedFactLoader{
				envelopes:   tc.envelopes,
				repoOnlyErr: errors.New("unexpected redundant repository-only DB call"),
			}
			publisher := &recordingGraphProjectionPhasePublisher{}
			executor := &recordingCypherExecutor{}
			handler := WorkloadMaterializationHandler{
				FactLoader:     factLoader,
				InputLoader:    CorrelatedWorkloadProjectionInputLoader{FactLoader: factLoader},
				Materializer:   NewWorkloadMaterializer(executor),
				PhasePublisher: publisher,
			}

			intent := reducercontract.Intent{
				IntentID:        "intent-wm-empty-" + tc.name,
				ScopeID:         "scope-empty",
				GenerationID:    "gen-1",
				SourceSystem:    "git",
				Domain:          DomainWorkloadMaterialization,
				Cause:           "facts projected",
				EntityKeys:      []string{"repo-missing"},
				RelatedScopeIDs: []string{"scope-empty"},
				EnqueuedAt:      now,
				AvailableAt:     now,
				Status:          IntentStatusPending,
			}

			res, err := handler.Handle(context.Background(), intent)
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if res.Status != ResultStatusSucceeded || res.CanonicalWrites != 0 || res.EvidenceSummary != "no workload candidates found" {
				t.Fatalf("Result = %+v, want negative no-candidate result", res)
			}
			if factLoader.projectedCalls != 1 {
				t.Fatalf("ListScopeWorkloadCandidateFacts calls = %d, want 1", factLoader.projectedCalls)
			}
			if len(factLoader.kindCalls) != 0 || factLoader.listFactsCalls != 0 {
				t.Fatalf("redundant repo fact calls on empty slice = kind:%v listFacts:%d, want 0", factLoader.kindCalls, factLoader.listFactsCalls)
			}
			// Only the per-intent phase publish runs; no per-repo readiness row when 0 repos exist.
			if len(publisher.calls) != 1 || len(executor.calls) != 0 {
				t.Fatalf("publisher calls = %d, cypher calls = %d, want 1 and 0", len(publisher.calls), len(executor.calls))
			}
		})
	}
}

// TestWorkloadMaterializationFallbackAndMultiRepoTruth proves:
//  1. Fallback: a custom InputLoader that does not load repository facts leaves
//     repoFactsLoaded == false, so Handle calls loadScopeRepositoryFacts once
//     and publishes repo readiness / retracts stale edges accurately.
//  2. Multi-repo / ambiguous scope: one scope with multiple repos (one admitted
//     and selected, one utility-only full-gen, one delta_generation=true) plus
//     cross-scope overlay enrichment reuses the exact scope repository facts
//     with 0 redundant calls and preserves delta vs full-generation retract truth.
func TestWorkloadMaterializationFallbackAndMultiRepoTruth(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()

	t.Run("custom_input_loader_falls_back_to_loadScopeRepositoryFacts", func(t *testing.T) {
		t.Parallel()
		factLoader := &countingProjectedFactLoader{
			envelopes: []facts.Envelope{{
				FactID:   "fact-repo-custom",
				FactKind: factload.FactKindRepository,
				Payload: map[string]any{
					"graph_id": "repo-route-only",
					"name":     "route-only",
				},
				ObservedAt: now,
			}},
		}
		publisher := &recordingGraphProjectionPhasePublisher{}
		handler := WorkloadMaterializationHandler{
			FactLoader:     factLoader,
			InputLoader:    &stubWorkloadProjectionInputLoader{},
			Materializer:   NewWorkloadMaterializer(&recordingCypherExecutor{}),
			PhasePublisher: publisher,
		}

		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-wm-custom-fallback",
			ScopeID:      "scope-route-only",
			GenerationID: "gen-1",
			SourceSystem: "git",
			Domain:       DomainWorkloadMaterialization,
			EntityKeys:   []string{"repo-route-only"},
			EnqueuedAt:   now,
			AvailableAt:  now,
			Status:       IntentStatusPending,
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.Status != ResultStatusSucceeded || res.CanonicalWrites != 0 {
			t.Fatalf("Result = %+v, want succeeded 0 writes", res)
		}
		if len(factLoader.kindCalls) != 1 || !slices.Equal(factLoader.kindCalls[0], []string{factload.FactKindRepository}) {
			t.Fatalf("fallback ListFactsByKind calls = %v, want [[repository]]", factLoader.kindCalls)
		}
		wantKey := gpphase.WorkloadMaterializationRepoReadinessKey("scope-route-only", "repo-route-only", "gen-1")
		if !publishedReadinessKey(publisher, wantKey) {
			t.Fatalf("fallback path did not publish repo readiness key %+v", wantKey)
		}
	})

	t.Run("multi_repo_scope_with_delta_and_cross_scope_overlay_preserves_truth", func(t *testing.T) {
		t.Parallel()
		factLoader := &countingProjectedFactLoader{
			envelopes: []facts.Envelope{
				{
					FactID:   "repo-alpha",
					FactKind: factload.FactKindRepository,
					Payload: map[string]any{
						"graph_id": "repo-alpha",
						"name":     "alpha-api",
					},
					ObservedAt: now,
				},
				{
					FactID:   "repo-beta",
					FactKind: factload.FactKindRepository,
					Payload: map[string]any{
						"graph_id": "repo-beta",
						"name":     "beta-docs",
					},
					ObservedAt: now,
				},
				{
					FactID:   "repo-gamma-delta",
					FactKind: factload.FactKindRepository,
					Payload: map[string]any{
						"graph_id":         "repo-gamma",
						"name":             "gamma-delta",
						"delta_generation": true,
					},
					ObservedAt: now,
				},
				{
					FactID:   "file-alpha",
					FactKind: factload.FactKindFile,
					Payload: map[string]any{
						"repo_id": "repo-alpha",
						"parsed_file_data": map[string]any{
							"k8s_resources": []any{
								map[string]any{"name": "alpha-api", "kind": "Deployment", "namespace": "production"},
							},
						},
					},
					ObservedAt: now,
				},
			},
			overlayByScope: map[string][]facts.Envelope{
				"scope-deploy-overlay": {{
					FactID:   "file-deploy-overlay",
					FactKind: factload.FactKindFile,
					Payload: map[string]any{
						"repo_id":       "repo-deploy-ext",
						"relative_path": "overlays/staging/app.yaml",
						"parsed_file_data": map[string]any{
							"argocd_applications": []any{map[string]any{"dest_namespace": "staging"}},
						},
					},
					ObservedAt: now,
				}},
			},
		}
		relLoader := &stubResolvedRelationshipLoader{
			resolved: []relationships.ResolvedRelationship{{
				SourceRepoID:     "repo-alpha",
				TargetRepoID:     "repo-deploy-ext",
				RelationshipType: relationships.RelDeploysFrom,
				Details: map[string]any{
					"evidence_kinds": []any{string(relationships.EvidenceKindArgoCDApplicationSetDeploySource)},
				},
			}},
		}
		executor := &recordingCypherExecutor{}
		handler := WorkloadMaterializationHandler{
			FactLoader:     factLoader,
			ResolvedLoader: relLoader,
			InputLoader: CorrelatedWorkloadProjectionInputLoader{
				FactLoader:     factLoader,
				ResolvedLoader: relLoader,
				ScopeResolver: stubRepoPhaseScopeResolver{
					identities: map[string]RepoScopeIdentity{
						"repo-deploy-ext": {ScopeID: "scope-deploy-overlay", GenerationID: "gen-overlay"},
					},
				},
			},
			Materializer: NewWorkloadMaterializer(executor),
		}

		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:        "intent-wm-multi-repo",
			ScopeID:         "scope-multi",
			GenerationID:    "gen-multi",
			SourceSystem:    "git",
			Domain:          DomainWorkloadMaterialization,
			EntityKeys:      []string{"repo-alpha"},
			RelatedScopeIDs: []string{"scope-multi"},
			EnqueuedAt:      now,
			AvailableAt:     now,
			Status:          IntentStatusPending,
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if res.Status != ResultStatusSucceeded || res.CanonicalWrites == 0 {
			t.Fatalf("Result = %+v, want succeeded with writes", res)
		}
		if factLoader.projectedCalls != 1 || factLoader.overlayCalls != 1 {
			t.Fatalf("projectedCalls=%d overlayCalls=%d, want 1 and 1", factLoader.projectedCalls, factLoader.overlayCalls)
		}
		if len(factLoader.kindCalls) != 0 || factLoader.listFactsCalls != 0 {
			t.Fatalf("redundant repo fact calls = kind:%v listFacts:%d, want 0", factLoader.kindCalls, factLoader.listFactsCalls)
		}
		// Full-generation retract must cover repo-alpha and repo-beta, but NOT repo-gamma (delta_generation=true).
		var retractedRepos []string
		for _, call := range executor.calls {
			if !containsRecordedCypher([]recordedCypherCall{call}, "-[rel:DEFINES]->") || !containsRecordedCypher([]recordedCypherCall{call}, "DELETE rel") {
				continue
			}
			rows, _ := call.params["rows"].([]map[string]any)
			for _, row := range rows {
				if id, ok := row["repo_id"].(string); ok {
					retractedRepos = append(retractedRepos, id)
				}
			}
		}
		slices.Sort(retractedRepos)
		if want := []string{"repo-alpha", "repo-beta"}; !slices.Equal(retractedRepos, want) {
			t.Fatalf("full-generation retracted repos = %v, want %v (delta repo-gamma must stay excluded)", retractedRepos, want)
		}
	})
}

type failingPhasePublisher struct {
	err   error
	calls int
}

func (p *failingPhasePublisher) PublishGraphProjectionPhases(_ context.Context, _ []gpphase.PhaseState) error {
	p.calls++
	return p.err
}

type failingPresenceWriter struct {
	err error
}

func (w failingPresenceWriter) Upsert(context.Context, []gpphase.EndpointPresenceRow) error {
	return nil
}
func (w failingPresenceWriter) RetractScope(context.Context, []string) error { return nil }
func (w failingPresenceWriter) RetractStaleRepoGenerations(context.Context, gpphase.Keyspace, string, string, []string) error {
	return w.err
}

type failingReopenFingerprintRecorder struct {
	err   error
	calls int
}

func (r *failingReopenFingerprintRecorder) RecordWorkloadMaterializationReopenFingerprint(
	context.Context,
	string,
	time.Time,
	reducercontract.ResolvedReadFingerprint,
) error {
	r.calls++
	return r.err
}

type failingGroupExecutor struct {
	err   error
	calls int
}

func (e *failingGroupExecutor) ExecuteCypher(context.Context, string, map[string]any) error {
	return e.err
}

func (e *failingGroupExecutor) Execute(_ context.Context, _ contractwrite.Statement) error {
	return e.err
}

func (e *failingGroupExecutor) ExecuteGroup(ctx context.Context, _ []contractwrite.Statement) error {
	e.calls++
	return e.err
}

type errFactLoaderStub struct {
	err       error
	envelopes []facts.Envelope
}

func (l errFactLoaderStub) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return l.envelopes, l.err
}

func (l errFactLoaderStub) ListFactsByKind(context.Context, string, string, []string) ([]facts.Envelope, error) {
	return l.envelopes, l.err
}

type probeOnlyStub struct{}

func (probeOnlyStub) ScopeMayHoldWorkloadCandidates(context.Context, string, string) (bool, error) {
	return true, nil
}

type candOnlyStub struct{}

func (candOnlyStub) ListScopeWorkloadCandidateFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, nil
}

type overlayOnlyStub struct{}

func (overlayOnlyStub) ListScopeOverlayEnvironmentFileFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, nil
}

func TestWorkloadMaterializationRepoPhaseAndHandlerGuards(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("publishRepoReadinessPhasesWithRepair_guards_and_error_wrapping", func(t *testing.T) {
		t.Parallel()
		noPresence := failingPresenceWriter{err: errors.New("presence writer must not run when guarded")}
		if err := publishRepoReadinessPhasesWithRepair(ctx, nil, nil, noPresence, "s1", "g1", []string{"repo-1"}, now); err != nil {
			t.Fatalf("nil publisher error = %v, want nil", err)
		}
		pub := &failingPhasePublisher{err: errors.New("should not run")}
		if err := publishRepoReadinessPhasesWithRepair(ctx, pub, nil, noPresence, "s1", "g1", nil, now); err != nil {
			t.Fatalf("empty repos error = %v, want nil", err)
		}
		if pub.calls != 0 {
			t.Fatalf("publisher calls on empty repos = %d, want 0", pub.calls)
		}

		errPub := errors.New("phase publish boom")
		pubFail := &failingPhasePublisher{err: errPub}
		if err := publishRepoReadinessPhasesWithRepair(ctx, pubFail, nil, nil, "s1", "g1", []string{"repo-1"}, now); !errors.Is(err, errPub) {
			t.Fatalf("publish error = %v, want wrapped %v", err, errPub)
		}

		errRetract := errors.New("presence retract boom")
		if err := retractStaleRepoReadinessPresence(ctx, failingPresenceWriter{err: errRetract}, "s1", "g1", []string{"repo-1"}); !errors.Is(err, errRetract) {
			t.Fatalf("retract error = %v, want wrapped %v", err, errRetract)
		}
	})

	t.Run("recordWorkloadMaterializationReopenFingerprint_guards_and_wrapping", func(t *testing.T) {
		t.Parallel()
		claimed := now
		fpInputs := WorkloadProjectionInputs{
			ResolvedFingerprinted: true,
			ResolvedFingerprint:   reducercontract.ResolvedReadFingerprint{Value: "fp-1"},
		}
		claimedIntent := reducercontract.Intent{IntentID: "i1", ClaimedAt: &claimed}

		if err := (WorkloadMaterializationHandler{}).recordWorkloadMaterializationReopenFingerprint(ctx, claimedIntent, fpInputs); err != nil {
			t.Fatalf("nil recorder error = %v, want nil", err)
		}

		rec := &failingReopenFingerprintRecorder{err: errors.New("should not run")}
		h := WorkloadMaterializationHandler{ReopenFingerprintRecorder: rec}
		if err := h.recordWorkloadMaterializationReopenFingerprint(ctx, claimedIntent, WorkloadProjectionInputs{}); err != nil {
			t.Fatalf("unfingerprinted error = %v, want nil", err)
		}
		if err := h.recordWorkloadMaterializationReopenFingerprint(ctx, reducercontract.Intent{IntentID: "i1"}, fpInputs); err != nil {
			t.Fatalf("unclaimed error = %v, want nil", err)
		}
		if rec.calls != 0 {
			t.Fatalf("recorder calls when guarded = %d, want 0", rec.calls)
		}

		errFP := errors.New("fingerprint record boom")
		hFail := WorkloadMaterializationHandler{ReopenFingerprintRecorder: &failingReopenFingerprintRecorder{err: errFP}}
		if err := hFail.recordWorkloadMaterializationReopenFingerprint(ctx, claimedIntent, fpInputs); !errors.Is(err, errFP) {
			t.Fatalf("record error = %v, want wrapped %v", err, errFP)
		}
	})

	t.Run("executeBatchedGroup_propagates_and_succeeds", func(t *testing.T) {
		t.Parallel()
		errExec := errors.New("group exec boom")
		mFail := NewWorkloadMaterializer(&failingGroupExecutor{err: errExec})
		rows := []map[string]any{{"id": "1"}}
		if err := mFail.executeBatchedGroup(ctx, []string{"RETURN 1"}, rows); !errors.Is(err, errExec) {
			t.Fatalf("executeBatchedGroup error = %v, want %v", err, errExec)
		}
		okExec := &failingGroupExecutor{}
		mOK := NewWorkloadMaterializer(okExec)
		if err := mOK.executeBatchedGroup(ctx, []string{"RETURN 1"}, rows); err != nil {
			t.Fatalf("executeBatchedGroup ok error = %v, want nil", err)
		}
		if okExec.calls != 1 {
			t.Fatalf("ExecuteCypherGroup calls = %d, want 1", okExec.calls)
		}
	})

	t.Run("repoFactCapture_and_capturingFactLoader_guards", func(t *testing.T) {
		t.Parallel()
		repoEnv := []facts.Envelope{{FactID: "f1", FactKind: factload.FactKindRepository}}

		capScope := &repoFactCapture{scopeID: "s1", generationID: "g1"}
		capScope.record("s-other", "g1", repoEnv)
		capScope.record("s1", "g-other", repoEnv)
		if capScope.loaded {
			t.Fatal("record matched wrong scope or generation")
		}

		errLoad := errors.New("load boom")
		capErr := &repoFactCapture{scopeID: "s1", generationID: "g1"}
		clErr := capturingFactLoader{base: errFactLoaderStub{err: errLoad, envelopes: repoEnv}, capture: capErr}
		if _, err := clErr.ListFacts(ctx, "s1", "g1"); !errors.Is(err, errLoad) || capErr.loaded {
			t.Fatalf("ListFacts error path: err=%v loaded=%v", err, capErr.loaded)
		}
		if _, err := clErr.ListFactsByKind(ctx, "s1", "g1", []string{factload.FactKindRepository}); !errors.Is(err, errLoad) || capErr.loaded {
			t.Fatalf("ListFactsByKind error path: err=%v loaded=%v", err, capErr.loaded)
		}

		capOK := &repoFactCapture{scopeID: "s1", generationID: "g1"}
		clOK := capturingFactLoader{base: errFactLoaderStub{envelopes: repoEnv}, capture: capOK}
		if _, err := clOK.ListFactsByKind(ctx, "s1", "g1", []string{factload.FactKindFile}); err != nil || capOK.loaded {
			t.Fatalf("ListFactsByKind non-repo kind path: err=%v loaded=%v", err, capOK.loaded)
		}
		if _, err := clOK.ListFacts(ctx, "s1", "g1"); err != nil || !capOK.loaded {
			t.Fatalf("ListFacts ok path: err=%v loaded=%v", err, capOK.loaded)
		}
	})

	t.Run("wrapRepoFactsCapture_preserves_all_eight_optional_interface_combinations", func(t *testing.T) {
		t.Parallel()
		base := errFactLoaderStub{}
		capture := &repoFactCapture{scopeID: "s1", generationID: "g1"}
		cases := []struct {
			name        string
			loader      factload.FactLoader
			wantProbe   bool
			wantCand    bool
			wantOverlay bool
		}{
			{"none", base, false, false, false},
			{"probe", struct {
				errFactLoaderStub
				probeOnlyStub
			}{}, true, false, false},
			{"cand", struct {
				errFactLoaderStub
				candOnlyStub
			}{}, false, true, false},
			{"overlay", struct {
				errFactLoaderStub
				overlayOnlyStub
			}{}, false, false, true},
			{"probe+cand", struct {
				errFactLoaderStub
				probeOnlyStub
				candOnlyStub
			}{}, true, true, false},
			{"probe+overlay", struct {
				errFactLoaderStub
				probeOnlyStub
				overlayOnlyStub
			}{}, true, false, true},
			{"cand+overlay", struct {
				errFactLoaderStub
				candOnlyStub
				overlayOnlyStub
			}{}, false, true, true},
			{"probe+cand+overlay", struct {
				errFactLoaderStub
				probeOnlyStub
				candOnlyStub
				overlayOnlyStub
			}{}, true, true, true},
		}
		for _, tc := range cases {
			wrapped := wrapRepoFactsCapture(tc.loader, capture)
			_, gotProbe := wrapped.(factload.WorkloadCandidateProbe)
			_, gotCand := wrapped.(scopeWorkloadCandidateFactLoader)
			_, gotOverlay := wrapped.(scopeOverlayEnvironmentFileFactLoader)
			if gotProbe != tc.wantProbe || gotCand != tc.wantCand || gotOverlay != tc.wantOverlay {
				t.Fatalf("%s: got (probe=%v,cand=%v,overlay=%v), want (%v,%v,%v)",
					tc.name, gotProbe, gotCand, gotOverlay, tc.wantProbe, tc.wantCand, tc.wantOverlay)
			}
		}
	})

	t.Run("loadProjectionInputs_pointer_correlated_loader_nil_fact_loader_guard", func(t *testing.T) {
		t.Parallel()
		intent := reducercontract.Intent{ScopeID: "s1", GenerationID: "g1", EntityKeys: []string{"repo-1"}}
		if _, _, err := (WorkloadMaterializationHandler{InputLoader: &CorrelatedWorkloadProjectionInputLoader{}}).loadProjectionInputs(ctx, intent); err == nil {
			t.Fatal("pointer *CorrelatedWorkloadProjectionInputLoader with nil FactLoader returned nil error")
		}
	})
}
