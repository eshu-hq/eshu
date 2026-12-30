// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package worker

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

	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// lateRenewalIntentReader holds the cycle's selection until a heartbeat
// renewal is in flight, then signals that the cycle's work is finishing.
type lateRenewalIntentReader struct {
	*fakeSharedIntentReader
	renewalStarted <-chan struct{}
	workDone       func()
}

func (r lateRenewalIntentReader) ListPendingDomainIntents(ctx context.Context, domain string, limit int) ([]model.Row, error) {
	<-r.renewalStarted
	defer r.workDone()
	return r.fakeSharedIntentReader.ListPendingDomainIntents(ctx, domain, limit)
}

// TestSharedProjectionLateRenewalOutcomeLogging runs one cycle whose first
// heartbeat renewal returns only after stop. A late error is logged once and
// changes nothing else; a late refusal still takes the lost-lease path and
// is not logged as dropped (#12606).
func TestSharedProjectionLateRenewalOutcomeLogging(t *testing.T) {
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
				inst, reader, _, _ := heartbeatObservers(t)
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
				cfg := leaseContextConfig(time.Minute)
				cfg.Instruments = inst
				cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
				intents := lateRenewalIntentReader{
					fakeSharedIntentReader: &fakeSharedIntentReader{},
					renewalStarted:         started,
					workDone:               func() { workOnce.Do(func() { close(workDone) }) },
				}
				var result PartitionProcessResult
				var cycleErr error
				done := make(chan struct{})
				go func() {
					defer close(done)
					result, cycleErr = processLeaseContextPartition(context.Background(), leases, intents, cfg)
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
				if _, _, _, releases, _, _ := leases.snapshot(); releases != 1 {
					t.Fatalf("releases = %d, want 1", releases)
				}
				missed := heartbeatMissedTotal(t, reader)
				if tc.renewErr == nil {
					if !errors.Is(cycleErr, errSharedProjectionLeaseHeartbeatRejected) || missed != 1 {
						t.Fatalf("cycle error = %v missed = %d, want the lost-lease rejection and 1", cycleErr, missed)
					}
					if strings.Contains(logs.String(), "dropped late partition lease renewal error") {
						t.Fatalf("logs = %q, a refusal must not be logged as a dropped error", logs.String())
					}
					return
				}
				if cycleErr != nil || missed != 0 {
					t.Fatalf("cycle error = %v missed = %d, want nil and 0", cycleErr, missed)
				}
				assertDroppedRenewalLog(t, logs.String(), cfg.Domain, 1, 2, "w-1", telemetry.PhaseShared, tc.renewErr)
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
