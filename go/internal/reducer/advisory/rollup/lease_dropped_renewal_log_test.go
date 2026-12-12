// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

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

	pgrollup "github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// lateRenewalRollupStore holds the tick's state read until a heartbeat
// renewal is in flight, then signals that the tick's work is finishing.
type lateRenewalRollupStore struct {
	*fakeRollupStore
	renewalStarted <-chan struct{}
	workDone       chan<- struct{}
}

func (s lateRenewalRollupStore) EnsureState(ctx context.Context) (pgrollup.State, error) {
	<-s.renewalStarted
	close(s.workDone)
	return s.fakeRollupStore.EnsureState(ctx)
}

// TestRollupLateRenewalOutcomeLogging runs one tick whose first heartbeat
// renewal returns only after stop. A late error is logged once and changes
// nothing else; a late refusal still takes the lost-lease path and is not
// logged as dropped (#12606).
func TestRollupLateRenewalOutcomeLogging(t *testing.T) {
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
				var once sync.Once
				leases := &leaseContextManager{claimFn: func(_ context.Context, call int) (bool, error) {
					if call == 1 {
						return true, nil
					}
					once.Do(func() { close(started) })
					<-gate
					return false, tc.renewErr
				}}
				store := lateRenewalRollupStore{
					fakeRollupStore: &fakeRollupStore{state: pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: true}},
					renewalStarted:  started,
					workDone:        workDone,
				}
				m := leaseContextMaintainer(store, leases)
				m.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
				var workRemains bool
				var tickErr error
				done := make(chan struct{})
				go func() {
					defer close(done)
					workRemains, tickErr = m.RunOnce(context.Background())
				}()
				<-workDone
				// RunOnce is now durably blocked stopping the heartbeat,
				// waiting for the held renewal.
				synctest.Wait()
				close(gate)
				<-done

				if workRemains || tickErr != nil {
					t.Fatalf("RunOnce() = %v, %v, want false, nil", workRemains, tickErr)
				}
				if _, _, _, releases, _ := leases.snapshot(); releases != 1 {
					t.Fatalf("releases = %d, want 1", releases)
				}
				if tc.renewErr == nil {
					if !strings.Contains(logs.String(), "lost advisory catalog rollup lease during tick") {
						t.Fatalf("logs = %q, want the lost-lease WARN", logs.String())
					}
					if strings.Contains(logs.String(), "dropped late partition lease renewal error") {
						t.Fatalf("logs = %q, a refusal must not be logged as a dropped error", logs.String())
					}
					return
				}
				assertDroppedRenewalLog(t, logs.String(), Domain, 0, 1, "o-1", telemetry.PhaseReduction, tc.renewErr)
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
