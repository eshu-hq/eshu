// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/contract/readiness"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/reader"
)

func testIntent(attempt int) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "i-1", ScopeID: "scope-1", GenerationID: "gen-2", Domain: "rp_s3_logs_to",
		EntityKeys: []string{"unit-1"}, AttemptCount: attempt,
	}
}

func readyLookup(ready bool) func(phase.PhaseKey, phase.Phase) (bool, bool) {
	return func(phase.PhaseKey, phase.Phase) (bool, bool) { return ready, true }
}

func newHandler(t *testing.T, r *fakeReader, w *fakeWriters) Handler {
	t.Helper()
	return Handler{
		Pack: pilotCompiled(t), Reader: r, Edges: w, AdmissionWriter: w,
		ReadinessLookup: readyLookup(true),
	}
}

func TestHandlerWritesAdmittedEdgeAndEveryDecision(t *testing.T) {
	t.Parallel()
	w := &fakeWriters{}
	r := &fakeReader{envs: []facts.Envelope{
		bucket("f-a", "a", "arn:a", "b"), bucket("f-b", "b", "arn:b", ""),
	}}
	res, err := newHandler(t, r, w).Handle(context.Background(), testIntent(1))
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("status = %v", res.Status)
	}
	if len(w.edgeRows) != 1 || len(w.edgeRows[0]) != 1 {
		t.Fatalf("edge writes = %v, want one batch of one row", w.edgeRows)
	}
	row := w.edgeRows[0][0]
	if row["source_uid"] != "arn:a" || row["target_uid"] != "arn:b" {
		t.Fatalf("edge row = %v", row)
	}
	if got := w.provs[0]; got.RulePack != "s3_logs_to" || got.GenerationID != "gen-2" || got.EvidenceSource == "" {
		t.Fatalf("provenance = %+v", got)
	}
	if len(w.retracts) != 1 || w.retracts[0].RulePack != "s3_logs_to" || w.retracts[0].ScopeIDs[0] != "scope-1" {
		t.Fatalf("retracts = %+v", w.retracts)
	}
	if len(w.admitted) == 0 {
		t.Fatal("no admission decisions written")
	}
	for _, d := range w.admitted {
		if d.Decision.DomainState == "" {
			t.Fatal("pack state not preserved in DomainState")
		}
	}
}

func TestHandlerFirstGenerationSkipsRetractButRetryDoesNot(t *testing.T) {
	t.Parallel()
	for attempt, wantRetract := range map[int]bool{1: false, 2: true} {
		w := &fakeWriters{}
		h := newHandler(t, &fakeReader{}, w)
		h.PriorGenerationCheck = func(context.Context, string, string) (bool, error) { return false, nil }
		if _, err := h.Handle(context.Background(), testIntent(attempt)); err != nil {
			t.Fatal(err)
		}
		if got := len(w.retracts) > 0; got != wantRetract {
			t.Fatalf("attempt %d retracted=%v, want %v", attempt, got, wantRetract)
		}
	}
}

// TestHandlerKeyedEdgePackNeverSkipsFirstGenerationRetract pins the upgrade
// guard: a pack whose edge output MERGEs on edge_identity_keys cannot match a
// pre-upgrade unkeyed edge, so even first-generation attempt 1 must run the
// same-owner retract or the legacy edge survives beside the keyed one.
func TestHandlerKeyedEdgePackNeverSkipsFirstGenerationRetract(t *testing.T) {
	t.Parallel()
	for _, attempt := range []int{1, 2} {
		w := &fakeWriters{}
		h := newHandler(t, &fakeReader{}, w)
		h.Pack.Pack.Outputs = slices.Clone(h.Pack.Pack.Outputs)
		for i := range h.Pack.Pack.Outputs {
			if h.Pack.Pack.Outputs[i].Kind == pack.OutputEdge {
				lit := "s3_logs_to"
				props := maps.Clone(h.Pack.Pack.Outputs[i].Properties)
				if props == nil {
					props = map[string]pack.Expr{}
				}
				props["writer_key"] = pack.Expr{Literal: &lit}
				h.Pack.Pack.Outputs[i].Properties = props
				h.Pack.Pack.Outputs[i].EdgeIdentityKeys = []string{"writer_key"}
			}
		}
		h.PriorGenerationCheck = func(context.Context, string, string) (bool, error) { return false, nil }
		skip, err := h.shouldSkipRetract(context.Background(), testIntent(attempt))
		if err != nil || skip {
			t.Fatalf("attempt %d shouldSkipRetract = %v, %v; want false, nil", attempt, skip, err)
		}
		if _, err := h.Handle(context.Background(), testIntent(attempt)); err != nil {
			t.Fatal(err)
		}
		if len(w.retracts) == 0 {
			t.Fatalf("attempt %d: keyed pack skipped the prior-output retract", attempt)
		}
	}
}

