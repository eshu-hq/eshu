// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// deadlineRecordingLeaseManager records whether each claim ran under a
// deadline and how far away it was, and fails every release, so the
// release-failure warning can be asserted.
type deadlineRecordingLeaseManager struct {
	mu          sync.Mutex
	claimErr    error
	hasDeadline []bool
	untilLimit  []time.Duration
}

func (m *deadlineRecordingLeaseManager) ClaimPartitionLease(
	ctx context.Context, _ string, _, _ int, _ string, _ time.Duration,
) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	deadline, ok := ctx.Deadline()
	m.hasDeadline = append(m.hasDeadline, ok)
	m.untilLimit = append(m.untilLimit, time.Until(deadline))
	return false, m.claimErr
}

func (m *deadlineRecordingLeaseManager) ReleasePartitionLease(
	context.Context, string, int, int, string,
) error {
	return errLeaseReleaseUnavailable
}

var errLeaseReleaseUnavailable = errors.New("lease store unavailable")

// TestRepoDependencyLeaseClaimIsBounded pins the claim bound (#12508). The
// claim ignores the runner's cancellation so shutdown never abandons it
// mid-statement; the bound is then the only thing that stops a claim on a
// stalled database from holding shutdown open. The package docs promise
// shutdown waits at most the claim bound plus the release bound (10s + 10s).
func TestRepoDependencyLeaseClaimIsBounded(t *testing.T) {
	t.Parallel()

	if repoDependencyLeaseClaimTimeout != 10*time.Second || repoDependencyLeaseReleaseTimeout != 10*time.Second {
		t.Fatalf("claim bound = %s, release bound = %s; the documented shutdown bound is 10s + 10s",
			repoDependencyLeaseClaimTimeout, repoDependencyLeaseReleaseTimeout)
	}

	for _, tc := range []struct {
		name   string
		parent func() (context.Context, context.CancelFunc)
	}{
		{name: "parent without deadline", parent: func() (context.Context, context.CancelFunc) {
			return context.WithCancel(context.Background())
		}},
		{name: "parent deadline beyond the bound", parent: func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), time.Hour)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			runner := validRepoDependencyQuarantineRunner(t)
			leases := &deadlineRecordingLeaseManager{}
			runner.LeaseManager = leases
			ctx, cancel := tc.parent()
			defer cancel()

			if _, err := runner.claimPartitionLease(ctx); err != nil {
				t.Fatalf("claimPartitionLease() error = %v", err)
			}
			leases.mu.Lock()
			defer leases.mu.Unlock()
			if len(leases.hasDeadline) != 1 || !leases.hasDeadline[0] {
				t.Fatalf("claim deadlines = %v, want one bounded claim; an unbounded claim holds shutdown open on a stalled database", leases.hasDeadline)
			}
			if left := leases.untilLimit[0]; left <= 0 || left > repoDependencyLeaseClaimTimeout {
				t.Fatalf("claim deadline is %s away, want within the %s claim bound", left, repoDependencyLeaseClaimTimeout)
			}
		})
	}
}

// TestRepoDependencyLeaseReleaseFailureNamesTheClaimError pins the operator
// link between a failed claim and the release that follows it (#12508): the
// release warning carries the domain and partition fields the claim warning
// carries, and names the claim error that triggered it.
func TestRepoDependencyLeaseReleaseFailureNamesTheClaimError(t *testing.T) {
	t.Parallel()

	runner := validRepoDependencyQuarantineRunner(t)
	runner.LeaseManager = &deadlineRecordingLeaseManager{claimErr: errAmbiguousRepoDependencyClaim}
	var logs bytes.Buffer
	runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))

	if _, err := runner.processOnce(context.Background(), time.Now().UTC()); !errors.Is(err, errAmbiguousRepoDependencyClaim) {
		t.Fatalf("processOnce() error = %v, want the claim error", err)
	}
	release := findRepoDependencyLogRecord(t, logs.String(), "repo dependency partition lease release failed; the lease may stay held until its TTL")
	for _, key := range []string{"domain", "partition_id", "partition_count", "lease_owner"} {
		if _, ok := release[key]; !ok {
			t.Fatalf("release warning lacks %q, so it cannot be linked to the claim:\n%s", key, logs.String())
		}
	}
	if got := release["release_trigger"]; got != "claim_error" {
		t.Fatalf("release_trigger = %v, want claim_error", got)
	}
	if got, _ := release["claim_error"].(string); !strings.Contains(got, errAmbiguousRepoDependencyClaim.Error()) {
		t.Fatalf("claim_error = %q, want the claim error that triggered the release", got)
	}
	if got, _ := release["error"].(string); !strings.Contains(got, errLeaseReleaseUnavailable.Error()) {
		t.Fatalf("error = %q, want the release error", got)
	}
}

// TestRepoDependencyLeaseReleaseFailureAtCycleExitNamesNoClaimError is the
// pair: a release at the end of a cycle that claimed cleanly carries the same
// domain field but names no claim error.
func TestRepoDependencyLeaseReleaseFailureAtCycleExitNamesNoClaimError(t *testing.T) {
	t.Parallel()

	runner := validRepoDependencyQuarantineRunner(t)
	runner.LeaseManager = &deadlineRecordingLeaseManager{}
	var logs bytes.Buffer
	runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))

	runner.releasePartitionLease(context.Background(), nil)
	release := findRepoDependencyLogRecord(t, logs.String(), "repo dependency partition lease release failed; the lease may stay held until its TTL")
	if got := release["release_trigger"]; got != "cycle_exit" {
		t.Fatalf("release_trigger = %v, want cycle_exit", got)
	}
	if _, ok := release["claim_error"]; ok {
		t.Fatalf("release after a clean claim carries claim_error: %v", release)
	}
	if got := release["domain"]; got != "repo_dependency" {
		t.Fatalf("domain = %v, want repo_dependency", got)
	}
}

// findRepoDependencyLogRecord returns the one JSON log record whose msg is msg.
func findRepoDependencyLogRecord(t *testing.T, output, msg string) map[string]any {
	t.Helper()
	var found map[string]any
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if record["msg"] != msg {
			continue
		}
		if found != nil {
			t.Fatalf("more than one %q record:\n%s", msg, output)
		}
		found = record
	}
	if found == nil {
		t.Fatalf("no %q record:\n%s", msg, output)
	}
	return found
}
