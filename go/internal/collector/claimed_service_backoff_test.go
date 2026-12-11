// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type classifiedLaunchCauseError struct {
	class     string
	reason    string
	operation string
	cause     error
}

func (e classifiedLaunchCauseError) Error() string {
	return "collector extension failure: " + e.class + ": " + e.cause.Error()
}
func (e classifiedLaunchCauseError) Unwrap() error            { return e.cause }
func (e classifiedLaunchCauseError) FailureClass() string     { return e.class }
func (e classifiedLaunchCauseError) FailureReason() string    { return e.reason }
func (e classifiedLaunchCauseError) FailureOperation() string { return e.operation }

// TestClaimedServiceExponentialBackoffPreventsRapidRetryExhaustion is the
// red-first regression test for #12476: repeated retryable failures on
// multi-scope terraform_state and ci_cd_run collectors must back off
// exponentially across attempts instead of requeueing every PollInterval (1s)
// and exhausting MaxAttempts in ~10 seconds.
func TestClaimedServiceExponentialBackoffPreventsRapidRetryExhaustion(t *testing.T) {
	t.Parallel()

	for _, kind := range []scope.CollectorKind{scope.CollectorTerraformState, scope.CollectorCICDRun} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()

			now := time.Date(2026, time.December, 10, 18, 0, 0, 0, time.UTC)
			wantDelays := map[int]time.Duration{
				1: 1 * time.Second,
				2: 2 * time.Second,
				3: 4 * time.Second,
				4: 8 * time.Second,
				5: 16 * time.Second,
			}
			for attempt, wantDelay := range wantDelays {
				ctx, cancel := context.WithCancel(context.Background())
				item := testClaimedWorkItem(now)
				item.CollectorKind = kind
				item.SourceSystem = string(kind)
				item.AttemptCount = attempt
				claim := testWorkflowClaim(item.WorkItemID, now)
				store := &stubClaimStore{
					item:  item,
					claim: claim,
					found: true,
					retryableFail: func(context.Context, workflow.ClaimMutation) error {
						cancel()
						return nil
					},
				}
				source := &stubClaimedSource{err: classifiedLaunchCauseError{
					class:     "launch_failure",
					reason:    "process_exit_error",
					operation: "launch_process_exit_error",
					cause:     errors.New("exit status 1"),
				}}
				service := testClaimedService(now, claim, kind, store, source, &stubClaimedCommitter{})
				service.PollInterval = time.Second
				service.MaxAttempts = 10

				if err := service.Run(ctx); err != nil {
					t.Fatalf("attempt %d: Run() error = %v, want nil", attempt, err)
				}
				if store.retryableFailCalls != 1 {
					t.Fatalf("attempt %d: retryableFailCalls = %d, want 1", attempt, store.retryableFailCalls)
				}
				gotDelay := store.lastRetryableFail.VisibleAt.Sub(now)
				if gotDelay != wantDelay {
					t.Fatalf("attempt %d: retry delay = %s, want %s (exponential backoff)", attempt, gotDelay, wantDelay)
				}
			}
		})
	}
}

// TestClaimedServiceBudgetExhaustedLogsUnderlyingCause verifies that when
// MaxAttempts is exhausted on a launch_failure, ClaimedService emits a
// structured WARN log naming both attempt_budget_exhausted and the underlying
// failure class/reason/operation without leaking scope or claim identifiers.
func TestClaimedServiceBudgetExhaustedLogsUnderlyingCause(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now := time.Date(2026, time.December, 10, 18, 30, 0, 0, time.UTC)
	item := testClaimedWorkItem(now)
	item.CollectorKind = scope.CollectorTerraformState
	item.SourceSystem = string(scope.CollectorTerraformState)
	item.LeaseExpiresAt = now.Add(time.Minute)
	item.AttemptCount = 10
	claim := testWorkflowClaim(item.WorkItemID, now)
	store := &stubClaimStore{
		item:  item,
		claim: claim,
		found: true,
		terminalFail: func(context.Context, workflow.ClaimMutation) error {
			cancel()
			return nil
		},
	}
	source := &stubClaimedSource{err: classifiedLaunchCauseError{
		class:     "launch_failure",
		reason:    "expired_dispatch_lease",
		operation: "launch_expired_dispatch_lease",
		cause:     errors.New("claim dispatch lease already expired"),
	}}
	logs := &bytes.Buffer{}
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	defer func() { _ = tp.Shutdown(context.Background()) }()
	service := testClaimedService(now, claim, scope.CollectorTerraformState, store, source, &stubClaimedCommitter{})
	service.MaxAttempts = 10
	service.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	service.Tracer = tp.Tracer("test")

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if store.terminalFailCalls != 1 {
		t.Fatalf("terminalFailCalls = %d, want 1", store.terminalFailCalls)
	}
	if got, want := store.lastTerminalFail.FailureClass, FailureClassAttemptBudgetExhausted; got != want {
		t.Fatalf("FailureClass = %q, want %q", got, want)
	}
	if got, want := store.lastTerminalFail.FailureOperation, "launch_expired_dispatch_lease"; got != want {
		t.Fatalf("FailureOperation = %q, want %q", got, want)
	}
	spanAttrs := map[string]string{}
	for _, span := range exporter.GetSpans() {
		if span.Name != telemetry.SpanCollectorClaimedRun {
			continue
		}
		for _, attr := range span.Attributes {
			spanAttrs[string(attr.Key)] = attr.Value.AsString()
		}
	}
	for key, want := range map[string]string{
		"failure_class":             FailureClassAttemptBudgetExhausted,
		"failure_operation":         "launch_expired_dispatch_lease",
		"underlying_failure_class":  "launch_failure",
		"underlying_failure_reason": "expired_dispatch_lease",
	} {
		if got := spanAttrs[key]; got != want {
			t.Fatalf("span attr %s = %q, want %q (all=%v)", key, got, want, spanAttrs)
		}
	}
	raw := strings.TrimSpace(logs.String())
	if raw == "" {
		t.Fatal("expected structured WARN log on attempt_budget_exhausted, got empty log output")
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(raw), &line); err != nil {
		t.Fatalf("log line is not JSON: %v (%s)", err, raw)
	}
	wantFields := map[string]any{
		"level":                     "WARN",
		"collector_kind":            string(scope.CollectorTerraformState),
		"source_system":             string(scope.CollectorTerraformState),
		"failure_class":             FailureClassAttemptBudgetExhausted,
		"failure_operation":         "launch_expired_dispatch_lease",
		"underlying_failure_class":  "launch_failure",
		"underlying_failure_reason": "expired_dispatch_lease",
		"attempt":                   float64(10),
		"max_attempts":              float64(10),
	}
	for key, want := range wantFields {
		if got := line[key]; got != want {
			t.Fatalf("log %s = %v, want %v (line=%s)", key, got, want, raw)
		}
	}
	for _, forbidden := range []string{item.ScopeID, item.WorkItemID, claim.ClaimID} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("log line leaked %q: %s", forbidden, raw)
		}
	}
}

