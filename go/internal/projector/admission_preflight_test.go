// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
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
	calls atomic.Int64
}

func (h *stubAdmissionHeartbeater) Heartbeat(context.Context, ScopeGenerationWork) error {
	h.calls.Add(1)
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
	if got := heartbeater.calls.Load(); got != 0 {
		t.Fatalf("Heartbeat calls = %d, want 0 when admission pre-check defers", got)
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

type pagedGenerationFactStore struct {
	pagesPerGen int
	rowsPerPage int
	pagesRead   atomic.Int64
	factsLoaded atomic.Int64
	loadCalls   atomic.Int64
}

func (s *pagedGenerationFactStore) LoadProjectionFacts(_ context.Context, work ScopeGenerationWork) (ProjectionFacts, error) {
	s.loadCalls.Add(1)
	total := s.pagesPerGen * s.rowsPerPage
	out := make([]facts.Envelope, 0, total)
	for range s.pagesPerGen {
		s.pagesRead.Add(1)
		for range s.rowsPerPage {
			out = append(out, facts.Envelope{
				ScopeID:      work.Scope.ScopeID,
				GenerationID: work.Generation.GenerationID,
				FactKind:     "code.entity",
			})
		}
	}
	s.factsLoaded.Add(int64(len(out)))
	return ProjectionFacts{Facts: out}, nil
}

type concurrentPrechecker struct {
	calls atomic.Int64
	err   error
}

func (c *concurrentPrechecker) CheckAdmission(context.Context) error {
	c.calls.Add(1)
	return c.err
}

// TestAdmissionPreflightConcurrentWorkersFailFastWithoutFactLoads proves that
// concurrent projector workers contending on processWork under admission
// deferral all fail fast via WorkSink.Fail with zero LoadProjectionFacts calls,
// zero heartbeats, and no data races or deadlocks.
func TestAdmissionPreflightConcurrentWorkersFailFastWithoutFactLoads(t *testing.T) {
	t.Parallel()

	const workers = 16
	cause := stubAdmissionTimeoutError{reason: "high_water", depth: 12500}
	prechecker := &concurrentPrechecker{err: cause}
	factStore := &pagedGenerationFactStore{pagesPerGen: 200, rowsPerPage: 500}
	runner := &stubProjectionRunner{}
	sink := &stubProjectorWorkSink{}
	heartbeater := &stubAdmissionHeartbeater{}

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
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	errs := make([]error, workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			<-start
			errs[idx] = svc.processWork(context.Background(), testAdmissionPreflightWork(), idx)
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("worker %d processWork() error = %v, want nil", i, err)
		}
	}
	if got := prechecker.calls.Load(); got != workers {
		t.Fatalf("CheckAdmission calls = %d, want %d", got, workers)
	}
	if got := factStore.loadCalls.Load(); got != 0 || factStore.pagesRead.Load() != 0 {
		t.Fatalf("loadCalls=%d pagesRead=%d, want 0/0", got, factStore.pagesRead.Load())
	}
	if got := heartbeater.calls.Load(); got != 0 {
		t.Fatalf("Heartbeat calls = %d, want 0", got)
	}
	if sink.failCalls != workers || sink.ackCalls != 0 {
		t.Fatalf("failCalls=%d ackCalls=%d, want %d/0", sink.failCalls, sink.ackCalls, workers)
	}
}

// TestAdmissionPreflightScaledRetryComparison measures before (no preflight,
// full 200-page / 100k-fact generation load on every admission-timeout retry)
// vs after (preflight fail-fast) across 10 retries on the same generation shape.
func TestAdmissionPreflightScaledRetryComparison(t *testing.T) {
	t.Parallel()

	const (
		retries     = 10
		pagesPerGen = 200
		rowsPerPage = 500
	)
	cause := stubAdmissionTimeoutError{reason: "high_water", depth: 12000}
	work := testAdmissionPreflightWork()

	// Before: nil AdmissionPrechecker; Runner.Project fails at Enqueue with admission timeout.
	beforeStore := &pagedGenerationFactStore{pagesPerGen: pagesPerGen, rowsPerPage: rowsPerPage}
	beforeSink := &stubProjectorWorkSink{}
	beforeSvc := Service{
		WorkSource:         stubAdmissionWorkSource{},
		FactStore:          beforeStore,
		Runner:             &stubProjectionRunner{runErr: cause},
		WorkSink:           beforeSink,
		DeltaBaselineFence: &fakeDeltaBaselineFence{},
		WriteMarker:        &fakeWriteMarker{},
	}
	for range retries {
		if err := beforeSvc.processWork(context.Background(), work, 0); err != nil {
			t.Fatalf("before processWork() error = %v", err)
		}
	}

	// After: AdmissionPrechecker defers before LoadProjectionFacts.
	afterStore := &pagedGenerationFactStore{pagesPerGen: pagesPerGen, rowsPerPage: rowsPerPage}
	afterSink := &stubProjectorWorkSink{}
	afterSvc := Service{
		WorkSource:          stubAdmissionWorkSource{},
		FactStore:           afterStore,
		Runner:              &stubProjectionRunner{runErr: cause},
		WorkSink:            afterSink,
		DeltaBaselineFence:  &fakeDeltaBaselineFence{},
		WriteMarker:         &fakeWriteMarker{},
		AdmissionPrechecker: &concurrentPrechecker{err: cause},
	}
	for range retries {
		if err := afterSvc.processWork(context.Background(), work, 0); err != nil {
			t.Fatalf("after processWork() error = %v", err)
		}
	}

	if beforeStore.pagesRead.Load() != retries*pagesPerGen || beforeStore.factsLoaded.Load() != retries*pagesPerGen*rowsPerPage {
		t.Fatalf("before pages=%d facts=%d, want %d/%d",
			beforeStore.pagesRead.Load(), beforeStore.factsLoaded.Load(), retries*pagesPerGen, retries*pagesPerGen*rowsPerPage)
	}
	if afterStore.pagesRead.Load() != 0 || afterStore.factsLoaded.Load() != 0 {
		t.Fatalf("after pages=%d facts=%d, want 0/0", afterStore.pagesRead.Load(), afterStore.factsLoaded.Load())
	}
	if beforeSink.failCalls != retries || afterSink.failCalls != retries {
		t.Fatalf("failCalls before=%d after=%d, want %d/%d", beforeSink.failCalls, afterSink.failCalls, retries, retries)
	}
}

// BenchmarkAdmissionPreflightVsPostLoadRetry measures one admission-deferred
// retry of a 200-page / 100k-fact generation before (post-load Enqueue timeout)
// vs after (preflight fail-fast).
func BenchmarkAdmissionPreflightVsPostLoadRetry(b *testing.B) {
	const (
		pagesPerGen = 200
		rowsPerPage = 500
	)
	cause := stubAdmissionTimeoutError{reason: "high_water", depth: 12000}
	work := testAdmissionPreflightWork()

	b.Run("before_post_load", func(b *testing.B) {
		store := &pagedGenerationFactStore{pagesPerGen: pagesPerGen, rowsPerPage: rowsPerPage}
		svc := Service{
			WorkSource:         stubAdmissionWorkSource{},
			FactStore:          store,
			Runner:             &stubProjectionRunner{runErr: cause},
			WorkSink:           &stubProjectorWorkSink{},
			DeltaBaselineFence: &fakeDeltaBaselineFence{},
			WriteMarker:        &fakeWriteMarker{},
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if err := svc.processWork(context.Background(), work, 0); err != nil {
				b.Fatalf("processWork() error = %v", err)
			}
		}
		b.ReportMetric(float64(store.pagesRead.Load())/float64(b.N), "pages_read/op")
	})

	b.Run("after_preflight", func(b *testing.B) {
		store := &pagedGenerationFactStore{pagesPerGen: pagesPerGen, rowsPerPage: rowsPerPage}
		svc := Service{
			WorkSource:          stubAdmissionWorkSource{},
			FactStore:           store,
			Runner:              &stubProjectionRunner{runErr: cause},
			WorkSink:            &stubProjectorWorkSink{},
			DeltaBaselineFence:  &fakeDeltaBaselineFence{},
			WriteMarker:         &fakeWriteMarker{},
			AdmissionPrechecker: &concurrentPrechecker{err: cause},
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if err := svc.processWork(context.Background(), work, 0); err != nil {
				b.Fatalf("processWork() error = %v", err)
			}
		}
		b.ReportMetric(float64(store.pagesRead.Load())/float64(b.N), "pages_read/op")
	})
}
