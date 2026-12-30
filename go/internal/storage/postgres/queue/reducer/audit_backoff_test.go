// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"

	// auditTestFailure is a self-classifying Retryable failure for testing
	// ReducerQueue.Fail/FailBatch scheduling across wake sites.
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
)

type auditTestFailure struct {
	class   string
	message string
	details string
}

func (e auditTestFailure) Error() string          { return e.message }
func (e auditTestFailure) Retryable() bool        { return true }
func (e auditTestFailure) FailureClass() string   { return e.class }
func (e auditTestFailure) FailureDetails() string { return e.details }

// TestAuditWaitBackoffEscalatesAndCapsAtBackstop is the #11104 TDD regression:
// an audit-site wait (no provider wake, e.g. shared_edge_target_not_ready)
// must start at a short backoff (2s) so transient cross-scope races settle
// inside the 4-minute drain window, double on each deferral, and cap at
// WaitingBackstopDelay (10m) so a permanently absent target never spins tight.
func TestAuditWaitBackoffEscalatesAndCapsAtBackstop(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 29, 15, 0, 0, 0, time.UTC)
	cycleStart := now.Add(-15 * time.Second)

	wantDelays := []time.Duration{
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		32 * time.Second,
		64 * time.Second,
		128 * time.Second,
		256 * time.Second,
		512 * time.Second,
		WaitingBackstopDelay,
		WaitingBackstopDelay,
		WaitingBackstopDelay,
	}

	cause := sharedEdgeTargetMissCause(t)
	intent := reducercontract.Intent{
		IntentID:       "intent-du-audit-backoff",
		Domain:         reducer.DomainDeployableUnitCorrelation,
		AttemptCount:   1,
		CycleStartedAt: cycleStart,
	}

	var cumulative time.Duration
	for step, wantDelay := range wantDelays {
		database := &fakeExecQueryer{}
		queue := ReducerQueue{
			database:      database,
			LeaseOwner:    "reducer-1",
			LeaseDuration: time.Minute,
			RetryDelay:    30 * time.Second,
			MaxRetryDelay: time.Hour,
			MaxAttempts:   3,
			Now:           func() time.Time { return now },
		}
		if err := queue.Fail(context.Background(), intent, cause); err != nil {
			t.Fatalf("deferral %d: Fail() error = %v", step+1, err)
		}
		if len(database.queries) != 1 {
			t.Fatalf("deferral %d: query count = %d, want 1", step+1, len(database.queries))
		}
		args := database.queries[0].args
		gotVisibleAt, ok := args[4].(time.Time)
		if !ok {
			t.Fatalf("deferral %d: args[4] type = %T, want time.Time", step+1, args[4])
		}
		gotDelay := gotVisibleAt.Sub(now)
		if gotDelay != wantDelay {
			t.Fatalf("deferral %d: delay = %v, want %v", step+1, gotDelay, wantDelay)
		}
		gotClass, _ := args[1].(string)
		gotMessage, _ := args[2].(string)
		gotDetails, _ := args[3].(string)
		if gotClass != workload.SharedEdgeTargetNotReadyFailureClass {
			t.Fatalf("deferral %d: failure_class = %q, want %q", step+1, gotClass, workload.SharedEdgeTargetNotReadyFailureClass)
		}
		// Feed the durable failure record back as Claim would on the next try,
		// with AttemptCount still frozen at 1 (non-counting class).
		intent.Failure = &reducercontract.FailureRecord{
			FailureClass: gotClass,
			Message:      gotMessage,
			Details:      gotDetails,
		}
		if step < 4 {
			cumulative += gotDelay
		}
		now = now.Add(gotDelay)
	}
	// First four deferrals (2+4+8+16 = 30s) cover both the 9ms-1s natural race
	// and the 25s forced-order hold well inside the 4-minute drain bound.
	if cumulative != 30*time.Second {
		t.Fatalf("cumulative first 4 deferrals = %v, want 30s", cumulative)
	}
}

