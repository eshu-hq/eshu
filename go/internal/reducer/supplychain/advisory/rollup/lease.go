// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

import (
	"context"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Lease claim and release bounds (#12560, mirroring the repo-dependency
// runner's #12508 fix): the claim and the release each run on a context
// that survives the tick's own cancellation, bounded at 10s, so a claim
// Postgres commits after shutdown cancels the client is learned about and
// released instead of stranding the rollup lease for its full TTL. A
// stalled database can delay shutdown by up to 20s (10s claim + 10s
// release). Since ReleasePartitionLease begins its transaction on the
// release context, its COMMIT is bounded by the same 10s. Heartbeat
// renewals keep their shorter per-call bound (min(TTL, 5s)) on the same
// shutdown-surviving shape.
const (
	advisoryRollupLeaseClaimTimeout   = 10 * time.Second
	advisoryRollupLeaseReleaseTimeout = 10 * time.Second
)

func (m Maintainer) leaseOwner() string {
	if m.LeaseOwner != "" {
		return m.LeaseOwner
	}
	return defaultLeaseOwner
}

func (m Maintainer) leaseTTL() time.Duration {
	if m.LeaseTTL > 0 {
		return m.LeaseTTL
	}
	return defaultLeaseTTL
}

// claimLease claims the rollup lease on a shutdown-surviving context
// bounded by advisoryRollupLeaseClaimTimeout.
func (m Maintainer) claimLease(ctx context.Context, owner string, ttl time.Duration) (bool, error) {
	claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), advisoryRollupLeaseClaimTimeout)
	defer cancel()
	return m.LeaseManager.ClaimPartitionLease(claimCtx, Domain, 0, 1, owner, ttl)
}

// releaseLease releases the rollup lease on a shutdown-surviving context
// bounded by advisoryRollupLeaseReleaseTimeout. claimErr is the claim
// error that triggered the release, or nil at tick exit.
func (m Maintainer) releaseLease(ctx context.Context, owner string, claimErr error) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), advisoryRollupLeaseReleaseTimeout)
	defer cancel()
	err := m.LeaseManager.ReleasePartitionLease(releaseCtx, Domain, 0, 1, owner)
	if err == nil || m.Logger == nil {
		return
	}
	attrs := []any{
		slog.String(telemetry.LogKeyPipelinePhase, telemetry.PhaseReduction),
		slog.String("domain", Domain),
		slog.Int("partition_id", 0),
		slog.Int("partition_count", 1),
		slog.String("lease_owner", owner),
		slog.Any("error", err),
	}
	if claimErr != nil {
		attrs = append(attrs,
			slog.String("release_trigger", "claim_error"),
			slog.String("claim_error", claimErr.Error()))
	} else {
		attrs = append(attrs, slog.String("release_trigger", "cycle_exit"))
	}
	m.Logger.Warn("failed to release advisory catalog rollup lease; the lease may stay held until its TTL", attrs...)
}
