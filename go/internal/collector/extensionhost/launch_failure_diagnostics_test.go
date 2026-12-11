// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	statuscollector "github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func derivedTerraformStateWorkItem(now time.Time, suffix string, attempt int) workflow.WorkItem {
	return workflow.WorkItem{
		WorkItemID:          "wi-tfstate-" + suffix,
		RunID:               "run-tfstate-1",
		CollectorKind:       scope.CollectorTerraformState,
		CollectorInstanceID: "terraform-state-primary",
		SourceSystem:        string(scope.CollectorTerraformState),
		ScopeID:             "state_snapshot:s3:263f6923df117b6f60059abdebfa505613e608613f234b5d3a7c79b12e1eeb2" + suffix,
		AcceptanceUnitID:    "repo-app",
		SourceRunID:         "cand-" + suffix,
		GenerationID:        "cand-" + suffix,
		FairnessKey:         "terraform_state:terraform-state-primary",
		Status:              workflow.WorkItemStatusClaimed,
		AttemptCount:        attempt,
		CurrentClaimID:      "claim-tfstate-" + suffix,
		CurrentFencingToken: 1,
		CurrentOwnerID:      "worker-1",
		LeaseExpiresAt:      now.Add(time.Minute),
		VisibleAt:           now.Add(-time.Second),
		CreatedAt:           now.Add(-time.Minute),
		UpdatedAt:           now,
	}
}

