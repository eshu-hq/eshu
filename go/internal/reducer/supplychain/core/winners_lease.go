// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"log/slog"
	"time"
)

// Lease claim and release bounds (#12560, mirroring the repo-dependency
// runner's #12508 fix): every winners lease claim (tick, sharded tick,
// audit claim and audit renewal) and release runs on a context that
// survives shutdown cancellation, bounded at 10s, so a claim Postgres
// commits after shutdown cancels the client is learned about and released
// instead of stranding the lease for its full TTL. A stalled database can
// delay shutdown by up to 20s (10s claim + 10s release). Since
// ReleasePartitionLease begins its transaction on the release context, its
// COMMIT is bounded by the same 10s.
const (
	winnersLeaseClaimTimeout   = 10 * time.Second
	winnersLeaseReleaseTimeout = 10 * time.Second
)

// claimWinnersLease claims or renews one winners shard lease on a
// shutdown-surviving context bounded by winnersLeaseClaimTimeout. Each
// claim helper names its domain constant at the ClaimPartitionLease call so
// the retirement lease-domain guard can classify it.
func (m SupplyChainImpactWinnersMaintainer) claimWinnersLease(
	ctx context.Context,
	partitionID, partitionCount int,
) (bool, error) {
	claimCtx, cancel := winnersLeaseClaimContext(ctx)
	defer cancel()
	return m.LeaseManager.ClaimPartitionLease(
		claimCtx, SupplyChainImpactWinnersDomain, partitionID, partitionCount, m.leaseOwner(), m.leaseTTL(),
	)
}

// claimWinnersAuditLease claims or renews the single winners audit lease on
// a shutdown-surviving context bounded by winnersLeaseClaimTimeout.
func (m SupplyChainImpactWinnersMaintainer) claimWinnersAuditLease(ctx context.Context) (bool, error) {
	claimCtx, cancel := winnersLeaseClaimContext(ctx)
	defer cancel()
	return m.LeaseManager.ClaimPartitionLease(
		claimCtx, SupplyChainImpactWinnersAuditDomain, 0, 1, m.leaseOwner(), m.leaseTTL(),
	)
}

// winnersLeaseClaimContext detaches the claim from caller cancellation so a
// shutdown cannot abandon a claim mid-commit, and bounds it instead.
func winnersLeaseClaimContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), winnersLeaseClaimTimeout)
}

// releaseWinnersLease releases one winners partition lease on a
// shutdown-surviving context bounded by winnersLeaseReleaseTimeout.
// claimErr is the claim error that triggered the release, or nil at tick
// exit; a failed release logs it so an operator can tie the two lines.
func (m SupplyChainImpactWinnersMaintainer) releaseWinnersLease(
	ctx context.Context,
	domain string,
	partitionID, partitionCount int,
	claimErr error,
) error {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), winnersLeaseReleaseTimeout)
	defer cancel()
	err := m.LeaseManager.ReleasePartitionLease(
		releaseCtx, domain, partitionID, partitionCount, m.leaseOwner(),
	)
	if err != nil && m.Logger != nil {
		attrs := []any{
			slog.String("domain", domain),
			slog.Int("partition_id", partitionID),
			slog.Int("partition_count", partitionCount),
			slog.String("lease_owner", m.leaseOwner()),
			"error", err,
		}
		if claimErr != nil {
			attrs = append(attrs,
				slog.String("release_trigger", "claim_error"),
				slog.String("claim_error", claimErr.Error()))
		} else {
			attrs = append(attrs, slog.String("release_trigger", "cycle_exit"))
		}
		m.Logger.WarnContext(releaseCtx, "failed to release supply chain impact winners lease; the lease may stay held until its TTL", attrs...)
	}
	return err
}
