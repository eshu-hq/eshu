// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"context"
	"time"
)

// ResolveFirstSeenOffer returns the instant a new stamp row stores: a valid
// offered instant (a replayed payload's own first-seen, never in the future)
// wins over now so replays keep their original stamp; anything else stamps
// the write time. Pure, so the clamp is unit-provable without a database.
func ResolveFirstSeenOffer(offered, now time.Time) time.Time {
	if !offered.IsZero() && !offered.After(now) {
		return offered.UTC()
	}
	return now.UTC()
}

// SupplyChainImpactFirstSeenStore claims durable first-seen stamps. The
// production write transaction implements it; a transaction without it (all
// current test fakes) writes findings without stamps, which the cohort
// classifier then excludes with the no-stamp reason.
type SupplyChainImpactFirstSeenStore interface {
	ClaimSupplyChainImpactFirstSeen(ctx context.Context, claims []SupplyChainImpactFirstSeenClaim, now time.Time) (map[string]FirstSeenStamp, error)
}

// SupplyChainImpactFirstSeenClaim offers one stable key for stamping.
// OfferedAt carries a pre-stamped payload's instant (cassette replay on a
// fresh database): a valid offer (non-zero, not after now) is stored as the
// stamp instead of now, so a replay keeps its original first-seen. The
// normal build path offers nothing and stamps now on first write.
type SupplyChainImpactFirstSeenClaim struct {
	StableKey     string
	PublishSource string
	OfferedAt     time.Time
	// FallbackKeys carries the prior alias stable keys of a canonicalized
	// CVE finding (#13212): on the first canonical claim the store inherits
	// the earliest durable alias stamp (instant and publish source
	// together) when it beats the offered instant and now. Fallbacks never
	// overwrite an existing canonical row and are empty for non-canonical
	// and cassette claims.
	FallbackKeys []string
}

// FirstSeenStamp is the resolved durable stamp for one stable fact key: the
// earliest write instant and the publish-source credit beside it.
type FirstSeenStamp struct {
	FirstSeenAt   time.Time
	PublishSource string
}
