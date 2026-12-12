// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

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

// TestBackstopLateRenewalOutcomeLogging runs one shard whose first heartbeat
// renewal returns only after stop. A late error is logged once and changes
// nothing else; a late refusal still takes the lost-lease path and is not
// logged as dropped (#12606).
func TestBackstopLateRenewalOutcomeLogging(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		renewErr   error
		wantCursor string
	}{
		{name: "late_error", renewErr: errors.New("renewal failed after stop")},
		{name: "late_refusal", wantCursor: "scope-keep"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				inst, reader := newBackstopTestInstruments(t)
				var logs bytes.Buffer
				started, workDone, gate := make(chan struct{}), make(chan struct{}), make(chan struct{})
				var once sync.Once
				leases := &leaseContextStore{claimFn: func(_ context.Context, call int) (bool, error) {
					if call == 1 {
						return true, nil
					}
					once.Do(func() { close(started) })
					<-gate
					return false, tc.renewErr
				}}
				store := &fakeBackstopStore{onLoadStart: func(context.Context) {
					<-started
					close(workDone)
				}}
				runner := leaseContextRunner(store, leases, time.Minute)
				runner.setCursor(1, "scope-keep")
				runner.Instruments = inst
				runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
				errc := make(chan error, 1)
				go func() {
					errc <- runner.runShard(context.Background(), runner.Config.withDefaults(), CorpusState{CurrentCatalogFP: "fp-cur"}, 1)
				}()
				<-workDone
				// runShard is now durably blocked in stopHeartbeat, waiting
				// for the held renewal.
				synctest.Wait()
				close(gate)
				shardErr := <-errc

				if got := runner.CursorSnapshot()[1]; got != tc.wantCursor {
					t.Fatalf("cursor = %q, want %q", got, tc.wantCursor)
				}
				if _, _, _, releases, _ := leases.snapshot(); releases != 1 {
					t.Fatalf("releases = %d, want 1", releases)
				}
				outcome := func(name string) uint64 {
					return metricHistogramCount(t, reader, "eshu_dp_relationship_backstop_shard_duration_seconds", map[string]string{
						telemetry.MetricDimensionOutcome: name,
					})
				}
				success := outcome(telemetry.RelationshipMaintenanceOutcomeSuccess)
				lost := outcome(telemetry.RelationshipMaintenanceOutcomeLeaseLost)
				if tc.renewErr == nil {
					if !errors.Is(shardErr, ErrLeaseLost) || lost != 1 || success != 0 {
						t.Fatalf("runShard() error = %v lease_lost=%d success=%d, want ErrLeaseLost, 1, 0", shardErr, lost, success)
					}
					if strings.Contains(logs.String(), "dropped late partition lease renewal error") {
						t.Fatalf("logs = %q, a refusal must not be logged as a dropped error", logs.String())
					}
					return
				}
				if shardErr != nil || lost != 0 || success != 1 {
					t.Fatalf("runShard() error = %v lease_lost=%d success=%d, want nil, 0, 1", shardErr, lost, success)
				}
				assertDroppedRenewalLog(t, logs.String(), LeaseDomain, 1, 2, "o-1", telemetry.PhaseReduction, tc.renewErr)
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
