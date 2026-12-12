// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

const evidenceReleaseWarnMsg = "failed to release collector evidence summary lease; the lease may stay held until its TTL"

// TestEvidenceReleaseLogsOnlyOnFailure pins that a successful release logs
// no WARN, a failed release logs exactly one WARN, and a failed release
// with no Logger does not panic (#12560). The WARN's fields are pinned by
// TestEvidenceReleaseWarnPinKeys.
func TestEvidenceReleaseLogsOnlyOnFailure(t *testing.T) {
	t.Parallel()
	releaseErr := errors.New("postgres release failed")
	t.Run("success_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{}
		var logs bytes.Buffer
		m := Maintainer{
			Rebuilder:    &fakeCollectorEvidenceRebuilder{},
			LeaseManager: leases,
			LeaseOwner:   "o-1",
			Logger:       slog.New(slog.NewJSONHandler(&logs, nil)),
		}
		if _, err := m.RunOnce(context.Background()); err != nil {
			t.Fatalf("RunOnce() error = %v, want nil", err)
		}
		if leases.releases != 1 {
			t.Fatalf("releases = %d, want 1", leases.releases)
		}
		if strings.Contains(logs.String(), evidenceReleaseWarnMsg) {
			t.Fatalf("release WARN logged after a successful release:\n%s", logs.String())
		}
	})
	t.Run("failure_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{releaseErr: releaseErr}
		var logs bytes.Buffer
		m := Maintainer{
			Rebuilder:    &fakeCollectorEvidenceRebuilder{},
			LeaseManager: leases,
			LeaseOwner:   "o-1",
			Logger:       slog.New(slog.NewJSONHandler(&logs, nil)),
		}
		if _, err := m.RunOnce(context.Background()); !errors.Is(err, releaseErr) {
			t.Fatalf("RunOnce() error = %v, want release error", err)
		}
		if leases.releases != 1 {
			t.Fatalf("releases = %d, want 1", leases.releases)
		}
		if got := strings.Count(logs.String(), evidenceReleaseWarnMsg); got != 1 {
			t.Fatalf("release WARN count = %d, want exactly 1:\n%s", got, logs.String())
		}
		if !strings.Contains(logs.String(), `"level":"WARN"`) || !strings.Contains(logs.String(), `"release_trigger":"cycle_exit"`) {
			t.Fatalf("release WARN missing WARN level or cycle_exit trigger:\n%s", logs.String())
		}
	})
	t.Run("failure_without_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{releaseErr: releaseErr}
		m := Maintainer{Rebuilder: &fakeCollectorEvidenceRebuilder{}, LeaseManager: leases, LeaseOwner: "o-1"}
		if _, err := m.RunOnce(context.Background()); !errors.Is(err, releaseErr) {
			t.Fatalf("RunOnce() error = %v, want release error", err)
		}
		if leases.releases != 1 {
			t.Fatalf("releases = %d, want 1", leases.releases)
		}
	})
}
