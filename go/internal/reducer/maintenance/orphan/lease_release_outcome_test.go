// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package orphan

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const orphanReleaseWarnMsg = "graph orphan sweep partition lease release failed; the lease may stay held until its TTL"

// TestOrphanReleaseLogsOnlyOnFailure pins that a successful release logs
// no WARN, a failed release logs exactly one WARN, and a failed release
// with no Logger does not panic (#12560). The WARN's fields are pinned by
// TestOrphanReleaseWarnPinKeys.
func TestOrphanReleaseLogsOnlyOnFailure(t *testing.T) {
	t.Parallel()
	newRunner := func(leases *leaseContextManager, logs *bytes.Buffer) *Runner {
		runner := &Runner{
			Sweeper:      &fakeGraphOrphanSweeper{},
			LeaseManager: leases,
			Config:       Config{LeaseOwner: "o-1", LeaseTTL: time.Minute},
		}
		if logs != nil {
			runner.Logger = slog.New(slog.NewJSONHandler(logs, nil))
		}
		return runner
	}
	t.Run("success_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{}
		var logs bytes.Buffer
		if _, err := newRunner(leases, &logs).RunOnce(context.Background()); err != nil {
			t.Fatalf("RunOnce() error = %v, want nil", err)
		}
		if leases.releases != 1 {
			t.Fatalf("releases = %d, want 1", leases.releases)
		}
		if strings.Contains(logs.String(), orphanReleaseWarnMsg) {
			t.Fatalf("release WARN logged after a successful release:\n%s", logs.String())
		}
	})
	t.Run("failure_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{releaseErr: errors.New("postgres release failed")}
		var logs bytes.Buffer
		if _, err := newRunner(leases, &logs).RunOnce(context.Background()); err != nil {
			t.Fatalf("RunOnce() error = %v, want nil", err)
		}
		if leases.releases != 1 {
			t.Fatalf("releases = %d, want 1", leases.releases)
		}
		if got := strings.Count(logs.String(), orphanReleaseWarnMsg); got != 1 {
			t.Fatalf("release WARN count = %d, want exactly 1:\n%s", got, logs.String())
		}
		if !strings.Contains(logs.String(), `"level":"WARN"`) || !strings.Contains(logs.String(), `"release_trigger":"cycle_exit"`) {
			t.Fatalf("release WARN missing WARN level or cycle_exit trigger:\n%s", logs.String())
		}
	})
	t.Run("failure_without_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{releaseErr: errors.New("postgres release failed")}
		if _, err := newRunner(leases, nil).RunOnce(context.Background()); err != nil {
			t.Fatalf("RunOnce() error = %v, want nil", err)
		}
		if leases.releases != 1 {
			t.Fatalf("releases = %d, want 1", leases.releases)
		}
	})
}
