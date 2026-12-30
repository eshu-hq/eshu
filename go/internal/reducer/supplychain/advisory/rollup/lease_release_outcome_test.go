// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	pgrollup "github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
)

const rollupReleaseWarnMsg = "failed to release advisory catalog rollup lease; the lease may stay held until its TTL"

// TestRollupClaimErrorsReportNoRemainingWork pins workRemains=false on both
// claim error paths, so a caller never loops on a failed claim (#12560).
func TestRollupClaimErrorsReportNoRemainingWork(t *testing.T) {
	t.Parallel()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		claimFn func(context.Context, int) (bool, error)
		wantErr error
	}{
		{name: "shutdown", ctx: cancelled, wantErr: context.Canceled},
		{
			name:    "claim_error",
			ctx:     context.Background(),
			claimFn: func(context.Context, int) (bool, error) { return true, errAmbiguousRollupClaim },
			wantErr: errAmbiguousRollupClaim,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			leases := &leaseContextManager{claimFn: tc.claimFn}
			remains, err := leaseContextMaintainer(nil, leases).RunOnce(tc.ctx)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("RunOnce() error = %v, want %v", err, tc.wantErr)
			}
			if remains {
				t.Fatal("RunOnce() workRemains = true on a claim error, want false")
			}
		})
	}
}

// TestRollupReleaseLogsOnlyOnFailure pins that a successful release logs no
// WARN and that a failed release with no Logger does not panic (#12560).
func TestRollupReleaseLogsOnlyOnFailure(t *testing.T) {
	t.Parallel()
	t.Run("success_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{}
		var logs bytes.Buffer
		m := leaseContextMaintainer(nil, leases)
		m.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
		if _, err := m.RunOnce(context.Background()); err != nil {
			t.Fatalf("RunOnce() error = %v, want nil", err)
		}
		if _, _, _, releases, _ := leases.snapshot(); releases != 1 {
			t.Fatalf("releases = %d, want 1", releases)
		}
		if strings.Contains(logs.String(), rollupReleaseWarnMsg) {
			t.Fatalf("release WARN logged after a successful release:\n%s", logs.String())
		}
	})
	t.Run("failure_without_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{releaseErr: errors.New("postgres release failed")}
		if _, err := leaseContextMaintainer(nil, leases).RunOnce(context.Background()); err != nil {
			t.Fatalf("RunOnce() error = %v, want nil", err)
		}
		if _, _, _, releases, _ := leases.snapshot(); releases != 1 {
			t.Fatalf("releases = %d, want 1", releases)
		}
	})
}

// TestMaintainerRunBackoffDoublesToFiveMinuteCap pins the retry backoff:
// it doubles from the poll interval and stops at five minutes.
func TestMaintainerRunBackoffDoublesToFiveMinuteCap(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &fakeRollupStore{
		state:      pgrollup.State{ContractVersion: pgrollup.ContractVersion, BackfillComplete: true},
		dirtyDepth: 1,
		drainErr:   errors.New("transient postgres timeout"),
	}
	var waits []time.Duration
	m := Maintainer{
		Store:        store,
		LeaseManager: &fakeLeaseManager{claimed: true},
		PollInterval: 2 * time.Minute,
		Wait: func(_ context.Context, d time.Duration) error {
			waits = append(waits, d)
			if len(waits) == 4 {
				cancel()
				return context.Canceled
			}
			return nil
		},
	}
	if err := m.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	want := []time.Duration{2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 5 * time.Minute}
	if len(waits) != len(want) {
		t.Fatalf("waits = %v, want %v", waits, want)
	}
	for i := range want {
		if waits[i] != want[i] {
			t.Fatalf("waits = %v, want %v", waits, want)
		}
	}
}