func newTerraformStateExtensionSource(
	t *testing.T,
	runner Runner,
	recorder StatusRecorder,
	clock func() time.Time,
	derivedResolver DerivedTargetResolver,
) *Source {
	t.Helper()
	manifest := testManifest()
	manifest.Metadata.ID = "dev.eshu.collector.terraform-state"
	manifest.Spec.CollectorKinds = []string{string(scope.CollectorTerraformState)}
	source, err := NewSource(Config{
		Manifest:              manifest,
		CollectorInstanceID:   "terraform-state-primary",
		ScopeKind:             scope.ScopeKind("component"),
		ConfigHandle:          "cfg-tfstate",
		Runner:                runner,
		StatusRecorder:        recorder,
		Clock:                 clock,
		DerivedTargetResolver: derivedResolver,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}
	return source
}

// TestLaunchFailureSurfacesBoundedCauseInStructuredLogsAndFailureOperation is
// the regression proof for #12476: host-side launch_failure outcomes on derived
// terraform_state scopes must preserve a typed wrapped cause, surface a bounded
// failure reason (plus numeric exit_code / stderr_bytes when applicable) in the
// "component extension result" structured log line, and expose an actionable
// FailureOperation token accepted verbatim by status/collector.
func TestLaunchFailureSurfacesBoundedCauseInStructuredLogsAndFailureOperation(t *testing.T) {
	switch os.Getenv("ESHU_EXTENSIONHOST_LAUNCH_HELPER") {
	case "exit1":
		_, _ = os.Stderr.WriteString("secret-token=should-not-leak missing s3 target parameter\n")
		os.Exit(1)
	case "empty_stdout":
		os.Exit(0)
	case "bad_json":
		_, _ = os.Stdout.WriteString("{not-json")
		os.Exit(0)
	}

	now := time.Now().UTC()
	tests := []struct {
		name              string
		item              func() workflow.WorkItem
		runner            Runner
		derivedResolver   DerivedTargetResolver
		wantSentinel      error
		wantExitErr       bool
		wantReason        string
		wantOperation     string
		wantExitCode      float64
		wantStderrBytesGt float64
	}{
		{
			name: "expired dispatch lease",
			item: func() workflow.WorkItem {
				item := derivedTerraformStateWorkItem(now, "1", 1)
				item.LeaseExpiresAt = now.Add(-2 * time.Second)
				return item
			},
			runner:        &recordingRunner{},
			wantSentinel:  ErrDispatchLeaseExpired,
			wantReason:    HostFailureReasonExpiredDispatchLease,
			wantOperation: "launch_expired_dispatch_lease",
		},
		{
			name: "subprocess non-zero exit",
			item: func() workflow.WorkItem {
				return derivedTerraformStateWorkItem(now, "2", 1)
			},
			runner: ProcessRunner{
				Command: os.Args[0],
				Args:    []string{"-test.run=^TestLaunchFailureSurfacesBoundedCauseInStructuredLogsAndFailureOperation$"},
				Env:     []string{"ESHU_EXTENSIONHOST_LAUNCH_HELPER=exit1"},
			},
			wantSentinel:      ErrProcessLaunch,
			wantExitErr:       true,
			wantReason:        HostFailureReasonProcessExit,
			wantOperation:     "launch_process_exit_error",
			wantExitCode:      1,
			wantStderrBytesGt: 0,
		},
		{
			name: "subprocess spawn error",
			item: func() workflow.WorkItem {
				return derivedTerraformStateWorkItem(now, "3", 1)
			},
			runner: ProcessRunner{
				Command: "/nonexistent/eshu-satellite-binary-12476",
			},
			wantSentinel:  ErrProcessLaunch,
			wantReason:    HostFailureReasonProcessSpawn,
			wantOperation: "launch_process_spawn_error",
		},
		{
			name: "derived target resolver store fault",
			item: func() workflow.WorkItem {
				return derivedTerraformStateWorkItem(now, "4", 1)
			},
			runner: &recordingRunner{},
			derivedResolver: func(context.Context, workflow.WorkItem) (map[string]any, error) {
				return nil, errors.New("connection reset by peer")
			},
			wantSentinel:  ErrDerivedTargetResolve,
			wantReason:    HostFailureReasonDerivedTargetResolve,
			wantOperation: "launch_derived_target_resolve_failed",
		},
		{
			name: "subprocess empty stdout",
			item: func() workflow.WorkItem {
				return derivedTerraformStateWorkItem(now, "5", 1)
			},
			runner: ProcessRunner{
				Command: os.Args[0],
				Args:    []string{"-test.run=^TestLaunchFailureSurfacesBoundedCauseInStructuredLogsAndFailureOperation$"},
				Env:     []string{"ESHU_EXTENSIONHOST_LAUNCH_HELPER=empty_stdout"},
			},
			wantSentinel:  io.EOF,
			wantReason:    HostFailureReasonEmptyStdout,
			wantOperation: "launch_empty_stdout",
		},
		{
			name: "subprocess malformed json stdout",
			item: func() workflow.WorkItem {
				return derivedTerraformStateWorkItem(now, "6", 1)
			},
			runner: ProcessRunner{
				Command: os.Args[0],
				Args:    []string{"-test.run=^TestLaunchFailureSurfacesBoundedCauseInStructuredLogsAndFailureOperation$"},
				Env:     []string{"ESHU_EXTENSIONHOST_LAUNCH_HELPER=bad_json"},
			},
			wantSentinel:  ErrDecodeResult,
			wantReason:    HostFailureReasonDecodeResult,
			wantOperation: "launch_decode_result_failed",
		},
		{
			name: "context deadline exceeded during launch",
			item: func() workflow.WorkItem {
				return derivedTerraformStateWorkItem(now, "7", 1)
			},
			runner:        &recordingRunner{err: context.DeadlineExceeded},
			wantSentinel:  context.DeadlineExceeded,
			wantReason:    HostFailureReasonContextDeadline,
			wantOperation: "launch_context_deadline_exceeded",
		},
		{
			name: "oci adapter execution error",
			item: func() workflow.WorkItem {
				return derivedTerraformStateWorkItem(now, "8", 1)
			},
			runner: OCIRunner{
				ImageRef: ociTestDigest,
				exec: func(_ context.Context, _ string, _ []string, _ []byte, _, stderr io.Writer) error {
					_, _ = stderr.Write([]byte("secret-token=should-not-leak container runtime error"))
					return errors.New("exit status 125")
				},
			},
			wantSentinel:      ErrOCILaunch,
			wantReason:        HostFailureReasonOCIAdapter,
			wantOperation:     "launch_oci_adapter_error",
			wantStderrBytesGt: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := &bytes.Buffer{}
			telemetryAdapter := NewStatusTelemetry(nil, slog.New(slog.NewJSONHandler(logs, nil)))
			source := newTerraformStateExtensionSource(t, tc.runner, telemetryAdapter, func() time.Time { return now }, tc.derivedResolver)
			item := tc.item()

			_, ok, err := source.NextClaimed(context.Background(), item)
			if err == nil {
				t.Fatalf("NextClaimed() error = nil, want retryable launch_failure")
			}
			if ok {
				t.Fatalf("NextClaimed() ok = true, want false")
			}
			assertFailure(t, err, FailureClassLaunchFailure, false)
			if tc.wantSentinel != nil && !errors.Is(err, tc.wantSentinel) {
				t.Fatalf("errors.Is(%v, %v) = false, want wrapped sentinel preserved", err, tc.wantSentinel)
			}
			if tc.wantExitErr {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					t.Fatalf("errors.As(%v, *exec.ExitError) = false, want preserved exit error", err)
				}
			}

			var opCarrier interface{ FailureOperation() string }
			if !errors.As(err, &opCarrier) {
				t.Fatalf("error %T does not expose FailureOperation()", err)
			}
			if got := opCarrier.FailureOperation(); got != tc.wantOperation {
				t.Fatalf("FailureOperation() = %q, want %q", got, tc.wantOperation)
			}
			if got := statuscollector.BoundedFailureOperation(opCarrier.FailureOperation()); got != tc.wantOperation {
				t.Fatalf("status BoundedFailureOperation(%q) = %q, want verbatim", opCarrier.FailureOperation(), got)
			}

			lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
			if len(lines) != 1 {
				t.Fatalf("log lines = %d, want 1: %s", len(lines), logs.String())
			}
			var line map[string]any
			if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
				t.Fatalf("log line is not JSON: %v", err)
			}
			if got := line[LogKeyExtensionStatusFailureReason]; got != tc.wantReason {
				t.Fatalf("log %s = %v, want %q (line=%s)", LogKeyExtensionStatusFailureReason, got, tc.wantReason, lines[0])
			}
			if tc.wantExitCode != 0 {
				if got := line[LogKeyExtensionStatusExitCode]; got != tc.wantExitCode {
					t.Fatalf("log %s = %v, want %v (line=%s)", LogKeyExtensionStatusExitCode, got, tc.wantExitCode, lines[0])
				}
			}
			if tc.wantStderrBytesGt > 0 {
				got, ok := line[LogKeyExtensionStatusStderrBytes].(float64)
				if !ok || got <= tc.wantStderrBytesGt {
					t.Fatalf("log %s = %v, want > %v (line=%s)", LogKeyExtensionStatusStderrBytes, line[LogKeyExtensionStatusStderrBytes], tc.wantStderrBytesGt, lines[0])
				}
			}
			// Security bound: never leak scope ID, instance ID, work item ID, or raw stderr strings.
			for _, forbidden := range []string{item.ScopeID, item.CollectorInstanceID, item.WorkItemID, "secret-token", "missing s3 target", "container runtime error"} {
				if strings.Contains(lines[0], forbidden) {
					t.Fatalf("log line leaked %q: %s", forbidden, lines[0])
				}
			}
		})
	}
}

