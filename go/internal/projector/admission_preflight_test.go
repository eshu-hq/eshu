// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

type stubAdmissionTimeoutError struct {
	reason string
	depth  int64
}

func (e stubAdmissionTimeoutError) Error() string {
	return "reducer admission wait timed out: deferred before fact load"
}
func (stubAdmissionTimeoutError) Retryable() bool          { return true }
func (stubAdmissionTimeoutError) IsAdmissionTimeout() bool { return true }
func (stubAdmissionTimeoutError) FailureClass() string {
	return string(failure.FailureClassAdmissionTimeout)
}

type stubAdmissionPrechecker struct {
	err   error
	calls int
}

func (s *stubAdmissionPrechecker) CheckAdmission(context.Context) error {
	s.calls++
	return s.err
}

type stubAdmissionFactCounter struct {
	calls int
}

func (c *stubAdmissionFactCounter) CountFacts(context.Context, string, string) (int, error) {
	c.calls++
	return 20000, nil
}

type stubAdmissionHeartbeater struct {
	calls int
}

func (h *stubAdmissionHeartbeater) Heartbeat(context.Context, ScopeGenerationWork) error {
	h.calls++
	return nil
}

type stubAdmissionWorkSource struct{}

func (stubAdmissionWorkSource) Claim(context.Context) (ScopeGenerationWork, bool, error) {
	return ScopeGenerationWork{}, false, nil
}

func testAdmissionPreflightWork() ScopeGenerationWork {
	return ScopeGenerationWork{
		WorkItemID:   "wi-11435",
		AttemptCount: 2,
		Scope: scope.IngestionScope{
			ScopeID:      "git-repository-scope:repo-big",
			ScopeKind:    scope.KindRepository,
			SourceSystem: "git",
		},
		Generation: scope.ScopeGeneration{
			ScopeID:      "git-repository-scope:repo-big",
			GenerationID: "gen-big-1",
		},
	}
}

func TestAdmissionPreflightDefersBeforeLoadHeartbeatAndSemaphore(t *testing.T) {
	t.Parallel()

	cause := stubAdmissionTimeoutError{reason: "high_water", depth: 10500}
	prechecker := &stubAdmissionPrechecker{err: cause}
	factStore := &stubFactStore{}
	runner := &stubProjectionRunner{}
	sink := &stubProjectorWorkSink{}
	heartbeater := &stubAdmissionHeartbeater{}
	factCounter := &stubAdmissionFactCounter{}

	svc := Service{
		WorkSource:          stubAdmissionWorkSource{},
		FactStore:           factStore,
		Runner:              runner,
		WorkSink:            sink,
		Heartbeater:         heartbeater,
		HeartbeatInterval:   time.Millisecond,
		DeltaBaselineFence:  &fakeDeltaBaselineFence{},
		WriteMarker:         &fakeWriteMarker{},
		AdmissionPrechecker: prechecker,
		FactCounter:         factCounter,
		LargeGenThreshold:   1000,
	}
	svc.InitLargeGenSemaphore()

	if err := svc.processWork(context.Background(), testAdmissionPreflightWork(), 0); err != nil {
		t.Fatalf("processWork() error = %v, want nil", err)
	}
	if prechecker.calls != 1 {
		t.Fatalf("CheckAdmission calls = %d, want 1", prechecker.calls)
	}
	if factStore.loadCalls != 0 {
		t.Fatalf("LoadProjectionFacts calls = %d, want 0 when admission pre-check defers", factStore.loadCalls)
	}
	if factCounter.calls != 0 {
		t.Fatalf("CountFacts calls = %d, want 0 when admission pre-check defers", factCounter.calls)
	}
	if heartbeater.calls != 0 {
		t.Fatalf("Heartbeat calls = %d, want 0 when admission pre-check defers", heartbeater.calls)
	}
	if runner.runCalls != 0 {
		t.Fatalf("Runner.Project calls = %d, want 0 when admission pre-check defers", runner.runCalls)
	}
	if sink.ackCalls != 0 {
		t.Fatalf("WorkSink.Ack calls = %d, want 0", sink.ackCalls)
	}
	if sink.failCalls != 1 {
		t.Fatalf("WorkSink.Fail calls = %d, want 1", sink.failCalls)
	}
	if !errors.Is(sink.failedWith, cause) {
		t.Fatalf("WorkSink.Fail cause = %v, want %v", sink.failedWith, cause)
	}
	classified := failure.ClassifyFailure(sink.failedWith, "projector")
	if classified.FailureClass != failure.FailureClassAdmissionTimeout {
		t.Fatalf("ClassifyFailure().FailureClass = %q, want %q", classified.FailureClass, failure.FailureClassAdmissionTimeout)
	}
	if !failure.IsRetryable(sink.failedWith) {
		t.Fatal("fail cause must remain retryable")
	}
}

