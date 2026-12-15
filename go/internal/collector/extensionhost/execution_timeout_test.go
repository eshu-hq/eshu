// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const executionTimeoutHelperEnv = "ESHU_EXTENSIONHOST_EXEC_TIMEOUT_HELPER"

// TestExecutionTimeoutHelperSubprocess acts as a controlled satellite binary
// for the #12854 execution-timeout and heartbeat lease-loss tests.
func TestExecutionTimeoutHelperSubprocess(t *testing.T) {
	mode := os.Getenv(executionTimeoutHelperEnv)
	if mode == "" {
		return
	}
	var req Request
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		os.Exit(2)
	}
	switch mode {
	case "sleep_complete":
		sleepFor, err := time.ParseDuration(os.Getenv("ESHU_HELPER_SLEEP"))
		if err != nil {
			os.Exit(3)
		}
		time.Sleep(sleepFor)
		now := time.Now().UTC()
		res := sdkcollector.Result{
			ProtocolVersion: req.ProtocolVersion,
			State:           sdkcollector.ResultComplete,
			Claim:           req.Claim,
			Generation: sdkcollector.Generation{
				ID:            req.Claim.GenerationID,
				ObservedAt:    now,
				FreshnessHint: "snapshot",
			},
			Facts: []sdkcollector.Fact{{
				Kind:             "dev.eshu.examples.scorecard.check",
				SchemaVersion:    "1.0.0",
				StableKey:        "scorecard:long-scan",
				SourceConfidence: sdkcollector.SourceConfidenceObserved,
				ObservedAt:       now,
				SourceRef: sdkcollector.SourceRef{
					SourceSystem: req.Claim.SourceSystem,
					ScopeID:      req.Claim.Scope.ID,
					GenerationID: req.Claim.GenerationID,
					FactKey:      "scorecard:long-scan",
					URI:          "git://repo-eshu",
					RecordID:     "scorecard-record",
				},
				Payload: map[string]any{"score": 99},
			}},
			Statuses: []sdkcollector.Status{{
				Class:     sdkcollector.StatusComplete,
				FactCount: 1,
			}},
		}
		if err := json.NewEncoder(os.Stdout).Encode(res); err != nil {
			os.Exit(4)
		}
		os.Exit(0)
	case "sleep_forever":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
}