// TestAuditWaitBackoffCoversEveryAuditWakeSiteClassAndLeavesOtherSitesUnchanged
// verifies that every WaitingWakeSiteAudit class in WaitingDeferralMap uses the
// short escalating backoff, while in_tx and completion_event classes stay on
// WaitingBackstopDelay (10m) and counting/not_a_wait classes stay on normal
// queue backoff with no audit marker written into failure_details.
func TestAuditWaitBackoffCoversEveryAuditWakeSiteClassAndLeavesOtherSitesUnchanged(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 29, 15, 30, 0, 0, time.UTC)
	cycleStart := now.Add(-time.Minute)

	runFail := func(t *testing.T, class string) (delay time.Duration, details string) {
		t.Helper()
		database := &fakeExecQueryer{}
		queue := ReducerQueue{
			database:      database,
			LeaseOwner:    "reducer-1",
			LeaseDuration: time.Minute,
			RetryDelay:    30 * time.Second,
			MaxRetryDelay: time.Hour,
			MaxAttempts:   3,
			Now:           func() time.Time { return now },
		}
		intent := reducercontract.Intent{
			IntentID:       "intent-" + class,
			Domain:         reducer.DomainDeployableUnitCorrelation,
			AttemptCount:   1,
			CycleStartedAt: cycleStart,
		}
		cause := auditTestFailure{class: class, message: "deferred " + class, details: "details " + class}
		if err := queue.Fail(context.Background(), intent, cause); err != nil {
			t.Fatalf("Fail(%s) error = %v", class, err)
		}
		if len(database.queries) != 1 {
			t.Fatalf("Fail(%s): query count = %d, want 1", class, len(database.queries))
		}
		visibleAt := database.queries[0].args[4].(time.Time)
		details, _ = database.queries[0].args[3].(string)
		return visibleAt.Sub(now), details
	}

	var auditClasses int
	for _, entry := range WaitingDeferralMap() {
		if entry.WakeSite != WaitingWakeSiteAudit {
			continue
		}
		auditClasses++
		delay, details := runFail(t, entry.FailureClass)
		if delay != WaitingAuditInitialBackoff {
			t.Errorf("audit class %q initial delay = %v, want %v", entry.FailureClass, delay, WaitingAuditInitialBackoff)
		}
		if !strings.Contains(details, "audit-wait-deferral:") {
			t.Errorf("audit class %q details missing marker: %q", entry.FailureClass, details)
		}
	}
	if auditClasses == 0 {
		t.Fatal("WaitingDeferralMap has zero WaitingWakeSiteAudit entries")
	}

	// Non-audit parked classes (in_tx and completion_event) must keep the
	// 10-minute backstop and write no audit deferral marker.
	for _, class := range []string{
		reducercontract.GenerationActivationNotReadyFailureClass,
		dependency.DeployableUnitCorrelationCanonicalNodesNotReadyFailureClass,
		cloud.CloudAdmissionNotReadyFailureClass,
	} {
		delay, details := runFail(t, class)
		if delay != WaitingBackstopDelay {
			t.Errorf("non-audit parked class %q delay = %v, want %v", class, delay, WaitingBackstopDelay)
		}
		if strings.Contains(details, "audit-wait-deferral:") {
			t.Errorf("non-audit parked class %q unexpectedly wrote audit marker: %q", class, details)
		}
	}

	// Counting / not-a-wait classes must keep normal queue backoff (attempt=1
	// -> 30s * 2 = 60s) and write no audit deferral marker.
	for _, class := range []string{
		"aws_cloud_runtime_drift_write_superseded",
		"reducer_retryable",
	} {
		delay, details := runFail(t, class)
		if delay != time.Minute {
			t.Errorf("unparked class %q delay = %v, want 1m (normal backoff)", class, delay)
		}
		if strings.Contains(details, "audit-wait-deferral:") {
			t.Errorf("unparked class %q unexpectedly wrote audit marker: %q", class, details)
		}
	}
}