// TestClaimedServiceRefreshesExpiredDispatchLeaseBeforeLaunch proves that when
// a dispatch heartbeat completes after its own lease TTL elapsed under burst
// load, ClaimedService refreshes the dispatch lease once before invoking
// NextClaimed instead of handing a dead deadline to the satellite.
func TestClaimedServiceRefreshesExpiredDispatchLeaseBeforeLaunch(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	clockNow := time.Date(2026, time.December, 10, 19, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return clockNow
	}
	advance := func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		clockNow = clockNow.Add(d)
	}

	item := testClaimedWorkItem(clock())
	claim := testWorkflowClaim(item.WorkItemID, clock())
	heartbeats := 0
	store := &stubClaimStore{
		item:  item,
		claim: claim,
		found: true,
		heartbeat: func(context.Context, workflow.ClaimMutation) error {
			heartbeats++
			if heartbeats == 2 {
				// Simulate a slow dispatch heartbeat whose round-trip outlived
				// the 1m lease TTL, leaving grantedLease already expired.
				advance(2 * time.Minute)
			}
			return nil
		},
	}
	source := &itemRecordingClaimedSource{
		collected: FactsFromSlice(testScope(), testGeneration(clock()), testFacts(clock())),
		ok:        true,
		cancel:    cancel,
	}
	service := testClaimedService(clock(), claim, scope.CollectorGit, store, source, &stubClaimedCommitter{})
	service.Clock = clock
	service.ClaimLeaseTTL = time.Minute
	service.HeartbeatInterval = 30 * time.Second

	if err := service.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if len(source.got) != 1 {
		t.Fatalf("dispatches = %d, want 1", len(source.got))
	}
	if !source.got[0].LeaseExpiresAt.After(clock()) {
		t.Fatalf("dispatched LeaseExpiresAt = %v, want after clock %v (refreshed live lease)", source.got[0].LeaseExpiresAt, clock())
	}
	if heartbeats < 3 {
		t.Fatalf("heartbeats = %d, want >= 3 (initial + slow dispatch + refresh)", heartbeats)
	}
}

// TestClaimRetryDelayForAttemptBackoffAndCap pins the exponential backoff
// progression, cap at maxClaimRetryDelay (1h), overflow safety at math.MaxInt,
// and provider Retry-After precedence.
func TestClaimRetryDelayForAttemptBackoffAndCap(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		poll      time.Duration
		requested time.Duration
		attempt   int
		want      time.Duration
	}{
		{name: "attempt 0 keeps poll floor", poll: time.Second, attempt: 0, want: time.Second},
		{name: "attempt 1 keeps poll floor", poll: time.Second, attempt: 1, want: time.Second},
		{name: "attempt 2 doubles", poll: time.Second, attempt: 2, want: 2 * time.Second},
		{name: "attempt 5 scales 16x", poll: time.Second, attempt: 5, want: 16 * time.Second},
		{name: "attempt 9 scales 256x", poll: time.Second, attempt: 9, want: 256 * time.Second},
		{name: "high attempt saturates at 1h without overflow", poll: time.Second, attempt: math.MaxInt, want: time.Hour},
		{name: "provider requested delay wins when larger", poll: time.Second, requested: 30 * time.Second, attempt: 3, want: 30 * time.Second},
		{name: "backoff wins once it exceeds requested delay", poll: time.Second, requested: 5 * time.Second, attempt: 5, want: 16 * time.Second},
		{name: "provider requested delay above 1h is capped", poll: time.Second, requested: 24 * time.Hour, attempt: 2, want: time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ClaimRetryDelayForAttempt(tc.poll, tc.requested, tc.attempt); got != tc.want {
				t.Fatalf("ClaimRetryDelayForAttempt(%s, %s, %d) = %s, want %s", tc.poll, tc.requested, tc.attempt, got, tc.want)
			}
		})
	}
}