// TestHeartbeatingSubprocessOutlivesShortLeaseTTLCompletesCleanly is the RED
// regression test for eshu-hq/eshu#12854: a healthy satellite whose scan
// outlives the short ClaimLeaseTTL while ClaimedService renews the lease via
// background heartbeats must complete cleanly instead of being killed at
// dispatch-time LeaseExpiresAt with launch_context_deadline_exceeded.
func TestHeartbeatingSubprocessOutlivesShortLeaseTTLCompletesCleanly(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	item := testWorkItem()
	item.LeaseExpiresAt = now.Add(120 * time.Millisecond)
	claim := testWorkflowClaim(item)
	claim.LeaseExpiresAt = item.LeaseExpiresAt

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var heartbeats atomic.Int32
	store := &executionTimeoutClaimStore{
		item:  item,
		claim: claim,
		onHeartbeat: func() error {
			heartbeats.Add(1)
			return nil
		},
		onComplete: func() {
			cancel()
		},
		onRetryable: func(workflow.ClaimMutation) {
			cancel()
		},
		onTerminal: func(workflow.ClaimMutation) {
			cancel()
		},
	}

	runner := ProcessRunner{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestExecutionTimeoutHelperSubprocess$"},
		Env: []string{
			executionTimeoutHelperEnv + "=sleep_complete",
			"ESHU_HELPER_SLEEP=350ms",
		},
	}
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	source, err := NewSource(Config{
		Manifest:             testManifest(),
		CollectorInstanceID:  item.CollectorInstanceID,
		ScopeKind:            scope.KindRepository,
		ConfigHandle:         "cfg-scorecard",
		Runner:               runner,
		StatusRecorder:       NewStatusTelemetry(nil, logger),
		MaxExecutionDuration: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}

	committer := &serviceCommitter{}
	service := collector.ClaimedService{
		ControlStore:        store,
		Source:              source,
		Committer:           committer,
		CollectorKind:       item.CollectorKind,
		CollectorInstanceID: item.CollectorInstanceID,
		OwnerID:             item.CurrentOwnerID,
		ClaimIDFunc:         func() string { return item.CurrentClaimID },
		PollInterval:        10 * time.Millisecond,
		ClaimLeaseTTL:       120 * time.Millisecond,
		HeartbeatInterval:   30 * time.Millisecond,
		MaxAttempts:         3,
		Logger:              logger,
	}

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if got := store.completeCalls.Load(); got != 1 {
		t.Fatalf("CompleteClaim calls = %d, want 1 (retryable=%d, terminal=%d, lastFailOp=%q, logs=%s)",
			got, store.retryableCalls.Load(), store.terminalCalls.Load(), store.lastFailureOp, logs.String())
	}
	if got := committer.commits; got != 1 {
		t.Fatalf("commits = %d, want 1", got)
	}
	if got := heartbeats.Load(); got < 4 {
		t.Fatalf("heartbeats = %d, want >= 4 (initial + dispatch + background renewals during 350ms scan)", got)
	}
}

// TestHeartbeatLeaseLossCancelsSubprocessPromptly proves that when background
// heartbeat renewal fails (e.g. lease lost / fenced away), ClaimedService
// cancels the active claim context immediately, killing the satellite promptly
// well before MaxExecutionDuration with distinct lease-loss attribution.
func TestHeartbeatLeaseLossCancelsSubprocessPromptly(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	item := testWorkItem()
	item.LeaseExpiresAt = now.Add(200 * time.Millisecond)
	claim := testWorkflowClaim(item)
	claim.LeaseExpiresAt = item.LeaseExpiresAt

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var heartbeatCount atomic.Int32
	store := &executionTimeoutClaimStore{
		item:  item,
		claim: claim,
		onHeartbeat: func() error {
			// Call 1 = initial heartbeat, Call 2 = dispatch lease grant,
			// Call 3 = first background heartbeat succeeds, Call 4 = lease lost!
			if heartbeatCount.Add(1) >= 4 {
				return workflow.ErrClaimRejected
			}
			return nil
		},
		onRetryable: func(workflow.ClaimMutation) {
			cancel()
		},
		onTerminal: func(workflow.ClaimMutation) {
			cancel()
		},
	}

	runner := ProcessRunner{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestExecutionTimeoutHelperSubprocess$"},
		Env:     []string{executionTimeoutHelperEnv + "=sleep_forever"},
	}
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	source, err := NewSource(Config{
		Manifest:             testManifest(),
		CollectorInstanceID:  item.CollectorInstanceID,
		ScopeKind:            scope.KindRepository,
		ConfigHandle:         "cfg-scorecard",
		Runner:               runner,
		StatusRecorder:       NewStatusTelemetry(inst, logger),
		Instruments:          inst,
		MaxExecutionDuration: 15 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}

	service := collector.ClaimedService{
		ControlStore:        store,
		Source:              source,
		Committer:           &serviceCommitter{},
		CollectorKind:       item.CollectorKind,
		CollectorInstanceID: item.CollectorInstanceID,
		OwnerID:             item.CurrentOwnerID,
		ClaimIDFunc:         func() string { return item.CurrentClaimID },
		PollInterval:        10 * time.Millisecond,
		ClaimLeaseTTL:       200 * time.Millisecond,
		HeartbeatInterval:   30 * time.Millisecond,
		MaxAttempts:         3,
		Logger:              logger,
	}

	started := time.Now()
	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	elapsed := time.Since(started)
	if elapsed > 3*time.Second {
		t.Fatalf("Run() took %s after lease loss, want prompt cancellation well before 15s MaxExecutionDuration", elapsed)
	}
	if got := store.retryableCalls.Load(); got != 1 {
		t.Fatalf("FailClaimRetryable calls = %d, want 1 (complete=%d, terminal=%d)", got, store.completeCalls.Load(), store.terminalCalls.Load())
	}
	if got, want := store.lastFailureOp, "launch_claim_lease_lost"; got != want {
		t.Fatalf("FailureOperation = %q, want %q (logs=%s)", got, want, logs.String())
	}
	if !strings.Contains(logs.String(), `"extension_status.failure_reason":"claim_lease_lost"`) {
		t.Fatalf("logs missing claim_lease_lost failure_reason: %s", logs.String())
	}
	if !strings.Contains(logs.String(), `"extension_status.elapsed_seconds"`) {
		t.Fatalf("logs missing elapsed_seconds on lease-loss abort: %s", logs.String())
	}
	assertExecutionAbortMetric(t, reader, "repo", HostFailureReasonClaimLeaseLost, 1)
}

// TestMaxExecutionDurationCancelsSubprocessPromptlyWithElapsedLog proves that a
// healthy heartbeating subprocess exceeding MaxExecutionDuration is killed
// promptly with distinct execution_timeout attribution and elapsed duration.
func TestMaxExecutionDurationCancelsSubprocessPromptlyWithElapsedLog(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	item := testWorkItem()
	item.LeaseExpiresAt = now.Add(5 * time.Second)
	claim := testWorkflowClaim(item)
	claim.LeaseExpiresAt = item.LeaseExpiresAt

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	store := &executionTimeoutClaimStore{
		item:  item,
		claim: claim,
		onHeartbeat: func() error {
			return nil
		},
		onRetryable: func(workflow.ClaimMutation) {
			cancel()
		},
		onTerminal: func(workflow.ClaimMutation) {
			cancel()
		},
	}

	runner := ProcessRunner{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestExecutionTimeoutHelperSubprocess$"},
		Env:     []string{executionTimeoutHelperEnv + "=sleep_forever"},
	}
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	source, err := NewSource(Config{
		Manifest:             testManifest(),
		CollectorInstanceID:  item.CollectorInstanceID,
		ScopeKind:            scope.KindRepository,
		ConfigHandle:         "cfg-scorecard",
		Runner:               runner,
		StatusRecorder:       NewStatusTelemetry(inst, logger),
		Instruments:          inst,
		MaxExecutionDuration: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}

	service := collector.ClaimedService{
		ControlStore:        store,
		Source:              source,
		Committer:           &serviceCommitter{},
		CollectorKind:       item.CollectorKind,
		CollectorInstanceID: item.CollectorInstanceID,
		OwnerID:             item.CurrentOwnerID,
		ClaimIDFunc:         func() string { return item.CurrentClaimID },
		PollInterval:        10 * time.Millisecond,
		ClaimLeaseTTL:       5 * time.Second,
		HeartbeatInterval:   40 * time.Millisecond,
		MaxAttempts:         3,
		Logger:              logger,
	}

	started := time.Now()
	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	elapsed := time.Since(started)
	if elapsed > 3*time.Second {
		t.Fatalf("Run() took %s, want prompt cancellation at 200ms MaxExecutionDuration", elapsed)
	}
	if got := store.retryableCalls.Load(); got != 1 {
		t.Fatalf("FailClaimRetryable calls = %d, want 1 (complete=%d, terminal=%d)", got, store.completeCalls.Load(), store.terminalCalls.Load())
	}
	if got, want := store.lastFailureOp, "launch_execution_timeout"; got != want {
		t.Fatalf("FailureOperation = %q, want %q (logs=%s)", got, want, logs.String())
	}
	if !strings.Contains(logs.String(), `"extension_status.failure_reason":"execution_timeout"`) {
		t.Fatalf("logs missing execution_timeout failure_reason: %s", logs.String())
	}
	if !strings.Contains(logs.String(), `"extension_status.elapsed_seconds"`) {
		t.Fatalf("logs missing elapsed_seconds on execution timeout: %s", logs.String())
	}
	if !strings.Contains(store.lastFailureMessage, "elapsed_seconds=") {
		t.Fatalf("FailureMessage = %q, want elapsed_seconds diagnostic", store.lastFailureMessage)
	}
	assertExecutionAbortMetric(t, reader, "repo", HostFailureReasonExecutionTimeout, 1)
}

func TestExecutionDeadlineRespectsMaxExecutionDurationAndParentCeiling(t *testing.T) {
	t.Parallel()

	now := testObservedAt()
	item := testWorkItem()
	item.LeaseExpiresAt = now.Add(10 * time.Minute)

	// Negative MaxExecutionDuration must fail construction.
	if _, err := NewSource(Config{
		Manifest:             testManifest(),
		CollectorInstanceID:  item.CollectorInstanceID,
		ScopeKind:            scope.KindRepository,
		ConfigHandle:         "cfg-scorecard",
		Runner:               &recordingRunner{},
		MaxExecutionDuration: -time.Second,
	}); err == nil {
		t.Fatal("NewSource(MaxExecutionDuration < 0) error = nil, want rejection")
	}

	runner := &deadlineRecordingRunner{result: completeResult(item, testSDKFact(item))}
	source, err := NewSource(Config{
		Manifest:             testManifest(),
		CollectorInstanceID:  item.CollectorInstanceID,
		ScopeKind:            scope.KindRepository,
		ConfigHandle:         "cfg-scorecard",
		Runner:               runner,
		Clock:                func() time.Time { return now },
		MaxExecutionDuration: 30 * time.Minute,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}
	// Request.Claim.Deadline and runCtx deadline must match now + 30m (decoupled from 10m lease).
	wantDeadline := now.Add(30 * time.Minute)
	runner.result.Claim.Deadline = wantDeadline
	if _, ok, err := source.NextClaimed(context.Background(), item); err != nil || !ok {
		t.Fatalf("NextClaimed() = (ok=%t, err=%v), want (true, nil)", ok, err)
	}
	if got := runner.requests[0].Claim.Deadline; !got.Equal(wantDeadline) {
		t.Fatalf("Claim.Deadline = %s, want %s", got, wantDeadline)
	}
	if got := runner.deadlines[0]; !got.Equal(wantDeadline) {
		t.Fatalf("runCtx deadline = %s, want %s", got, wantDeadline)
	}

	// Tighter parent context deadline clamps both Claim.Deadline and runCtx deadline.
	parentDeadline := now.Add(5 * time.Minute)
	parentCtx, cancel := context.WithDeadline(context.Background(), parentDeadline)
	defer cancel()
	runner.result.Claim.Deadline = parentDeadline
	if _, ok, err := source.NextClaimed(parentCtx, item); err != nil || !ok {
		t.Fatalf("NextClaimed(parentDeadline) = (ok=%t, err=%v), want (true, nil)", ok, err)
	}
	if got := runner.requests[1].Claim.Deadline; !got.Equal(parentDeadline) {
		t.Fatalf("clamped Claim.Deadline = %s, want %s", got, parentDeadline)
	}
	if got := runner.deadlines[1]; !got.Equal(parentDeadline) {
		t.Fatalf("clamped runCtx deadline = %s, want %s", got, parentDeadline)
	}
}

func assertExecutionAbortMetric(t *testing.T, reader *sdkmetric.ManualReader, kind, reason string, want int64) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var got int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_extension_execution_aborts_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				k, okK := dp.Attributes.Value("collector_kind")
				r, okR := dp.Attributes.Value("reason")
				if okK && okR && k.AsString() == kind && r.AsString() == reason {
					got += dp.Value
				}
			}
		}
	}
	if got != want {
		t.Fatalf("eshu_dp_extension_execution_aborts_total{collector_kind=%s,reason=%s} = %d, want %d", kind, reason, got, want)
	}
}

