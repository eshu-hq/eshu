// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/winners"
)

const winnersReleaseWarnMsg = "failed to release supply chain impact winners lease; the lease may stay held until its TTL"

// TestWinnersReleaseLogsOnlyOnFailure pins that a successful release logs
// no WARN, a failed release logs exactly one WARN, and a failed release
// with no Logger does not panic (#12560). The WARN's fields are pinned by
// TestWinnersReleaseWarnPinKeys.
func TestWinnersReleaseLogsOnlyOnFailure(t *testing.T) {
	t.Parallel()
	releaseErr := errors.New("postgres release failed")
	newMaintainer := func(leases *leaseContextManager, logs *bytes.Buffer) winners.SupplyChainImpactWinnersMaintainer {
		m := winners.SupplyChainImpactWinnersMaintainer{
			Rebuilder:    &fakeWinnersRebuilder{},
			LeaseManager: leases,
			LeaseOwner:   "o-1",
		}
		if logs != nil {
			m.Logger = slog.New(slog.NewJSONHandler(logs, nil))
		}
		return m
	}
	t.Run("success_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{}
		var logs bytes.Buffer
		m := newMaintainer(leases, &logs)
		if _, err := m.RunShardedKeyedTick(context.Background(), &shardedMaintainerFakeRebuilder{}, 1, 2); err != nil {
			t.Fatalf("runShardedKeyedTick() error = %v, want nil", err)
		}
		if leases.releases != 1 {
			t.Fatalf("releases = %d, want 1", leases.releases)
		}
		if strings.Contains(logs.String(), winnersReleaseWarnMsg) {
			t.Fatalf("release WARN logged after a successful release:\n%s", logs.String())
		}
	})
	t.Run("failure_with_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{releaseErr: releaseErr}
		var logs bytes.Buffer
		m := newMaintainer(leases, &logs)
		if _, err := m.RunShardedKeyedTick(context.Background(), &shardedMaintainerFakeRebuilder{}, 1, 2); !errors.Is(err, releaseErr) {
			t.Fatalf("runShardedKeyedTick() error = %v, want release error", err)
		}
		if leases.releases != 1 {
			t.Fatalf("releases = %d, want 1", leases.releases)
		}
		if got := strings.Count(logs.String(), winnersReleaseWarnMsg); got != 1 {
			t.Fatalf("release WARN count = %d, want exactly 1:\n%s", got, logs.String())
		}
		if !strings.Contains(logs.String(), `"level":"WARN"`) || !strings.Contains(logs.String(), `"release_trigger":"cycle_exit"`) {
			t.Fatalf("release WARN missing WARN level or cycle_exit trigger:\n%s", logs.String())
		}
	})
	t.Run("failure_without_logger", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextManager{releaseErr: releaseErr}
		m := newMaintainer(leases, nil)
		if _, err := m.RunShardedKeyedTick(context.Background(), &shardedMaintainerFakeRebuilder{}, 1, 2); !errors.Is(err, releaseErr) {
			t.Fatalf("runShardedKeyedTick() error = %v, want release error", err)
		}
		if leases.releases != 1 {
			t.Fatalf("releases = %d, want 1", leases.releases)
		}
	})
}