// TestAuditWaitBackoffResetsOnNewCycleClassChangeOrCorruptMarker verifies every
// boundary condition of marker parsing: a different prior class, a reopened
// repair cycle, an absent marker (rolling upgrade), or a corrupt marker all
// reset cleanly to WaitingAuditInitialBackoff instead of stranding or panicking.
func TestAuditWaitBackoffResetsOnNewCycleClassChangeOrCorruptMarker(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 29, 16, 0, 0, 0, time.UTC)
	cycleA := now.Add(-2 * time.Minute)
	cycleB := now.Add(-10 * time.Second)

	cases := []struct {
		name      string
		intent    reducercontract.Intent
		wantDelay time.Duration
	}{
		{
			name: "different prior failure class resets to initial delay",
			intent: reducercontract.Intent{
				IntentID: "i1", Domain: reducer.DomainDeployableUnitCorrelation,
				AttemptCount: 1, CycleStartedAt: cycleA,
				Failure: &reducercontract.FailureRecord{
					FailureClass: correlation.DeployableUnitCorrelationResolutionNotReadyFailureClass,
					Details:      "audit-wait-deferral: deferrals=8 cycle-started-at=" + cycleA.UTC().Format(time.RFC3339Nano),
				},
			},
			wantDelay: WaitingAuditInitialBackoff,
		},
		{
			name: "reopened repair cycle resets to initial delay",
			intent: reducercontract.Intent{
				IntentID: "i2", Domain: reducer.DomainDeployableUnitCorrelation,
				AttemptCount: 1, CycleStartedAt: cycleB,
				Failure: &reducercontract.FailureRecord{
					FailureClass: workload.SharedEdgeTargetNotReadyFailureClass,
					Details:      "prior\naudit-wait-deferral: deferrals=8 cycle-started-at=" + cycleA.UTC().Format(time.RFC3339Nano),
				},
			},
			wantDelay: WaitingAuditInitialBackoff,
		},
		{
			name: "absent marker from older binary resets to initial delay",
			intent: reducercontract.Intent{
				IntentID: "i3", Domain: reducer.DomainDeployableUnitCorrelation,
				AttemptCount: 1, CycleStartedAt: cycleA,
				Failure: &reducercontract.FailureRecord{
					FailureClass: workload.SharedEdgeTargetNotReadyFailureClass,
					Details:      "legacy failure details without marker",
				},
			},
			wantDelay: WaitingAuditInitialBackoff,
		},
		{
			name: "corrupt marker resets to initial delay",
			intent: reducercontract.Intent{
				IntentID: "i4", Domain: reducer.DomainDeployableUnitCorrelation,
				AttemptCount: 1, CycleStartedAt: cycleA,
				Failure: &reducercontract.FailureRecord{
					FailureClass: workload.SharedEdgeTargetNotReadyFailureClass,
					Details:      "prior\naudit-wait-deferral: deferrals=-3 cycle-started-at=not-a-time",
				},
			},
			wantDelay: WaitingAuditInitialBackoff,
		},
		{
			name: "valid same-cycle marker continues escalation",
			intent: reducercontract.Intent{
				IntentID: "i5", Domain: reducer.DomainDeployableUnitCorrelation,
				AttemptCount: 1, CycleStartedAt: cycleA,
				Failure: &reducercontract.FailureRecord{
					FailureClass: workload.SharedEdgeTargetNotReadyFailureClass,
					Details:      "prior\naudit-wait-deferral: deferrals=3 cycle-started-at=" + cycleA.UTC().Format(time.RFC3339Nano),
				},
			},
			wantDelay: 16 * time.Second,
		},
	}

	cause := sharedEdgeTargetMissCause(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database := &fakeExecQueryer{}
			queue := ReducerQueue{
				database:      database,
				LeaseOwner:    "reducer-1",
				LeaseDuration: time.Minute,
				RetryDelay:    30 * time.Second,
				MaxAttempts:   3,
				Now:           func() time.Time { return now },
			}
			if err := queue.Fail(context.Background(), tc.intent, cause); err != nil {
				t.Fatalf("Fail() error = %v", err)
			}
			gotDelay := database.queries[0].args[4].(time.Time).Sub(now)
			if gotDelay != tc.wantDelay {
				t.Fatalf("delay = %v, want %v", gotDelay, tc.wantDelay)
			}
		})
	}
}

