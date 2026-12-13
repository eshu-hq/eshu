// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// stubCompletionPersister simulates an append under an already-active
// generation: the rows persist, and the reported result carries the
// inserted count plus the full resolved repo scope the wake runs over.
type stubCompletionPersister struct {
	fakeResolutionPersister
	upsertResult ResolvedUpsertResult
	upsertErr    error
}

func (f *stubCompletionPersister) UpsertResolved(
	_ context.Context,
	_ string,
	resolved []relationships.ResolvedRelationship,
) (ResolvedUpsertResult, error) {
	if f.upsertErr != nil {
		return ResolvedUpsertResult{}, f.upsertErr
	}
	f.resolved = append(f.resolved, resolved...)
	return f.upsertResult, nil
}

func (f *stubCompletionPersister) ActivateResolutionGenerationForClaim(
	ctx context.Context,
	generationID string,
	scopeID string,
	_ string,
	_ time.Time,
) error {
	return f.ActivateResolutionGeneration(ctx, generationID, scopeID)
}

// stubCorrelationWaker records wake calls and returns a configured result.
// It deliberately does not model the wake predicate: which items reopen is
// the production SQL's contract, proven on live Postgres in the postgres
// package (#8294 review F4). These tests assert only the handler wiring:
// when the wake runs, with which repos, and that its failure fails the pass.
type stubCorrelationWaker struct {
	wakeCalls [][]string
	result    CompletionWakeResult
	wakeErr   error
}

func (w *stubCorrelationWaker) ReopenDeployableUnitCorrelationsForRepos(
	_ context.Context,
	repoIDs []string,
) (CompletionWakeResult, error) {
	if w.wakeErr != nil {
		return CompletionWakeResult{}, w.wakeErr
	}
	w.wakeCalls = append(w.wakeCalls, append([]string(nil), repoIDs...))
	return w.result, nil
}

// Regression test for #8294: the resolution pass that appends rows runs the
// completion wake over the resolved repo scope in that same pass, not at
// the next maintenance pass.
func TestCrossRepoResolutionWakesDeployableUnitCorrelationsOnInsertedRows(t *testing.T) {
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
	persister := &stubCompletionPersister{
		upsertResult: ResolvedUpsertResult{
			Inserted: 1,
			RepoIDs:  []string{"infra-repo", "app-repo"},
		},
	}
	waker := &stubCorrelationWaker{result: CompletionWakeResult{Reopened: 1}}
	handler := CrossRepoRelationshipHandler{
		EvidenceLoader:  evidenceLoader,
		IntentWriter:    &recordingRepoDependencyIntentWriter{sink: persister},
		Persister:       persister,
		CorrelationWake: waker,
	}

	if _, err := handler.Resolve(context.Background(), "scope-1", "gen-1"); err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if len(waker.wakeCalls) != 1 {
		t.Fatalf("wake calls = %d, want 1 in the same pass", len(waker.wakeCalls))
	}
	if got, want := waker.wakeCalls[0], []string{"infra-repo", "app-repo"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("wake repos = %v, want %v", got, want)
	}
}

// A retry whose upsert inserts nothing (the first pass autocommitted the
// rows, then its wake failed or the process died) must still run the wake
// over the resolved repos, or the lost wake never converges (#8294 review
// F3). Only an empty repo scope skips it.
func TestCrossRepoResolutionWakesOnRetryThatInsertedNothing(t *testing.T) {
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
	persister := &stubCompletionPersister{
		upsertResult: ResolvedUpsertResult{Inserted: 0, RepoIDs: []string{"infra-repo", "app-repo"}},
	}
	waker := &stubCorrelationWaker{}
	handler := CrossRepoRelationshipHandler{
		EvidenceLoader:  evidenceLoader,
		IntentWriter:    &recordingRepoDependencyIntentWriter{sink: persister},
		Persister:       persister,
		CorrelationWake: waker,
	}

	if _, err := handler.Resolve(context.Background(), "scope-1", "gen-1"); err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if len(waker.wakeCalls) != 1 {
		t.Fatalf("wake calls = %d, want 1 on a retry that inserted nothing", len(waker.wakeCalls))
	}
}

func TestCrossRepoResolutionWakeErrorFailsResolution(t *testing.T) {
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
	persister := &stubCompletionPersister{
		upsertResult: ResolvedUpsertResult{
			Inserted: 1,
			RepoIDs:  []string{"infra-repo", "app-repo"},
		},
	}
	waker := &stubCorrelationWaker{wakeErr: fmt.Errorf("wake unavailable")}
	handler := CrossRepoRelationshipHandler{
		EvidenceLoader:  evidenceLoader,
		IntentWriter:    &recordingRepoDependencyIntentWriter{sink: persister},
		Persister:       persister,
		CorrelationWake: waker,
	}

	if _, err := handler.Resolve(context.Background(), "scope-1", "gen-1"); err == nil {
		t.Fatal("Resolve() error = nil, want the wake failure to fail the pass so it retries")
	}
}

func TestCrossRepoResolutionWithoutWakerSucceeds(t *testing.T) {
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
	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: evidenceLoader,
		IntentWriter:   &recordingRepoDependencyIntentWriter{},
		Persister: &stubCompletionPersister{
			upsertResult: ResolvedUpsertResult{Inserted: 1, RepoIDs: []string{"app-repo"}},
		},
	}

	if _, err := handler.Resolve(context.Background(), "scope-1", "gen-1"); err != nil {
		t.Fatalf("Resolve() without a waker error = %v, want nil", err)
	}
}

type fakeContentionWakeErr struct{ msg string }

