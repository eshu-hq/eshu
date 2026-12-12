// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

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

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// lateRenewalPruner holds the pass's prune until a heartbeat renewal is in
// flight, then signals that the pass's work is finishing.
type lateRenewalPruner struct {
	renewalStarted <-chan struct{}
	workDone       chan<- struct{}
}

func (p lateRenewalPruner) PruneSupersededGenerations(context.Context, Policy) (Result, error) {
	<-p.renewalStarted
	close(p.workDone)
	return Result{}, nil
}

// TestRetentionLateRenewalOutcomeLogging runs one pass whose first heartbeat
// renewal returns only after stop. A late error is logged once and changes
// nothing else; a late refusal still takes the lost-lease path and is not
// logged as dropped (#12606).
func TestRetentionLateRenewalOutcomeLogging(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		renewErr     error
		wantReleases int
	}{
		{name: "late_error", renewErr: errors.New("renewal failed after stop"), wantReleases: 1},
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
				runner := &Runner{
					Pruner:       lateRenewalPruner{renewalStarted: started, workDone: workDone},
					LeaseManager: leases,
					Logger:       slog.New(slog.NewJSONHandler(&logs, nil)),
					Config:       Config{LeaseOwner: "o-1", LeaseTTL: time.Minute},
				}
				var result Result
				var passErr error
				done := make(chan struct{})
				go func() {
					defer close(done)
					result, passErr = runner.RunOnce(context.Background())
				}()
				<-workDone
				// RunOnce is now durably blocked in release, waiting for the
				// held renewal.
				synctest.Wait()
				close(gate)
				<-done

				if passErr != nil || !result.LeaseAcquired {
					t.Fatalf("RunOnce() = %+v, %v, want an acquired lease and nil", result, passErr)
				}
				if _, _, releases, _ := leases.snapshot(); releases != tc.wantReleases {
					t.Fatalf("releases = %d, want %d", releases, tc.wantReleases)
				}
				if tc.renewErr == nil {
					if !strings.Contains(logs.String(), "generation retention partition lease lost during renewal") {
						t.Fatalf("logs = %q, want the lost-lease WARN", logs.String())
					}
					if strings.Contains(logs.String(), "dropped late partition lease renewal error") {
						t.Fatalf("logs = %q, a refusal must not be logged as a dropped error", logs.String())
					}
					return
				}
				assertDroppedRenewalLog(t, logs.String(), generationRetentionLeaseDomain, 0, 1, "o-1", telemetry.PhaseReduction, tc.renewErr)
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
