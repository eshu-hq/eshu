// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
)

// fakeBatchWorkSource implements both WorkSource (single) and BatchWorkSource.
type fakeBatchWorkSource struct {
	mu      sync.Mutex
	intents []reducercontract.Intent
	claimed int
	limits  []int
}

func (f *fakeBatchWorkSource) Claim(ctx context.Context) (reducercontract.Intent, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.intents) == 0 {
		return reducercontract.Intent{}, false, nil
	}
	intent := f.intents[0]
	f.intents = f.intents[1:]
	f.claimed++
	return intent, true, nil
}

func (f *fakeBatchWorkSource) ClaimBatch(_ context.Context, limit int) ([]reducercontract.Intent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limits = append(f.limits, limit)
	if len(f.intents) == 0 {
		return nil, nil
	}
	end := limit
	if end > len(f.intents) {
		end = len(f.intents)
	}
	batch := make([]reducercontract.Intent, end)
	copy(batch, f.intents[:end])
	f.intents = f.intents[end:]
	f.claimed += end
	return batch, nil
}

func (f *fakeBatchWorkSource) claimedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.claimed
}

func (f *fakeBatchWorkSource) claimLimits() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.limits...)
}

// fakeBatchWorkSink implements both WorkSink and BatchWorkSink.
type fakeBatchWorkSink struct {
	mu       sync.Mutex
	acked    int
	failed   int
	ackIDs   []string
	failedBy []string
}

func TestBatchServiceDoesNotMutateQueueAfterExecutionClaimRejected(t *testing.T) {
	t.Parallel()

	sink := &fakeBatchWorkSink{}
	service := Service{
		Executor: &stubReducerExecutor{executeErr: reducercontract.ErrExecutionClaimRejected},
		WorkSink: sink,
	}
	result, needsAck, err := service.executeAndReport(context.Background(), reducercontract.Intent{
		IntentID:     "stale-batch-intent",
		ScopeID:      "stale-batch-scope",
		GenerationID: "stale-batch-generation",
		Domain:       reducercontract.DomainDeploymentMapping,
		AvailableAt:  time.Now().UTC(),
	}, 0)
	if err != nil {
		t.Fatalf("executeAndReport() error = %v, want nil", err)
	}
	if needsAck {
		t.Fatal("executeAndReport() needsAck = true, want false")
	}
	if result.result.Status != "" {
		t.Fatalf("executeAndReport() status = %q, want empty", result.result.Status)
	}
	if sink.acked != 0 || sink.failed != 0 {
		t.Fatalf("queue mutations after rejected claim: ack=%d fail=%d, want zero", sink.acked, sink.failed)
	}
}

func (f *fakeBatchWorkSink) Ack(_ context.Context, intent reducercontract.Intent, _ reducercontract.Result) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acked++
	f.ackIDs = append(f.ackIDs, intent.IntentID)
	return nil
}

func (f *fakeBatchWorkSink) Fail(_ context.Context, intent reducercontract.Intent, _ error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed++
	f.failedBy = append(f.failedBy, intent.IntentID)
	return nil
}

func (f *fakeBatchWorkSink) AckBatch(_ context.Context, intents []reducercontract.Intent, _ []reducercontract.Result) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acked += len(intents)
	for _, intent := range intents {
		f.ackIDs = append(f.ackIDs, intent.IntentID)
	}
	return nil
}

type countingExecutor struct {
	count atomic.Int64
}

func (e *countingExecutor) Execute(_ context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	e.count.Add(1)
	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   intent.Domain,
		Status:   reducercontract.ResultStatusSucceeded,
	}, nil
}

type batchQuarantineExecutor struct{}

func (batchQuarantineExecutor) Execute(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	decode.RecordQuarantinedFacts(ctx, nil, intent.Domain, intent.ScopeID, intent.GenerationID, []decode.QuarantinedFact{{
		FactID:         "fact-1",
		FactKind:       "vulnerability.suppression",
		Field:          "justification",
		Classification: "input_invalid",
	}})
	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   intent.Domain,
		Status:   reducercontract.ResultStatusSucceeded,
	}, nil
}

func makeTestIntents(n int) []reducercontract.Intent {
	intents := make([]reducercontract.Intent, n)
	for i := range intents {
		intents[i] = reducercontract.Intent{
			IntentID:        fmt.Sprintf("intent-%d", i),
			ScopeID:         "scope-1",
			GenerationID:    "gen-1",
			SourceSystem:    "git",
			Domain:          reducercontract.DomainCodeCallMaterialization,
			Cause:           "test",
			EntityKeys:      []string{fmt.Sprintf("key-%d", i)},
			RelatedScopeIDs: []string{"scope-1"},
			Status:          reducercontract.IntentStatusClaimed,
			EnqueuedAt:      time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC),
			AvailableAt:     time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC),
		}
	}
	return intents
}

func TestServiceExecuteAndReportPersistsQuarantineThroughBatchPath(t *testing.T) {
	t.Parallel()

	writer := &fakeQuarantinedFactWriter{}
	svc := Service{
		Executor:         batchQuarantineExecutor{},
		WorkSink:         &fakeBatchWorkSink{},
		QuarantineWriter: writer,
	}
	intent := makeTestIntents(1)[0]
	intent.Domain = reducercontract.DomainSupplyChainImpact

	_, needsAck, err := svc.executeAndReport(context.Background(), intent, 1)
	if err != nil {
		t.Fatalf("executeAndReport() error = %v", err)
	}
	if !needsAck {
		t.Fatalf("executeAndReport() needsAck = false, want true for a succeeded intent")
	}
	if writer.callCount != 1 {
		t.Fatalf("quarantine writer calls = %d, want 1", writer.callCount)
	}
}