func (e fakeContentionWakeErr) Error() string          { return e.msg }
func (fakeContentionWakeErr) Retryable() bool          { return true }
func (fakeContentionWakeErr) ExpectedWait() bool       { return true }
func (fakeContentionWakeErr) FailureClass() string     { return CompletionWakeLockContentionFailureClass }
func (e fakeContentionWakeErr) FailureDetails() string { return e.msg }

// TestCrossRepoResolutionCompletionWakeContentionBound proves the #11875-D2
// 30-minute deferral bound: inside 30 minutes lock contention stays
// non-counting and expected-wait with a durable deferral marker; past 30
// minutes it transitions to the counting stale class; a reopen (new
// CycleStartedAt) resets the clock fresh.
func TestCrossRepoResolutionCompletionWakeContentionBound(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	claimedAt := t0
	makeHandler := func(now time.Time) CrossRepoRelationshipHandler {
		persister := &stubCompletionPersister{
			upsertResult: ResolvedUpsertResult{Inserted: 1, RepoIDs: []string{"infra-repo", "app-repo"}},
		}
		return CrossRepoRelationshipHandler{
			EvidenceLoader: &fakeEvidenceFactLoader{
				facts: []relationships.EvidenceFact{{
					EvidenceKind:     relationships.EvidenceKindTerraformAppRepo,
					RelationshipType: relationships.RelProvisionsDependencyFor,
					SourceRepoID:     "infra-repo",
					TargetRepoID:     "app-repo",
					Confidence:       0.99,
				}},
			},
			IntentWriter:    &recordingRepoDependencyIntentWriter{sink: persister},
			Persister:       persister,
			CorrelationWake: &stubCorrelationWaker{wakeErr: fakeContentionWakeErr{msg: "55P03 lock timeout"}},
			Now:             func() time.Time { return now },
		}
	}

	// First contention: non-counting, ExpectedWait=true, persists marker at t0.
	intent := reducercontract.Intent{
		IntentID:       "work-11875",
		ScopeID:        "scope-1",
		GenerationID:   "gen-1",
		ClaimedAt:      &claimedAt,
		CycleStartedAt: t0,
	}
	h1 := makeHandler(t0)
	_, err1 := h1.ResolveClaimed(context.Background(), intent)
	if err1 == nil {
		t.Fatal("first contention error = nil, want deferral error")
	}
	if !reducercontract.IsRetryable(err1) || !reducercontract.IsExpectedWait(err1) {
		t.Fatalf("first contention retryable=%v expectedWait=%v, want true/true",
			reducercontract.IsRetryable(err1), reducercontract.IsExpectedWait(err1))
	}
	var classed interface{ FailureClass() string }
	if !errors.As(err1, &classed) || classed.FailureClass() != CompletionWakeLockContentionFailureClass {
		t.Fatalf("first contention class = %v, want %q", err1, CompletionWakeLockContentionFailureClass)
	}
	var detailed interface{ FailureDetails() string }
	if !errors.As(err1, &detailed) || !strings.Contains(detailed.FailureDetails(), completionWakeContentionDeferralMarkerPrefix) {
		t.Fatalf("first contention details missing deferral marker: %v", err1)
	}
	var cause fakeContentionWakeErr
	if !errors.As(err1, &cause) {
		t.Fatalf("first contention lost underlying contention cause: %v", err1)
	}

	// At +29m in the same cycle: still non-counting, ExpectedWait=true, keeps t0 anchor.
	intent.Failure = &reducercontract.FailureRecord{
		FailureClass: classed.FailureClass(),
		Details:      detailed.FailureDetails(),
	}
	h2 := makeHandler(t0.Add(29 * time.Minute))
	_, err2 := h2.ResolveClaimed(context.Background(), intent)
	if !reducercontract.IsExpectedWait(err2) {
		t.Fatalf("at +29m expectedWait=false, want true: %v", err2)
	}
	classed = nil
	if !errors.As(err2, &classed) || classed.FailureClass() != CompletionWakeLockContentionFailureClass {
		t.Fatalf("at +29m class = %v, want %q", err2, CompletionWakeLockContentionFailureClass)
	}

	// At +31m in the same cycle: past 30m bound -> counting stale class, ExpectedWait=false.
	h3 := makeHandler(t0.Add(31 * time.Minute))
	_, err3 := h3.ResolveClaimed(context.Background(), intent)
	if !reducercontract.IsRetryable(err3) || reducercontract.IsExpectedWait(err3) {
		t.Fatalf("at +31m retryable=%v expectedWait=%v, want true/false",
			reducercontract.IsRetryable(err3), reducercontract.IsExpectedWait(err3))
	}
	classed = nil
	if !errors.As(err3, &classed) || classed.FailureClass() != CompletionWakeLockContentionStaleFailureClass {
		t.Fatalf("at +31m class = %v, want %q", err3, CompletionWakeLockContentionStaleFailureClass)
	}

	// Reopened row (new CycleStartedAt): prior-cycle marker resets clock fresh.
	reopened := intent
	reopened.CycleStartedAt = t0.Add(30 * time.Minute)
	h4 := makeHandler(t0.Add(35 * time.Minute))
	_, err4 := h4.ResolveClaimed(context.Background(), reopened)
	if !reducercontract.IsExpectedWait(err4) {
		t.Fatalf("reopened cycle expectedWait=false, want true: %v", err4)
	}
	classed = nil
	if !errors.As(err4, &classed) || classed.FailureClass() != CompletionWakeLockContentionFailureClass {
		t.Fatalf("reopened cycle class = %v, want %q", err4, CompletionWakeLockContentionFailureClass)
	}
}