type executionTimeoutClaimStore struct {
	item               workflow.WorkItem
	claim              workflow.Claim
	claimed            atomic.Bool
	completeCalls      atomic.Int32
	retryableCalls     atomic.Int32
	terminalCalls      atomic.Int32
	lastFailureOp      string
	lastFailureMessage string
	onHeartbeat        func() error
	onComplete         func()
	onRetryable        func(workflow.ClaimMutation)
	onTerminal         func(workflow.ClaimMutation)
}

func (s *executionTimeoutClaimStore) ClaimNextEligible(
	context.Context, workflow.ClaimSelector, time.Time, time.Duration,
) (workflow.WorkItem, workflow.Claim, bool, error) {
	if s.claimed.Swap(true) {
		return workflow.WorkItem{}, workflow.Claim{}, false, nil
	}
	return s.item, s.claim, true, nil
}

func (s *executionTimeoutClaimStore) HeartbeatClaim(context.Context, workflow.ClaimMutation) error {
	if s.onHeartbeat != nil {
		return s.onHeartbeat()
	}
	return nil
}

func (s *executionTimeoutClaimStore) CompleteClaim(context.Context, workflow.ClaimMutation) error {
	s.completeCalls.Add(1)
	if s.onComplete != nil {
		s.onComplete()
	}
	return nil
}

func (s *executionTimeoutClaimStore) ReleaseClaim(context.Context, workflow.ClaimMutation) error {
	return nil
}

func (s *executionTimeoutClaimStore) FailClaimRetryable(_ context.Context, m workflow.ClaimMutation) error {
	s.retryableCalls.Add(1)
	s.lastFailureOp = m.FailureOperation
	s.lastFailureMessage = m.FailureMessage
	if s.onRetryable != nil {
		s.onRetryable(m)
	}
	return nil
}

func (s *executionTimeoutClaimStore) FailClaimTerminal(_ context.Context, m workflow.ClaimMutation) error {
	s.terminalCalls.Add(1)
	s.lastFailureOp = m.FailureOperation
	s.lastFailureMessage = m.FailureMessage
	if s.onTerminal != nil {
		s.onTerminal(m)
	}
	return nil
}

// Verify sentinel compatibility check helper compiles cleanly once implemented.
var _ = errors.Is