// TestHandlerPackDeclaresKeyedEdges keeps the skip optimization scoped to
// packs with no keyed edge output.
func TestHandlerPackDeclaresKeyedEdges(t *testing.T) {
	t.Parallel()
	h := newHandler(t, &fakeReader{}, &fakeWriters{})
	if h.packDeclaresKeyedEdges() {
		t.Fatal("unkeyed pilot pack reported keyed edges")
	}
	h.Pack.Pack.Outputs = slices.Clone(h.Pack.Pack.Outputs)
	h.Pack.Pack.Outputs = append(h.Pack.Pack.Outputs, pack.Output{Kind: pack.OutputNode, EdgeIdentityKeys: []string{"x"}})
	if h.packDeclaresKeyedEdges() {
		t.Fatal("non-edge output with identity keys counted as a keyed edge")
	}
	h.Pack.Pack.Outputs = append(h.Pack.Pack.Outputs, pack.Output{Kind: pack.OutputEdge, EdgeIdentityKeys: []string{"writer_key"}})
	if !h.packDeclaresKeyedEdges() {
		t.Fatal("keyed edge output not detected")
	}
}

func TestHandlerEmptyGenerationStillRetractsStaleOutputs(t *testing.T) {
	t.Parallel()
	w := &fakeWriters{}
	if _, err := newHandler(t, &fakeReader{}, w).Handle(context.Background(), testIntent(1)); err != nil {
		t.Fatal(err)
	}
	if len(w.retracts) != 1 || len(w.edgeRows) != 0 {
		t.Fatalf("retracts=%d edgeWrites=%d, want 1 and 0", len(w.retracts), len(w.edgeRows))
	}
}

func TestHandlerNotReadyDefersWithSharedClassAndBoundedAttrs(t *testing.T) {
	t.Parallel()
	h := newHandler(t, &fakeReader{}, &fakeWriters{})
	h.ReadinessLookup = readyLookup(false)
	_, err := h.Handle(context.Background(), testIntent(1))
	var nr NodesNotReadyError
	if !errors.As(err, &nr) {
		t.Fatalf("err = %v, want NodesNotReadyError", err)
	}
	if nr.FailureClass() != readiness.RulePackNodesNotReadyFailureClass || !nr.Retryable() {
		t.Fatalf("class=%q retryable=%v", nr.FailureClass(), nr.Retryable())
	}
	if nr.Domain != "rp_s3_logs_to" || nr.MissingPhase != "canonical_nodes_committed" {
		t.Fatalf("attrs = %+v", nr)
	}
}

func TestHandlerNilReadinessLookupFailsClosed(t *testing.T) {
	t.Parallel()
	h := newHandler(t, &fakeReader{}, &fakeWriters{})
	h.ReadinessLookup = nil
	if _, err := h.Handle(context.Background(), testIntent(1)); err == nil {
		t.Fatal("handler ran a readiness-gated pack without a lookup")
	}
}