func TestAdmissionPreflightAdmitsAndProceedsToLoadAndAck(t *testing.T) {
	t.Parallel()

	prechecker := &stubAdmissionPrechecker{err: nil}
	factStore := &stubFactStore{}
	runner := &stubProjectionRunner{result: runtime.Result{}}
	sink := &stubProjectorWorkSink{}

	svc := Service{
		WorkSource:          stubAdmissionWorkSource{},
		FactStore:           factStore,
		Runner:              runner,
		WorkSink:            sink,
		DeltaBaselineFence:  &fakeDeltaBaselineFence{},
		WriteMarker:         &fakeWriteMarker{},
		AdmissionPrechecker: prechecker,
	}

	if err := svc.processWork(context.Background(), testAdmissionPreflightWork(), 0); err != nil {
		t.Fatalf("processWork() error = %v, want nil", err)
	}
	if prechecker.calls != 1 {
		t.Fatalf("CheckAdmission calls = %d, want 1", prechecker.calls)
	}
	if factStore.loadCalls != 1 {
		t.Fatalf("LoadProjectionFacts calls = %d, want 1", factStore.loadCalls)
	}
	if runner.runCalls != 1 {
		t.Fatalf("Runner.Project calls = %d, want 1", runner.runCalls)
	}
	if sink.ackCalls != 1 || sink.failCalls != 0 {
		t.Fatalf("ack=%d fail=%d, want ack=1 fail=0", sink.ackCalls, sink.failCalls)
	}
}

func TestAdmissionPreflightShutdownCancelDoesNotFailWork(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	prechecker := &stubAdmissionPrechecker{err: context.Canceled}
	factStore := &stubFactStore{}
	sink := &stubProjectorWorkSink{}

	svc := Service{
		WorkSource:          stubAdmissionWorkSource{},
		FactStore:           factStore,
		Runner:              &stubProjectionRunner{},
		WorkSink:            sink,
		DeltaBaselineFence:  &fakeDeltaBaselineFence{},
		WriteMarker:         &fakeWriteMarker{},
		AdmissionPrechecker: prechecker,
	}

	if err := svc.processWork(ctx, testAdmissionPreflightWork(), 0); err != nil {
		t.Fatalf("processWork(canceled) error = %v, want nil", err)
	}
	if factStore.loadCalls != 0 || sink.failCalls != 0 || sink.ackCalls != 0 {
		t.Fatalf("load=%d fail=%d ack=%d, want 0/0/0 on shutdown cancel", factStore.loadCalls, sink.failCalls, sink.ackCalls)
	}
}

func TestAdmissionPreflightClaimLostOnFailReturnsNil(t *testing.T) {
	t.Parallel()

	prechecker := &stubAdmissionPrechecker{err: stubAdmissionTimeoutError{reason: "high_water", depth: 10001}}
	factStore := &stubFactStore{}
	sink := &stubProjectorWorkSink{failErr: failure.ErrWorkClaimLost}

	svc := Service{
		WorkSource:          stubAdmissionWorkSource{},
		FactStore:           factStore,
		Runner:              &stubProjectionRunner{},
		WorkSink:            sink,
		DeltaBaselineFence:  &fakeDeltaBaselineFence{},
		WriteMarker:         &fakeWriteMarker{},
		AdmissionPrechecker: prechecker,
	}

	if err := svc.processWork(context.Background(), testAdmissionPreflightWork(), 0); err != nil {
		t.Fatalf("processWork(claim_lost) error = %v, want nil", err)
	}
	if factStore.loadCalls != 0 || sink.failCalls != 1 {
		t.Fatalf("load=%d fail=%d, want 0/1", factStore.loadCalls, sink.failCalls)
	}
}
