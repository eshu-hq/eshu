// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reduceradmission

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type precheckDepthStub struct {
	queueDepth        int64
	graphTimeoutDepth int64
	queueErr          error
	graphErr          error
	queueCalls        atomic.Int64
	graphCalls        atomic.Int64
}

func (s *precheckDepthStub) QueueDepths(context.Context) (map[string]map[string]int64, error) {
	s.queueCalls.Add(1)
	if s.queueErr != nil {
		return nil, s.queueErr
	}
	return map[string]map[string]int64{"reducer": {"pending": s.queueDepth}}, nil
}

func (s *precheckDepthStub) ReducerGraphWriteTimeoutDepth(context.Context) (int64, error) {
	s.graphCalls.Add(1)
	if s.graphErr != nil {
		return 0, s.graphErr
	}
	return s.graphTimeoutDepth, nil
}

type precheckNoopInnerWriter struct{}

func (precheckNoopInnerWriter) Enqueue(_ context.Context, intents []runtime.ReducerIntent) (runtime.IntentResult, error) {
	return runtime.IntentResult{Count: len(intents)}, nil
}

func TestCheckAdmissionHighWaterFailsFastWithoutSleeping(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)
	depths := &precheckDepthStub{queueDepth: 10500}
	sleepCalls := 0
	var gotReason string
	var gotDepth int64

	cfg := reducerAdmissionConfig{
		HighWaterMark: 10000,
		PollInterval:  time.Second,
		MaxWait:       5 * time.Minute,
	}
	holder := newAdmissionDepthHolder(depths, cfg, func() time.Time { return now }, nil)
	w := reducerAdmissionWriter{
		inner:       precheckNoopInnerWriter{},
		depthReader: depths,
		config:      cfg,
		deferral:    newAdmissionDeferralState(),
		holder:      holder,
		now:         func() time.Time { return now },
		sleep: func(context.Context, time.Duration) error {
			sleepCalls++
			return nil
		},
		failureClassSink: func(_ context.Context, reason, _ string, depth int64, _ int) {
			gotReason = reason
			gotDepth = depth
		},
	}

	err := w.CheckAdmission(context.Background())
	if !errors.Is(err, ErrReducerAdmissionTimeout) {
		t.Fatalf("CheckAdmission() error = %v, want errors.Is ErrReducerAdmissionTimeout", err)
	}
	if sleepCalls != 0 {
		t.Fatalf("sleep calls = %d, want 0 (pre-check must not park)", sleepCalls)
	}
	if gotReason != admissionDeferralReasonHighWater || gotDepth != 10500 {
		t.Fatalf("recorded deferral = (%q, %d), want (%q, 10500)", gotReason, gotDepth, admissionDeferralReasonHighWater)
	}
	if !failure.IsRetryable(err) {
		t.Fatal("CheckAdmission() error must be retryable")
	}
	var admErr failure.AdmissionTimeoutError
	if !errors.As(err, &admErr) || !admErr.IsAdmissionTimeout() {
		t.Fatalf("CheckAdmission() error %T does not satisfy failure.AdmissionTimeoutError", err)
	}
	classified := failure.ClassifyFailure(err, "projector")
	if classified.FailureClass != failure.FailureClassAdmissionTimeout {
		t.Fatalf("ClassifyFailure().FailureClass = %q, want %q", classified.FailureClass, failure.FailureClassAdmissionTimeout)
	}
	if holder.window() != time.Second {
		t.Fatalf("holder backoff window = %v, want 1s after deferral", holder.window())
	}
}

