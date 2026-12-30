// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// lateRenewalIntentStore holds the cycle's selection until a heartbeat
// renewal is in flight, then signals that the cycle's work is finishing.
type lateRenewalIntentStore struct {
	*fakeCodeCallIntentStore
	renewalStarted <-chan struct{}
	workDone       func()
}

func (s lateRenewalIntentStore) ListPendingDomainIntents(ctx context.Context, domain string, limit int) ([]model.Row, error) {
	<-s.renewalStarted
	defer s.workDone()
	return s.fakeCodeCallIntentStore.ListPendingDomainIntents(ctx, domain, limit)
}

// TestCodeCallLateRenewalOutcomeLogging runs one partition cycle whose first
// heartbeat renewal returns only after stop. A late error is logged once and
// changes nothing else; a late refusal still takes the lost-lease path and
// is not logged as dropped (#12606).
func TestCodeCallLateRenewalOutcomeLogging(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		renewErr error
	}{
		{name: "late_error", renewErr: errors.New("renewal failed after stop")},
		{name: "late_refusal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var logs bytes.Buffer
				started, workDone, gate := make(chan struct{}), make(chan struct{}), make(chan struct{})
				var startOnce, workOnce sync.Once
				leases := &leaseContextRecorder{claimFn: func(_ context.Context, call int) (bool, error) {
					if call == 1 {
						return true, nil
					}
					startOnce.Do(func() { close(started) })
					<-gate
					return false, tc.renewErr
				}}
				runner := leaseContextRunner(leases)
				runner.Config.LeaseOwner = "cc-1"
				runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
				runner.IntentReader = lateRenewalIntentStore{
					fakeCodeCallIntentStore: &fakeCodeCallIntentStore{},
					renewalStarted:          started,
					workDone:                func() { workOnce.Do(func() { close(workDone) }) },
				}
				var result worker.PartitionProcessResult
				var cycleErr error
				done := make(chan struct{})
				go func() {
					defer close(done)
					result, cycleErr = runner.processPartitionOnce(context.Background(), time.Now().UTC(), 1, 2, "")
				}()
				<-workDone
				// The cycle is now durably blocked in stopHeartbeat, waiting
				// for the held renewal.
				synctest.Wait()
				close(gate)
				<-done

				if !result.LeaseAcquired {
					t.Fatal("LeaseAcquired = false, want true")
				}
				if _, _, releases, _, _ := leases.snapshot(); releases != 1 {
					t.Fatalf("releases = %d, want 1", releases)
				}
				if tc.renewErr == nil {
					if !errors.Is(cycleErr, errCodeCallLeaseHeartbeatRejected) {
						t.Fatalf("cycle error = %v, want the lost-lease rejection", cycleErr)
					}
					if strings.Contains(logs.String(), "dropped late partition lease renewal error") {
						t.Fatalf("logs = %q, a refusal must not be logged as a dropped error", logs.String())
					}
					return
				}
				if cycleErr != nil {
					t.Fatalf("cycle error = %v, want nil", cycleErr)
				}
				assertDroppedRenewalLog(t, logs.String(), string(reducercontract.DomainCodeCalls), 1, 2, "cc-1", telemetry.PhaseReduction, tc.renewErr)
			})
		})
	}
}

// assertDroppedRenewalLog requires exactly one dropped late renewal error
// line, at INFO with its full field set, and no WARN or ERROR beside it.
func assertDroppedRenewalLog(t *testing.T, logs, domain string, partitionID, partitionCount int, owner, phase string, renewErr error) {
	t.Helper()
	var dropped []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(logs), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if rec["level"] == "WARN" || rec["level"] == "ERROR" {
			t.Fatalf("logs = %q, want no WARN or ERROR", logs)
		}
		if rec["msg"] == "dropped late partition lease renewal error after heartbeat stop" {
			dropped = append(dropped, rec)
		}
	}
	if len(dropped) != 1 {
		t.Fatalf("dropped renewal error lines = %d, want exactly 1: %q", len(dropped), logs)
	}
	got := dropped[0]
	want := map[string]any{
		"level":           "INFO",
		"domain":          domain,
		"partition_id":    float64(partitionID),
		"partition_count": float64(partitionCount),
		"lease_owner":     owner,
		"error":           renewErr.Error(),
		"pipeline_phase":  phase,
	}
	for key, value := range want {
		if got[key] != value {
			t.Fatalf("log field %s = %v, want %v (line %v)", key, got[key], value, got)
		}
	}
}
