// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cleanup

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

const cleanupReleaseWarnMsg = "code value-flow stale cleanup partition lease release failed; the lease may stay held until its TTL"

// TestCleanupReleaseLogsOnlyOnFailure pins that a successful release logs no
// WARN and that a failed release with no Logger does not panic (#12560).
func TestCleanupReleaseLogsOnlyOnFailure(t *testing.T) {
	t.Parallel()
	t.Run("success_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{}
		var logs bytes.Buffer
		runner := leaseContextRunner(leases)
		runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
		if _, err := runner.RunOnce(context.Background()); err != nil {
			t.Fatalf("RunOnce() error = %v, want nil", err)
		}
		if leases.releases != 1 {
			t.Fatalf("releases = %d, want 1", leases.releases)
		}
		if strings.Contains(logs.String(), cleanupReleaseWarnMsg) {
			t.Fatalf("release WARN logged after a successful release:\n%s", logs.String())
		}
	})
	t.Run("failure_without_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{releaseErr: errors.New("postgres release failed")}
		if _, err := leaseContextRunner(leases).RunOnce(context.Background()); err != nil {
			t.Fatalf("RunOnce() error = %v, want nil", err)
		}
		if leases.releases != 1 {
			t.Fatalf("releases = %d, want 1", leases.releases)
		}
	})
}