func TestServiceRunBatchConcurrentProcessesAllItems(t *testing.T) {
	t.Parallel()

	intents := makeTestIntents(20)
	source := &fakeBatchWorkSource{intents: intents}
	sink := &fakeBatchWorkSink{}
	executor := &countingExecutor{}

	svc := Service{
		PollInterval:   10 * time.Millisecond,
		WorkSource:     source,
		Executor:       executor,
		WorkSink:       sink,
		Workers:        4,
		BatchClaimSize: 8,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	err := svc.runMainLoop(ctx)
	if err != nil {
		t.Fatalf("runMainLoop() error = %v", err)
	}

	if got := executor.count.Load(); got != 20 {
		t.Fatalf("executor count = %d, want 20", got)
	}
	sink.mu.Lock()
	acked := sink.acked
	sink.mu.Unlock()
	if acked != 20 {
		t.Fatalf("sink acked = %d, want 20", acked)
	}
}

func TestServiceFallsBackToPerItemWhenNoBatchInterface(t *testing.T) {
	t.Parallel()

	// Use a WorkSource that does NOT implement BatchWorkSource.
	intents := makeTestIntents(5)
	source := &nonBatchWorkSource{intents: intents}
	sink := &nonBatchWorkSink{}
	executor := &countingExecutor{}

	svc := Service{
		PollInterval: 10 * time.Millisecond,
		WorkSource:   source,
		Executor:     executor,
		WorkSink:     sink,
		Workers:      2,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	err := svc.runMainLoop(ctx)
	if err != nil {
		t.Fatalf("runMainLoop() error = %v", err)
	}

	if got := executor.count.Load(); got != 5 {
		t.Fatalf("executor count = %d, want 5", got)
	}
}

func TestServiceRunBatchConcurrentHeartbeatsLongRunningReducerWork(t *testing.T) {
	t.Parallel()

	intent := reducercontract.Intent{
		IntentID:        "intent-batch-heartbeat",
		ScopeID:         "scope-123",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainSemanticEntityMaterialization,
		Cause:           "projector emitted semantic entity work",
		EntityKeys:      []string{"repo:eshu"},
		RelatedScopeIDs: []string{"scope-123"},
		EnqueuedAt:      time.Date(2026, time.April, 23, 17, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 23, 17, 0, 0, 0, time.UTC),
		Status:          reducercontract.IntentStatusPending,
	}

	release := make(chan struct{})
	heartbeater := &stubReducerHeartbeater{
		afterHeartbeat: func(count int) {
			if count == 2 {
				close(release)
			}
		},
	}
	executor := &blockingReducerExecutor{
		release: release,
		result: reducercontract.Result{
			IntentID: intent.IntentID,
			Domain:   intent.Domain,
			Status:   reducercontract.ResultStatusSucceeded,
		},
	}
	sink := &fakeBatchWorkSink{}

	service := Service{
		PollInterval:      10 * time.Millisecond,
		WorkSource:        &fakeBatchWorkSource{intents: []reducercontract.Intent{intent}},
		Executor:          executor,
		WorkSink:          sink,
		Heartbeater:       heartbeater,
		HeartbeatInterval: 5 * time.Millisecond,
		Workers:           2,
		BatchClaimSize:    2,
		Wait:              func(context.Context, time.Duration) error { return context.Canceled },
	}

	if err := service.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if got, want := heartbeater.calls(), 2; got < want {
		t.Fatalf("heartbeat calls = %d, want at least %d", got, want)
	}
	sink.mu.Lock()
	acked, failed := sink.acked, sink.failed
	sink.mu.Unlock()
	if got, want := acked, 1; got != want {
		t.Fatalf("sink acked = %d, want %d", got, want)
	}
	if got, want := failed, 0; got != want {
		t.Fatalf("sink failed = %d, want %d", got, want)
	}
}

type blockingManyReducerExecutor struct {
	count   atomic.Int64
	release <-chan struct{}
	started chan string
}

func (b *blockingManyReducerExecutor) Execute(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	b.count.Add(1)
	select {
	case b.started <- intent.IntentID:
	case <-ctx.Done():
		return reducercontract.Result{}, ctx.Err()
	}
	select {
	case <-b.release:
		return reducercontract.Result{
			IntentID: intent.IntentID,
			Domain:   intent.Domain,
			Status:   reducercontract.ResultStatusSucceeded,
		}, nil
	case <-ctx.Done():
		return reducercontract.Result{}, ctx.Err()
	}
}

// nonBatchWorkSource only implements WorkSource, not BatchWorkSource.
type nonBatchWorkSource struct {
	mu      sync.Mutex
	intents []reducercontract.Intent
}

func (f *nonBatchWorkSource) Claim(_ context.Context) (reducercontract.Intent, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.intents) == 0 {
		return reducercontract.Intent{}, false, nil
	}
	intent := f.intents[0]
	f.intents = f.intents[1:]
	return intent, true, nil
}

// nonBatchWorkSink only implements WorkSink, not BatchWorkSink.
type nonBatchWorkSink struct {
	mu    sync.Mutex
	acked int
}

func (f *nonBatchWorkSink) Ack(_ context.Context, _ reducercontract.Intent, _ reducercontract.Result) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acked++
	return nil
}

func (f *nonBatchWorkSink) Fail(_ context.Context, _ reducercontract.Intent, _ error) error {
	return nil
}