// TestClaimedServiceAttemptBudgetExhaustedPreservesLaunchFailureCause proves
// that when derived terraform_state scopes repeatedly fail with launch_failure
// and exhaust MaxAttempts, ClaimedService persists attempt_budget_exhausted
// alongside the bounded launch-failure operation (never generic collect_failure)
// so collector readiness surfaces an actionable detail string.
func TestClaimedServiceAttemptBudgetExhaustedPreservesLaunchFailureCause(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	item := derivedTerraformStateWorkItem(now, "9", 10)
	claim := testWorkflowClaim(item)
	claim.LeaseExpiresAt = item.LeaseExpiresAt
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var recordedTerminal workflow.ClaimMutation
	store := &launchFailureClaimStore{
		items:  []workflow.WorkItem{item},
		claims: []workflow.Claim{claim},
		onTerminal: func(m workflow.ClaimMutation) {
			recordedTerminal = m
			cancel()
		},
	}
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	source := newTerraformStateExtensionSource(
		t,
		ProcessRunner{Command: "/nonexistent/eshu-satellite-binary-12476"},
		NewStatusTelemetry(nil, logger),
		func() time.Time { return now },
		nil,
	)
	service := collector.ClaimedService{
		ControlStore:        store,
		Source:              source,
		Committer:           &serviceCommitter{},
		CollectorKind:       scope.CollectorTerraformState,
		CollectorInstanceID: item.CollectorInstanceID,
		OwnerID:             item.CurrentOwnerID,
		ClaimIDFunc:         func() string { return item.CurrentClaimID },
		PollInterval:        time.Second,
		ClaimLeaseTTL:       time.Minute,
		HeartbeatInterval:   30 * time.Second,
		MaxAttempts:         10,
		Clock:               func() time.Time { return now },
		Logger:              logger,
	}

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if store.terminalCalls != 1 {
		t.Fatalf("FailClaimTerminal calls = %d, want 1", store.terminalCalls)
	}
	if got, want := recordedTerminal.FailureClass, collector.FailureClassAttemptBudgetExhausted; got != want {
		t.Fatalf("FailureClass = %q, want %q", got, want)
	}
	if got, want := recordedTerminal.FailureOperation, "launch_process_spawn_error"; got != want {
		t.Fatalf("FailureOperation = %q, want %q (not generic collect_failure)", got, want)
	}
	if !strings.Contains(recordedTerminal.FailureMessage, FailureClassLaunchFailure) {
		t.Fatalf("FailureMessage = %q, want wrapped launch_failure cause", recordedTerminal.FailureMessage)
	}
	if got, want := statuscollector.BoundedFailureOperation(recordedTerminal.FailureOperation), "launch_process_spawn_error"; got != want {
		t.Fatalf("BoundedFailureOperation = %q, want %q", got, want)
	}
}

