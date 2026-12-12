// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projection

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const codeCallReleaseWarnMsg = "code call partition lease release failed; the lease may stay held until its TTL"

// TestCodeCallAcquireReportsNotClaimedOnError pins claimed=false on both
// claim error paths of acquireCycleLease (#12560).
func TestCodeCallAcquireReportsNotClaimedOnError(t *testing.T) {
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
			claimFn: func(context.Context, int) (bool, error) { return true, errAmbiguousCodeCallClaim },
			wantErr: errAmbiguousCodeCallClaim,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runner := leaseContextRunner(&leaseContextRecorder{claimFn: tc.claimFn})
			claimed, err := runner.acquireCycleLease(tc.ctx, time.Now(), 1, 2)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("acquireCycleLease() error = %v, want %v", err, tc.wantErr)
			}
			if claimed {
				t.Fatal("acquireCycleLease() claimed = true on a claim error, want false")
			}
		})
	}
}

// TestCodeCallReleaseLogsOnlyOnFailure pins that a successful release logs
// no WARN and that a failed release with no Logger does not panic (#12560).
func TestCodeCallReleaseLogsOnlyOnFailure(t *testing.T) {
	t.Parallel()
	t.Run("success_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextRecorder{}
		var logs bytes.Buffer
		runner := leaseContextRunner(leases)
		runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
		if _, err := runner.processPartitionOnce(context.Background(), time.Now().UTC(), 1, 2, ""); err != nil {
			t.Fatalf("processPartitionOnce() error = %v, want nil", err)
		}
		if _, _, releases, _, _ := leases.snapshot(); releases != 1 {
			t.Fatalf("releases = %d, want 1", releases)
		}
		if strings.Contains(logs.String(), codeCallReleaseWarnMsg) {
			t.Fatalf("release WARN logged after a successful release:\n%s", logs.String())
		}
	})
	t.Run("failure_without_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextRecorder{releaseErr: errors.New("postgres release failed")}
		runner := leaseContextRunner(leases)
		if _, err := runner.processPartitionOnce(context.Background(), time.Now().UTC(), 1, 2, ""); err != nil {
			t.Fatalf("processPartitionOnce() error = %v, want nil", err)
		}
		if _, _, releases, _, _ := leases.snapshot(); releases != 1 {
			t.Fatalf("releases = %d, want 1", releases)
		}
	})
}
