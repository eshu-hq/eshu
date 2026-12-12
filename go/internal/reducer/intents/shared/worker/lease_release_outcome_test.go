// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package worker

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const workerReleaseWarnMsg = "shared projection partition lease release failed; the lease may stay held until its TTL"

// TestWorkerReleaseLogsOnlyOnFailure pins that a successful release logs no
// WARN and that a failed release with no Logger does not panic (#12560).
func TestWorkerReleaseLogsOnlyOnFailure(t *testing.T) {
	t.Parallel()
	t.Run("success_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextRecorder{}
		var logs bytes.Buffer
		cfg := leaseContextConfig(time.Minute)
		cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
		if _, err := processLeaseContextPartition(context.Background(), leases, &fakeSharedIntentReader{}, cfg); err != nil {
			t.Fatalf("ProcessPartitionOnce() error = %v, want nil", err)
		}
		if _, _, _, releases, _, _ := leases.snapshot(); releases != 1 {
			t.Fatalf("releases = %d, want 1", releases)
		}
		if strings.Contains(logs.String(), workerReleaseWarnMsg) {
			t.Fatalf("release WARN logged after a successful release:\n%s", logs.String())
		}
	})
	t.Run("failure_without_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextRecorder{releaseErr: errors.New("postgres release failed")}
		cfg := leaseContextConfig(time.Minute)
		if _, err := processLeaseContextPartition(context.Background(), leases, &fakeSharedIntentReader{}, cfg); err != nil {
			t.Fatalf("ProcessPartitionOnce() error = %v, want nil", err)
		}
		if _, _, _, releases, _, _ := leases.snapshot(); releases != 1 {
			t.Fatalf("releases = %d, want 1", releases)
		}
	})
}