func TestCheckAdmissionGraphWritePressureCheckedBeforeHighWaterAndSharesHysteresis(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)
	depths := &precheckDepthStub{queueDepth: 20000, graphTimeoutDepth: 500}
	var reasons []string
	var classes []string

	cfg := reducerAdmissionConfig{
		HighWaterMark:         10000,
		RetryingHighWaterMark: 500,
		RetryingLowWaterMark:  100,
		PollInterval:          time.Second,
		MaxWait:               5 * time.Minute,
	}
	w := reducerAdmissionWriter{
		inner:       precheckNoopInnerWriter{},
		depthReader: depths,
		config:      cfg,
		deferral:    newAdmissionDeferralState(),
		now:         func() time.Time { return now },
		failureClassSink: func(_ context.Context, reason, failureClass string, _ int64, _ int) {
			reasons = append(reasons, reason)
			classes = append(classes, failureClass)
		},
	}

	if err := w.CheckAdmission(context.Background()); !errors.Is(err, ErrReducerAdmissionTimeout) {
		t.Fatalf("first CheckAdmission() error = %v, want ErrReducerAdmissionTimeout", err)
	}
	if len(reasons) != 1 || reasons[0] != admissionDeferralReasonGraphWritePressure || classes[0] != admissionGraphWriteTimeoutFailureClass {
		t.Fatalf("first deferral = (%v, %v), want graph_write_pressure / graph_write_timeout", reasons, classes)
	}
	if depths.queueCalls.Load() != 0 {
		t.Fatalf("QueueDepths calls = %d, want 0 when graph_write_pressure triggers first", depths.queueCalls.Load())
	}

	// Hysteresis remains latched between low-water (100) and high-water (500),
	// even after total queue depth falls below 10000.
	depths.queueDepth = 50
	depths.graphTimeoutDepth = 250
	if err := w.CheckAdmission(context.Background()); !errors.Is(err, ErrReducerAdmissionTimeout) {
		t.Fatalf("hysteresis CheckAdmission() error = %v, want ErrReducerAdmissionTimeout", err)
	}

	// Dropping below low-water (100) releases hysteresis and admits.
	depths.graphTimeoutDepth = 50
	if err := w.CheckAdmission(context.Background()); err != nil {
		t.Fatalf("recovered CheckAdmission() error = %v, want nil", err)
	}
}

func TestCheckAdmissionDepthReadErrorFailsOpen(t *testing.T) {
	t.Parallel()

	depths := &precheckDepthStub{queueErr: errors.New("replica unavailable")}
	w := reducerAdmissionWriter{
		inner:       precheckNoopInnerWriter{},
		depthReader: depths,
		config: reducerAdmissionConfig{
			HighWaterMark: 10000,
			PollInterval:  time.Second,
			MaxWait:       5 * time.Minute,
		},
		deferral: newAdmissionDeferralState(),
	}

	if err := w.CheckAdmission(context.Background()); err != nil {
		t.Fatalf("CheckAdmission() on depth read error = %v, want nil (fail open)", err)
	}
}

func TestCheckAdmissionCanceledContextReturnsContextError(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	depths := &precheckDepthStub{queueErr: context.Canceled}
	w := reducerAdmissionWriter{
		inner:       precheckNoopInnerWriter{},
		depthReader: depths,
		config: reducerAdmissionConfig{
			HighWaterMark: 10000,
			PollInterval:  time.Second,
			MaxWait:       5 * time.Minute,
		},
		deferral: newAdmissionDeferralState(),
	}

	if err := w.CheckAdmission(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("CheckAdmission(canceled) = %v, want context.Canceled", err)
	}
}

func TestAdmissionPrecheckerFromWriterRespectsGlobalGateEnablement(t *testing.T) {
	t.Parallel()

	if got := AdmissionPrecheckerFromWriter(precheckNoopInnerWriter{}); got != nil {
		t.Fatalf("AdmissionPrecheckerFromWriter(unwrapped) = %T, want nil", got)
	}

	// Source-leg-only writer (global marks zero) must return untyped nil.
	sourceOnly := reducerAdmissionWriter{
		inner:        precheckNoopInnerWriter{},
		depthReader:  &precheckDepthStub{},
		sourceConfig: workflow.SourceBackpressureConfig{EngageAge: time.Hour, ReleaseAge: 15 * time.Minute, DepthFloor: 25, GrantDelay: 2 * time.Second, MaxEngagement: 30 * time.Minute},
	}
	if got := AdmissionPrecheckerFromWriter(sourceOnly); got != nil {
		t.Fatalf("AdmissionPrecheckerFromWriter(source-only) = %T, want nil", got)
	}

	// Enabled global gate returns non-nil prechecker sharing the writer's state.
	enabled := reducerAdmissionWriter{
		inner:       precheckNoopInnerWriter{},
		depthReader: &precheckDepthStub{queueDepth: 100},
		config:      reducerAdmissionConfig{HighWaterMark: 10000, PollInterval: time.Second, MaxWait: 5 * time.Minute},
		deferral:    newAdmissionDeferralState(),
	}
	prechecker := AdmissionPrecheckerFromWriter(enabled)
	if prechecker == nil {
		t.Fatal("AdmissionPrecheckerFromWriter(enabled) = nil, want non-nil")
	}
	if err := prechecker.CheckAdmission(context.Background()); err != nil {
		t.Fatalf("CheckAdmission(below mark) = %v, want nil", err)
	}
}
