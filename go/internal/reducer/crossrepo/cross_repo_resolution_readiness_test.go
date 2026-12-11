// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func TestCrossRepoResolutionGatesUntilBackwardEvidenceCommitted(t *testing.T) {
	t.Parallel()

	evidenceLoader := &fakeEvidenceFactLoader{
		facts: []relationships.EvidenceFact{
			{
				EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
				RelationshipType: relationships.RelProvisionsDependencyFor,
				SourceRepoID:     "infra-repo",
				TargetRepoID:     "app-repo",
				Confidence:       0.99,
			},
		},
	}
	intentWriter := &recordingRepoDependencyIntentWriter{}
	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: evidenceLoader,
		IntentWriter:   intentWriter,
		ReadinessLookup: func(key gpphase.PhaseKey, phase gpphase.Phase) (bool, bool) {
			if got, want := key.ScopeID, "scope-1"; got != want {
				t.Fatalf("ScopeID = %q, want %q", got, want)
			}
			if got, want := key.AcceptanceUnitID, "scope-1"; got != want {
				t.Fatalf("AcceptanceUnitID = %q, want %q", got, want)
			}
			if got, want := key.SourceRunID, "gen-1"; got != want {
				t.Fatalf("SourceRunID = %q, want %q", got, want)
			}
			if got, want := key.GenerationID, "gen-1"; got != want {
				t.Fatalf("GenerationID = %q, want %q", got, want)
			}
			if got, want := key.Keyspace, gpphase.KeyspaceCrossRepoEvidence; got != want {
				t.Fatalf("Keyspace = %q, want %q", got, want)
			}
			if got, want := phase, gpphase.PhaseBackwardEvidenceCommitted; got != want {
				t.Fatalf("phase = %q, want %q", got, want)
			}
			return false, false
		},
	}

	count, err := handler.Resolve(context.Background(), "scope-1", "gen-1")
	if err == nil {
		t.Fatal("Resolve() error = nil, want backward-evidence deferral")
	}
	var deferral BackwardEvidenceNotReadyError
	if !errors.As(err, &deferral) {
		t.Fatalf("Resolve() error type = %T, want BackwardEvidenceNotReadyError", err)
	}
	if !deferral.Retryable() {
		t.Fatal("deferral Retryable() = false, want true so the queue re-runs the scope")
	}
	if got, want := deferral.FailureClass(), CrossRepoBackwardEvidenceNotReadyFailureClass; got != want {
		t.Fatalf("deferral FailureClass() = %q, want %q", got, want)
	}
	if count != 0 {
		t.Fatalf("Resolve() = %d, want 0 when readiness is missing", count)
	}
	if evidenceLoader.calls != 0 {
		t.Fatalf("evidence loader calls = %d, want 0 when gated", evidenceLoader.calls)
	}
	if len(intentWriter.rows) != 0 {
		t.Fatalf("intent writes = %d, want 0 when gated", len(intentWriter.rows))
	}
}

type recordingActivationPersister struct {
	activated map[string]bool
}

func (p *recordingActivationPersister) UpsertCandidates(context.Context, string, []relationships.Candidate) error {
	return nil
}

func (p *recordingActivationPersister) UpsertResolved(context.Context, string, []relationships.ResolvedRelationship) (ResolvedUpsertResult, error) {
	return ResolvedUpsertResult{}, nil
}

func (p *recordingActivationPersister) ActivateResolutionGeneration(_ context.Context, generationID, _ string) error {
	if p.activated == nil {
		p.activated = map[string]bool{}
	}
	p.activated[generationID] = true
	return nil
}