// TestMultiScopeTerraformStateDerivedBurstIsolatesFailuresAndBacksOff simulates
// a multi-scope derived terraform_state activation where most scopes complete
// or skip unchanged while a subset fail inside the host with launch_failure.
// Healthy scopes must complete, while failing scopes back off exponentially
// with their bounded launch operation instead of immediately exhausting budget.
func TestMultiScopeTerraformStateDerivedBurstIsolatesFailuresAndBacksOff(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	var items []workflow.WorkItem
	var claims []workflow.Claim
	failingScopes := map[string]bool{}
	for i := range 12 {
		suffix := fmt.Sprintf("%02d", i)
		attempt := 1
		switch i {
		case 3:
			attempt = 3
		case 8:
			attempt = 5
		}
		item := derivedTerraformStateWorkItem(now, suffix, attempt)
		items = append(items, item)
		claim := testWorkflowClaim(item)
		claim.LeaseExpiresAt = item.LeaseExpiresAt
		claims = append(claims, claim)
		if i == 3 || i == 8 {
			failingScopes[item.ScopeID] = true
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var retryMutations []workflow.ClaimMutation
	store := &launchFailureClaimStore{
		items: items, claims: claims,
		onRetryable:      func(m workflow.ClaimMutation) { retryMutations = append(retryMutations, m) },
		onExhaustedQueue: cancel,
	}
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	source := newTerraformStateExtensionSource(
		t,
		&scopeSelectiveRunner{failingScopes: failingScopes, observedAt: now},
		NewStatusTelemetry(nil, logger),
		func() time.Time { return now },
		nil,
	)
	service := collector.ClaimedService{
		ControlStore: store, Source: source, Committer: &serviceCommitter{},
		CollectorKind: scope.CollectorTerraformState, CollectorInstanceID: "terraform-state-primary",
		OwnerID: "worker-1", ClaimIDFunc: func() string { return "claim-burst" },
		PollInterval: time.Second, ClaimLeaseTTL: time.Minute, HeartbeatInterval: 30 * time.Second,
		MaxAttempts: 10, Clock: func() time.Time { return now }, Logger: logger,
	}

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if store.completeCalls != 10 {
		t.Fatalf("completeCalls = %d, want 10 healthy derived scopes", store.completeCalls)
	}
	if store.retryableCalls != 2 || store.terminalCalls != 0 {
		t.Fatalf("retryable/terminal calls = %d/%d, want 2/0", store.retryableCalls, store.terminalCalls)
	}
	wantDelays := []time.Duration{4 * time.Second, 16 * time.Second}
	for i, m := range retryMutations {
		if m.FailureClass != FailureClassLaunchFailure || m.FailureOperation != "launch_context_deadline_exceeded" {
			t.Fatalf("retry[%d] class/op = %q/%q, want %q/%q", i, m.FailureClass, m.FailureOperation, FailureClassLaunchFailure, "launch_context_deadline_exceeded")
		}
		if got, want := m.VisibleAt.Sub(now), wantDelays[i]; got != want {
			t.Fatalf("retry[%d] backoff = %s, want %s", i, got, want)
		}
	}
}

type scopeSelectiveRunner struct {
	failingScopes map[string]bool
	observedAt    time.Time
}

func (r *scopeSelectiveRunner) RunCollector(_ context.Context, req Request) (sdkcollector.Result, error) {
	if r.failingScopes[req.Claim.Scope.ID] {
		return sdkcollector.Result{}, context.DeadlineExceeded
	}
	return sdkcollector.Result{
		ProtocolVersion: req.ProtocolVersion,
		Claim:           req.Claim,
		State:           sdkcollector.ResultUnchanged,
		Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: r.observedAt, FreshnessHint: "lineage=lin-1 serial=1"},
		Statuses:        []sdkcollector.Status{{Class: sdkcollector.StatusComplete}},
	}, nil
}

type launchFailureClaimStore struct {
	items            []workflow.WorkItem
	claims           []workflow.Claim
	next             int
	completeCalls    int
	retryableCalls   int
	terminalCalls    int
	onRetryable      func(workflow.ClaimMutation)
	onTerminal       func(workflow.ClaimMutation)
	onExhaustedQueue func()
}

func (s *launchFailureClaimStore) ClaimNextEligible(context.Context, workflow.ClaimSelector, time.Time, time.Duration) (workflow.WorkItem, workflow.Claim, bool, error) {
	if s.next >= len(s.items) {
		if s.onExhaustedQueue != nil {
			s.onExhaustedQueue()
		}
		return workflow.WorkItem{}, workflow.Claim{}, false, nil
	}
	idx := s.next
	s.next++
	return s.items[idx], s.claims[idx], true, nil
}

func (s *launchFailureClaimStore) HeartbeatClaim(context.Context, workflow.ClaimMutation) error {
	return nil
}

func (s *launchFailureClaimStore) CompleteClaim(context.Context, workflow.ClaimMutation) error {
	s.completeCalls++
	return nil
}

func (s *launchFailureClaimStore) ReleaseClaim(context.Context, workflow.ClaimMutation) error {
	return nil
}

func (s *launchFailureClaimStore) FailClaimRetryable(_ context.Context, m workflow.ClaimMutation) error {
	s.retryableCalls++
	if s.onRetryable != nil {
		s.onRetryable(m)
	}
	return nil
}

func (s *launchFailureClaimStore) FailClaimTerminal(_ context.Context, m workflow.ClaimMutation) error {
	s.terminalCalls++
	if s.onTerminal != nil {
		s.onTerminal(m)
	}
	return nil
}
