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
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const retentionReleaseWarnMsg = "generation retention partition lease release failed; the lease may stay held until its TTL"

// TestRetentionReleaseLogsOnlyOnFailure pins that a successful release
// logs no WARN, a failed release logs exactly one WARN with the
// cycle_exit release fields, and a failed release with no Logger does
// not panic (#12560).
func TestRetentionReleaseLogsOnlyOnFailure(t *testing.T) {
	t.Parallel()
	releaseErr := errors.New("postgres release failed")
	acquireAndRelease := func(t *testing.T, runner *Runner) {
		t.Helper()
		_, acquired, release, err := runner.acquirePartitionLease(context.Background())
		require.NoError(t, err)
		require.True(t, acquired)
		release()
	}
	t.Run("success_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{}
		var logs bytes.Buffer
		runner := &Runner{
			LeaseManager: leases,
			Logger:       slog.New(slog.NewJSONHandler(&logs, nil)),
			Config:       Config{LeaseOwner: "o-1", LeaseTTL: time.Minute},
		}
		acquireAndRelease(t, runner)
		_, _, releases, _ := leases.snapshot()
		require.Equal(t, 1, releases)
		require.NotContains(t, logs.String(), retentionReleaseWarnMsg, "release WARN logged after a successful release")
	})
	t.Run("failure_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{releaseErr: releaseErr}
		var logs bytes.Buffer
		runner := &Runner{
			LeaseManager: leases,
			Logger:       slog.New(slog.NewJSONHandler(&logs, nil)),
			Config:       Config{LeaseOwner: "o-1", LeaseTTL: time.Minute},
		}
		acquireAndRelease(t, runner)
		_, _, releases, _ := leases.snapshot()
		require.Equal(t, 1, releases)
		require.Equal(t, 1, strings.Count(logs.String(), retentionReleaseWarnMsg), "want exactly one release WARN:\n%s", logs.String())
		var entry map[string]any
		for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
			if line == "" {
				continue
			}
			var rec map[string]any
			require.NoError(t, json.Unmarshal([]byte(line), &rec))
			if rec["msg"] == retentionReleaseWarnMsg {
				entry = rec
			}
		}
		require.NotNil(t, entry, "missing release WARN in logs:\n%s", logs.String())
		require.Equal(t, "WARN", entry["level"])
		require.Equal(t, generationRetentionLeaseDomain, entry["domain"])
		require.Equal(t, float64(generationRetentionLeasePartitionID), entry["partition_id"])
		require.Equal(t, float64(generationRetentionLeasePartitionCount), entry["partition_count"])
		require.Equal(t, "o-1", entry["lease_owner"])
		require.Equal(t, time.Minute.Seconds(), entry["lease_ttl_seconds"])
		errStr, _ := entry["error"].(string)
		require.Contains(t, errStr, releaseErr.Error())
		require.Equal(t, "cycle_exit", entry["release_trigger"])
		_, hasClaimErr := entry["claim_error"]
		require.False(t, hasClaimErr, "cycle_exit release WARN unexpectedly carries claim_error: %v", entry)
	})
	t.Run("failure_without_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{releaseErr: releaseErr}
		runner := &Runner{
			LeaseManager: leases,
			Config:       Config{LeaseOwner: "o-1", LeaseTTL: time.Minute},
		}
		acquireAndRelease(t, runner)
		_, _, releases, _ := leases.snapshot()
		require.Equal(t, 1, releases)
	})
}