// TestCrossRepoResolutionUnblocksInapplicableActivationAndDownstreamCorrelation
// proves that when an activation obligation has terminally retired as
// inapplicable (for example, a repo_id collision loser or a generation with no
// repository fact), cross-repo resolution bypasses the absent
// backward_evidence_committed phase, activates the resolution generation, and
// unblocks downstream deployable_unit_correlation and workload_materialization
// through EvaluateOwnGate — while preserving BackwardEvidenceNotReadyError when
// backward evidence is genuinely still in flight and failing closed on lookup
// errors.
func TestCrossRepoResolutionUnblocksInapplicableActivationAndDownstreamCorrelation(t *testing.T) {
	t.Parallel()

	notReady := func(gpphase.PhaseKey, gpphase.Phase) (bool, bool) { return false, false }

	t.Run("inapplicable_obligation_unblocks_resolution_and_downstream_own_gate", func(t *testing.T) {
		t.Parallel()

		persister := &recordingActivationPersister{}
		evidenceLoader := &fakeEvidenceFactLoader{}
		intentWriter := &recordingRepoDependencyIntentWriter{}
		handler := CrossRepoRelationshipHandler{
			EvidenceLoader:  evidenceLoader,
			IntentWriter:    intentWriter,
			Persister:       persister,
			ReadinessLookup: notReady,
			BackwardEvidenceInapplicable: func(_ context.Context, scopeID, generationID string) (bool, error) {
				if scopeID != "git:collision-loser" || generationID != "gen-loser-1" {
					t.Fatalf("unexpected lookup (%q, %q)", scopeID, generationID)
				}
				return true, nil
			},
		}

		_, err := handler.Resolve(context.Background(), "git:collision-loser", "gen-loser-1")
		if err != nil {
			t.Fatalf("Resolve(inapplicable) error = %v, want nil", err)
		}
		if !persister.activated["gen-loser-1"] {
			t.Fatal("resolution generation was not activated for inapplicable obligation")
		}
		if evidenceLoader.calls != 1 {
			t.Fatalf("evidenceLoader.calls = %d, want 1", evidenceLoader.calls)
		}

		activeLookup := func(genID string) (bool, error) { return persister.activated[genID], nil }
		for _, domain := range []reducercontract.Domain{
			reducercontract.DomainDeployableUnitCorrelation,
			reducercontract.DomainWorkloadMaterialization,
		} {
			verdict := EvaluateOwnGate(
				context.Background(),
				activeLookup,
				nil,
				reducercontract.Intent{
					Domain:       domain,
					ScopeID:      "git:collision-loser",
					GenerationID: "gen-loser-1",
				},
				true,
				time.Now().UTC(),
			)
			if !verdict.Ready || verdict.Err != nil {
				t.Fatalf("EvaluateOwnGate(%s) = %+v, want Ready=true Err=nil", domain, verdict)
			}
		}
	})

	t.Run("active_backward_evidence_in_flight_still_defers", func(t *testing.T) {
		t.Parallel()

		persister := &recordingActivationPersister{}
		evidenceLoader := &fakeEvidenceFactLoader{}
		intentWriter := &recordingRepoDependencyIntentWriter{}
		handler := CrossRepoRelationshipHandler{
			EvidenceLoader:  evidenceLoader,
			IntentWriter:    intentWriter,
			Persister:       persister,
			ReadinessLookup: notReady,
			BackwardEvidenceInapplicable: func(context.Context, string, string) (bool, error) {
				return false, nil
			},
		}

		_, err := handler.Resolve(context.Background(), "git:active-repo", "gen-active-1")
		var deferral BackwardEvidenceNotReadyError
		if !errors.As(err, &deferral) {
			t.Fatalf("Resolve(in-flight) error = %v, want BackwardEvidenceNotReadyError", err)
		}
		if persister.activated["gen-active-1"] || evidenceLoader.calls != 0 {
			t.Fatalf("in-flight scope must remain gated: activated=%v loaderCalls=%d",
				persister.activated["gen-active-1"], evidenceLoader.calls)
		}
	})

	t.Run("inapplicable_lookup_error_fails_closed", func(t *testing.T) {
		t.Parallel()

		dbErr := errors.New("postgres read timeout")
		persister := &recordingActivationPersister{}
		handler := CrossRepoRelationshipHandler{
			EvidenceLoader:  &fakeEvidenceFactLoader{},
			IntentWriter:    &recordingRepoDependencyIntentWriter{},
			Persister:       persister,
			ReadinessLookup: notReady,
			BackwardEvidenceInapplicable: func(context.Context, string, string) (bool, error) {
				return false, dbErr
			},
		}

		_, err := handler.Resolve(context.Background(), "git:active-repo", "gen-active-1")
		if !errors.Is(err, dbErr) {
			t.Fatalf("Resolve(lookup error) = %v, want wrapped %v", err, dbErr)
		}
		if persister.activated["gen-active-1"] {
			t.Fatal("lookup error must never bypass readiness gate")
		}
	})
}

func TestCrossRepoBackwardEvidenceReadinessBoundaries(t *testing.T) {
	prefetchErr := errors.New("phase prefetch failed")
	hPrefetch := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{},
		IntentWriter:   &recordingRepoDependencyIntentWriter{},
		Persister:      &recordingActivationPersister{},
		ReadinessPrefetch: func(context.Context, []gpphase.PhaseKey, gpphase.Phase) (gpphase.ReadinessLookup, error) {
			return nil, prefetchErr
		},
	}
	if _, err := hPrefetch.Resolve(context.Background(), "git:repo-a", "gen-1"); !errors.Is(err, prefetchErr) {
		t.Fatalf("Resolve(prefetch err) = %v, want wrapped %v", err, prefetchErr)
	}

	// (ready=true, found=false) and (ready=false, found=true) must both stay gated (kills && -> ||).
	for _, tc := range []struct {
		name  string
		ready bool
		found bool
	}{
		{name: "ready_but_not_found", ready: true, found: false},
		{name: "found_but_not_ready", ready: false, found: true},
	} {
		h := CrossRepoRelationshipHandler{
			EvidenceLoader: &fakeEvidenceFactLoader{},
			IntentWriter:   &recordingRepoDependencyIntentWriter{},
			Persister:      &recordingActivationPersister{},
			ReadinessLookup: func(gpphase.PhaseKey, gpphase.Phase) (bool, bool) {
				return tc.ready, tc.found
			},
		}
		_, err := h.Resolve(context.Background(), "git:repo-a", "gen-1")
		var deferral BackwardEvidenceNotReadyError
		if !errors.As(err, &deferral) {
			t.Fatalf("%s: err = %v, want BackwardEvidenceNotReadyError", tc.name, err)
		}
	}

	// Warning log fires only when hasReadinessKey && readinessLookup == nil (kills && -> ||).
	buf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn})
	})

	hConfigured := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{},
		IntentWriter:   &recordingRepoDependencyIntentWriter{},
		Persister:      &recordingActivationPersister{},
		ReadinessLookup: func(gpphase.PhaseKey, gpphase.Phase) (bool, bool) {
			return true, true
		},
	}
	if _, err := hConfigured.Resolve(context.Background(), "git:repo-a", "gen-1"); err != nil {
		t.Fatalf("Resolve(ready) error = %v", err)
	}
	if strings.Contains(buf.String(), "readiness lookup not configured") {
		t.Fatalf("configured ReadinessLookup must not log missing-lookup warning:\n%s", buf.String())
	}
}