// TestAuditWaitBackoffPreservesMarkerWithinMaxFailureDetailsBytes ensures a
// full-length multibyte failure_details value never truncates off the deferral
// marker and never exceeds queuestore.MaxFailureDetailsBytes.
func TestAuditWaitBackoffPreservesMarkerWithinMaxFailureDetailsBytes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 29, 16, 30, 0, 0, time.UTC)
	cycleStart := now.Add(-time.Minute)
	// Multi-byte UTF-8 runes exceeding the 4096-byte failure_details cap.
	hugeDetails := strings.Repeat("é", 3000)
	cause := auditTestFailure{
		class:   workload.SharedEdgeTargetNotReadyFailureClass,
		message: "missing target",
		details: hugeDetails,
	}

	database := &fakeExecQueryer{}
	queue := ReducerQueue{
		database:      database,
		LeaseOwner:    "reducer-1",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}
	intent := reducercontract.Intent{
		IntentID:       "intent-huge-details",
		Domain:         reducer.DomainDeployableUnitCorrelation,
		AttemptCount:   1,
		CycleStartedAt: cycleStart,
	}
	if err := queue.Fail(context.Background(), intent, cause); err != nil {
		t.Fatalf("first Fail() error = %v", err)
	}
	stored, _ := database.queries[0].args[3].(string)
	if len(stored) > queuestore.MaxFailureDetailsBytes {
		t.Fatalf("stored details len = %d, exceeds limit %d", len(stored), queuestore.MaxFailureDetailsBytes)
	}
	if !utf8.ValidString(stored) {
		t.Fatal("stored details is not valid UTF-8 after marker append")
	}

	// A second deferral fed the stored details must escalate to 4s.
	intent.Failure = &reducercontract.FailureRecord{
		FailureClass: workload.SharedEdgeTargetNotReadyFailureClass,
		Details:      stored,
	}
	database2 := &fakeExecQueryer{}
	queue.database = database2
	if err := queue.Fail(context.Background(), intent, cause); err != nil {
		t.Fatalf("second Fail() error = %v", err)
	}
	gotDelay := database2.queries[0].args[4].(time.Time).Sub(now)
	if gotDelay != 4*time.Second {
		t.Fatalf("second deferral delay after huge details = %v, want 4s (marker lost?)", gotDelay)
	}
}

// TestAuditWaitBackoffFailBatchAndJitter verifies FailBatch dispatches through
// the same audit-site backoff path and respects JitterFraction clamped to
// WaitingBackstopDelay.
func TestAuditWaitBackoffFailBatchAndJitter(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 29, 17, 0, 0, 0, time.UTC)
	cycleStart := now.Add(-time.Minute)
	database := &fakeExecQueryer{}
	queue := ReducerQueue{
		database:       database,
		LeaseOwner:     "reducer-1",
		LeaseDuration:  time.Minute,
		JitterFraction: 0.1,
		JitterSource:   func() float64 { return 0.5 },
		Now:            func() time.Time { return now },
	}
	intents := []reducercontract.Intent{
		{
			IntentID: "batch-audit-1", Domain: reducer.DomainDeployableUnitCorrelation,
			AttemptCount: 1, CycleStartedAt: cycleStart,
		},
		{
			IntentID: "batch-audit-capped", Domain: reducer.DomainDeployableUnitCorrelation,
			AttemptCount: 1, CycleStartedAt: cycleStart,
			Failure: &reducercontract.FailureRecord{
				FailureClass: workload.SharedEdgeTargetNotReadyFailureClass,
				Details:      "audit-wait-deferral: deferrals=12 cycle-started-at=" + cycleStart.UTC().Format(time.RFC3339Nano),
			},
		},
	}
	causes := []error{
		sharedEdgeTargetMissCause(t),
		sharedEdgeTargetMissCause(t),
	}
	if err := queue.FailBatch(context.Background(), intents, causes); err != nil {
		t.Fatalf("FailBatch() error = %v", err)
	}
	if len(database.queries) != 2 {
		t.Fatalf("query count = %d, want 2", len(database.queries))
	}
	// Step 0 with 0.1 jitter and 0.5 sample = 2s + 0.1s = 2.1s.
	gotFirst := database.queries[0].args[4].(time.Time).Sub(now)
	if want := 2100 * time.Millisecond; gotFirst != want {
		t.Fatalf("batch[0] delay = %v, want %v", gotFirst, want)
	}
	// Step 12 with jitter must stay clamped to WaitingBackstopDelay (10m).
	gotSecond := database.queries[1].args[4].(time.Time).Sub(now)
	if gotSecond != WaitingBackstopDelay {
		t.Fatalf("batch[1] capped delay = %v, want %v", gotSecond, WaitingBackstopDelay)
	}
	// Sanity: a plain non-Retryable error never enters the backoff path.
	if reducer.IsRetryable(errors.New("plain")) {
		t.Fatal("plain error reported Retryable")
	}
}
