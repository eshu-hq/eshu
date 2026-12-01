// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/evidence"
)

type spyMaintenanceWorkSource struct {
	claimCalls      atomic.Int64
	claimBatchCalls atomic.Int64
}

func (s *spyMaintenanceWorkSource) Claim(context.Context) (reducercontract.Intent, bool, error) {
	s.claimCalls.Add(1)
	return reducercontract.Intent{}, false, nil
}

func (s *spyMaintenanceWorkSource) ClaimBatch(context.Context, int) ([]reducercontract.Intent, error) {
	s.claimBatchCalls.Add(1)
	return nil, nil
}

type spyMaintenanceEvidenceRebuilder struct {
	runs    atomic.Int64
	started chan struct{}
	err     error
}

func (r *spyMaintenanceEvidenceRebuilder) RebuildAllCollectorEvidence(context.Context, any) error {
	if r.runs.Add(1) == 1 && r.started != nil {
		close(r.started)
	}
	return r.err
}

type spyMaintenanceEvidenceFreshness struct{}

func (spyMaintenanceEvidenceFreshness) LastCollectorEvidenceMaterializedAt(context.Context) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

type spyMaintenanceLeaseManager struct{}

func (spyMaintenanceLeaseManager) ClaimPartitionLease(context.Context, string, int, int, string, time.Duration) (bool, error) {
	return true, nil
}

func (spyMaintenanceLeaseManager) ReleasePartitionLease(context.Context, string, int, int, string) error {
	return nil
}

func TestServiceMaintenanceOnlyRunsSideRunnersWithZeroQueueClaims(t *testing.T) {
	t.Parallel()

	spySource := &spyMaintenanceWorkSource{}
	started := make(chan struct{})
	rebuilder := &spyMaintenanceEvidenceRebuilder{started: started}

	svc := Service{
		Workers:         0,
		MaintenanceOnly: true,
		WorkSource:      spySource,
		CollectorEvidenceSummaryMaintainer: &evidence.Maintainer{
			Rebuilder:    rebuilder,
			LeaseManager: spyMaintenanceLeaseManager{},
			Freshness:    spyMaintenanceEvidenceFreshness{},
			Interval:     50 * time.Millisecond,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- svc.Run(ctx)
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("maintenance side runner did not execute within 3s")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Service.Run() error = %v, want nil on clean shutdown", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Service.Run() did not exit after cancel")
	}

	if got := spySource.claimCalls.Load(); got != 0 {
		t.Fatalf("WorkSource.Claim() called %d times in MaintenanceOnly mode, want 0", got)
	}
	if got := spySource.claimBatchCalls.Load(); got != 0 {
		t.Fatalf("WorkSource.ClaimBatch() called %d times in MaintenanceOnly mode, want 0", got)
	}
	if got := rebuilder.runs.Load(); got < 1 {
		t.Fatalf("maintenance side runner executed %d times, want >= 1", got)
	}
}

func TestServiceMaintenanceOnlyRejectsPositiveWorkerCount(t *testing.T) {
	t.Parallel()

	svc := Service{
		Workers:         2,
		MaintenanceOnly: true,
	}
	if err := svc.Run(context.Background()); err == nil {
		t.Fatal("Service.Run() with MaintenanceOnly=true and Workers=2 returned nil, want validation error")
	}
}

func TestServiceMaintenanceOnlyPropagatesSideRunnerError(t *testing.T) {
	t.Parallel()

	svc := Service{
		Workers:         0,
		MaintenanceOnly: true,
		// Nil LeaseManager forces evidence.Maintainer.Run to fail validation immediately.
		CollectorEvidenceSummaryMaintainer: &evidence.Maintainer{
			Rebuilder: &spyMaintenanceEvidenceRebuilder{},
		},
	}
	if err := svc.Run(context.Background()); err == nil {
		t.Fatal("Service.Run() with failing maintenance side runner returned nil, want error")
	}
}

func TestServiceMaintenanceOnlyAllowsNilWorkLoopDependencies(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	svc := Service{
		Workers:         0,
		MaintenanceOnly: true,
	}
	if err := svc.Run(ctx); err != nil {
		t.Fatalf("Service.Run() with MaintenanceOnly=true and nil queue deps returned %v, want nil", err)
	}
}

func TestServiceZeroValueWorkersRemainsSequentialWhenNotMaintenanceOnly(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	spySource := &spyMaintenanceWorkSource{}
	svc := Service{
		Workers:         0,
		MaintenanceOnly: false,
		WorkSource:      spySource,
		Executor: ExecutorFunc(func(context.Context, reducercontract.Intent) (reducercontract.Result, error) {
			return reducercontract.Result{}, nil
		}),
		WorkSink: noopWorkSink{},
		Wait: func(context.Context, time.Duration) error {
			cancel()
			return context.Canceled
		},
	}
	if err := svc.Run(ctx); err != nil {
		t.Fatalf("Service.Run() error = %v, want nil", err)
	}
	if got := spySource.claimCalls.Load(); got == 0 {
		t.Fatal("zero-value Service{Workers: 0, MaintenanceOnly: false} made 0 Claim calls, want >= 1 for backward compatibility")
	}
}

type ExecutorFunc func(context.Context, reducercontract.Intent) (reducercontract.Result, error)

func (f ExecutorFunc) Execute(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	return f(ctx, intent)
}

type noopWorkSink struct{}

func (noopWorkSink) Ack(context.Context, reducercontract.Intent, reducercontract.Result) error {
	return nil
}

func (noopWorkSink) Fail(context.Context, reducercontract.Intent, error) error {
	return errors.New("unused")
}
