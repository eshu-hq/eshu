// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type blockingClaimedSource struct {
	started     chan struct{}
	observedErr atomic.Pointer[error]
	causeErr    atomic.Pointer[error]
}

func (s *blockingClaimedSource) NextClaimed(ctx context.Context, _ workflow.WorkItem) (CollectedGeneration, bool, error) {
	close(s.started)
	<-ctx.Done()
	err := ctx.Err()
	cause := context.Cause(ctx)
	s.observedErr.Store(&err)
	s.causeErr.Store(&cause)
	return CollectedGeneration{}, false, err
}

// TestClaimedServiceHeartbeatFailureCancelsClaimContextWithLeaseLost proves
// that a background heartbeat failure during NextClaimed immediately cancels
// the claim context with ErrClaimLeaseLost, logs a bounded WARN, increments
// eshu_dp_workflow_claim_lease_lost_total, and cleanly handles fenced
// FailClaimRetryable rejections without crashing the poll loop.
func TestClaimedServiceHeartbeatFailureCancelsClaimContextWithLeaseLost(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	now := time.Now().UTC()
	item := testClaimedWorkItem(now)
	item.LeaseExpiresAt = now.Add(time.Minute)
	claim := testWorkflowClaim(item.WorkItemID, now)

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	var hbCalls atomic.Int32
	store := &stubClaimStore{
		item:  item,
		claim: claim,
		found: true,
		heartbeat: func(context.Context, workflow.ClaimMutation) error {
			// 1: initial heartbeat, 2: dispatch lease grant, 3: background lease lost
			if hbCalls.Add(1) >= 3 {
				return workflow.ErrClaimRejected
			}
			return nil
		},
		retryableFail: func(context.Context, workflow.ClaimMutation) error {
			cancel()
			return workflow.ErrClaimRejected
		},
	}

	source := &blockingClaimedSource{started: make(chan struct{})}
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	service := testClaimedService(now, claim, scope.CollectorGit, store, source, &stubClaimedCommitter{})
	service.ClaimLeaseTTL = 200 * time.Millisecond
	service.HeartbeatInterval = 25 * time.Millisecond
	service.Clock = time.Now
	service.Instruments = inst
	service.Logger = logger

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil (fenced claim dropped cleanly)", err)
	}
	causePtr := source.causeErr.Load()
	if causePtr == nil || !errors.Is(*causePtr, ErrClaimLeaseLost) {
		t.Fatalf("context.Cause(claimCtx) = %v, want errors.Is(_, ErrClaimLeaseLost)", causePtr)
	}
	if !errors.Is(*causePtr, workflow.ErrClaimRejected) {
		t.Fatalf("context.Cause(claimCtx) = %v, want wrapped workflow.ErrClaimRejected", *causePtr)
	}
	if !strings.Contains(logs.String(), "claim heartbeat failed; canceling active claim") {
		t.Fatalf("logs missing lease-loss WARN: %s", logs.String())
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var gotLost int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_workflow_claim_lease_lost_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if v, ok := dp.Attributes.Value("outcome"); ok && v.AsString() == "fenced" {
					gotLost += dp.Value
				}
			}
		}
	}
	if gotLost != 1 {
		t.Fatalf("eshu_dp_workflow_claim_lease_lost_total{outcome=fenced} = %d, want 1", gotLost)
	}
}