func TestHandlerPreservesReaderRefusalTypes(t *testing.T) {
	t.Parallel()
	for name, cause := range map[string]error{
		"row limit":    &reader.RowLimitExceededError{Read: "list facts by kind", Limit: 10},
		"delta refuse": &reader.DeltaBaseRefusedError{ScopeID: "s", GenerationID: "g", Outcome: "base_missing"},
	} {
		h := newHandler(t, &fakeReader{err: fmt.Errorf("page: %w", cause)}, &fakeWriters{})
		_, err := h.Handle(context.Background(), testIntent(1))
		switch cause.(type) {
		case *reader.RowLimitExceededError:
			var target *reader.RowLimitExceededError
			if !errors.As(err, &target) {
				t.Fatalf("%s: lost *RowLimitExceededError: %v", name, err)
			}
		case *reader.DeltaBaseRefusedError:
			var target *reader.DeltaBaseRefusedError
			if !errors.As(err, &target) {
				t.Fatalf("%s: lost *DeltaBaseRefusedError: %v", name, err)
			}
		}
	}
}

func TestHandlerRejectsWrongDomain(t *testing.T) {
	t.Parallel()
	in := testIntent(1)
	in.Domain = reducercontract.DomainS3LogsToMaterialization
	if _, err := newHandler(t, &fakeReader{}, &fakeWriters{}).Handle(context.Background(), in); err == nil {
		t.Fatal("handler accepted a foreign domain")
	}
}

func TestEvaluateErrorTypesIntentCollision(t *testing.T) {
	t.Parallel()
	h := newHandler(t, &fakeReader{}, &fakeWriters{})
	err := h.evaluateError(context.Background(), testIntent(1), fmt.Errorf("%w: x", evaluator.ErrIntentCollision))
	var ic *IntentCollisionError
	if !errors.As(err, &ic) || !errors.Is(err, evaluator.ErrIntentCollision) {
		t.Fatalf("err = %v, want typed collision wrapping the evaluator error", err)
	}
	if ic.Retryable() || ic.FailureClass() != IntentCollisionFailureClass {
		t.Fatalf("collision must be terminal with its own class: %+v", ic)
	}
}

func TestHandlerPublishesDeclaredCanonicalNodesPhaseAfterWrite(t *testing.T) {
	t.Parallel()
	h := newHandler(t, &fakeReader{}, &fakeWriters{})
	h.Pack.PublishKeyspace = phase.KeyspaceSecurityGroupEndpointUID
	h.Pack.PublishPhase = phase.PhaseCanonicalNodesCommitted
	var published []phase.PhaseState
	h.PhasePublisher = phasePublisherFunc(func(_ context.Context, rows []phase.PhaseState) error {
		published = append(published, rows...)
		return nil
	})
	if _, err := h.Handle(context.Background(), testIntent(1)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(published) != 1 {
		t.Fatalf("published = %d, want 1", len(published))
	}
	if published[0].Key.Keyspace != phase.KeyspaceSecurityGroupEndpointUID || published[0].Phase != phase.PhaseCanonicalNodesCommitted {
		t.Fatalf("published = %+v", published[0])
	}
}

type phasePublisherFunc func(context.Context, []phase.PhaseState) error

func (f phasePublisherFunc) PublishGraphProjectionPhases(ctx context.Context, rows []phase.PhaseState) error {
	return f(ctx, rows)
}

func TestAdmissionStateMapping(t *testing.T) {
	t.Parallel()
	want := map[model.CandidateState]decision.AdmissionState{
		model.CandidateStateAdmitted:        decision.AdmissionStateAdmitted,
		model.CandidateStateRejected:        decision.AdmissionStateRejected,
		model.CandidateStateProvisional:     decision.AdmissionStateRejected,
		model.CandidateStateAmbiguous:       decision.AdmissionStateAmbiguous,
		model.CandidateStateConflict:        decision.AdmissionStateAmbiguous,
		model.CandidateStateStale:           decision.AdmissionStateStale,
		model.CandidateStateSuperseded:      decision.AdmissionStateStale,
		model.CandidateStateMissingEvidence: decision.AdmissionStateMissingEvidence,
	}
	for in, out := range want {
		got, err := admissionState(in)
		if err != nil || got != out {
			t.Errorf("admissionState(%s) = %s, %v; want %s", in, got, err, out)
		}
	}
	if _, err := admissionState("bogus"); err == nil {
		t.Error("unknown state mapped")
	}
}
