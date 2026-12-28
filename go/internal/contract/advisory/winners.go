// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"context"
	"strings"
	"time"
)

// WinnerRow is one grouped advisory row the projection handler reconciles:
// the winning (repository, package, advisory) triple plus every member of
// the group it won. Members holds the full membership, including the
// winner itself.
type WinnerRow struct {
	RepositoryID string
	PackageID    string
	Ecosystem    string
	PURL         string
	CVEID        string
	AdvisoryID   string
	Members      []string
	// SubjectDigest is the winner's image subject digest, blank for a
	// repository-only finding (#12258).
	SubjectDigest string
	// WorkloadIDs are the workloads the winner's finding reached (#12258).
	WorkloadIDs []string
}

// EntityKeyPrefix prefixes the entity keys that name advisory groups. The
// projection handler derives group ids from these keys with
// GroupIDFromEntityKey; the graph writer never sees the prefixed form.
const EntityKeyPrefix = "advisory_group:"

// EntityKey returns the entity key naming groupID on a projection intent.
func EntityKey(groupID string) string {
	return EntityKeyPrefix + groupID
}

// GroupIDFromEntityKey strips EntityKeyPrefix from key and reports whether
// the prefix was present. The empty remainder is rejected: a bare prefix
// names no group.
func GroupIDFromEntityKey(key string) (string, bool) {
	if !strings.HasPrefix(key, EntityKeyPrefix) {
		return "", false
	}
	id := strings.TrimPrefix(key, EntityKeyPrefix)
	if strings.TrimSpace(id) == "" {
		return "", false
	}
	return id, true
}

// WinnersFullSweepState is the read-only snapshot of the bounded full
// winners resweep singleton (supply_chain_impact_winners_full_sweep,
// migration 371) consulted only when an advisory_group_projection intent
// defers behind a stale watermark (#12030).
type WinnersFullSweepState struct {
	Running             bool
	FullID              int64
	BatchesDone         int64
	UpdatedAt           time.Time
	LastFullCompletedAt time.Time
}

// WinnersReader is the Postgres winners port the handler reads through.
// cmd/reducer wires the storage/postgres canonical winners store.
type WinnersReader interface {
	// QualifyingAdvisoryGroupWinners returns the canonical winners that
	// currently qualify for one advisory group.
	QualifyingAdvisoryGroupWinners(ctx context.Context, groupID string) ([]WinnerRow, error)
	// AdvisoryGroupWinnersWatermark returns when the canonical winners the
	// reader serves were last rebuilt.
	AdvisoryGroupWinnersWatermark(ctx context.Context) (time.Time, error)
	// AdvisoryGroupWinnersFullSweepState returns the current bounded full
	// winners resweep singleton state without mutating the table. Called only
	// when the watermark is behind the intent bound (#12030).
	AdvisoryGroupWinnersFullSweepState(ctx context.Context) (WinnersFullSweepState, error)
}

// WinnersWatermarkNotReadyFailureClass classifies a projection deferred
// because the supply-chain impact canonical winners watermark has not yet
// passed the intent's enqueue time. It is enrolled in the reducer queue's
// non-counting retry classes: the wait is for the winners maintainer, not
// a defect in this intent, so it must not erode the retry budget.
const WinnersWatermarkNotReadyFailureClass = "advisory_group_winners_watermark_not_ready"

// WinnersWatermarkStaleFailureClass classifies the same wait after the
// post-claim deferral has exceeded the winners watermark max wait. It is
// deliberately not enrolled as non-counting: a watermark stuck that long
// past the first deferral means the maintainer is down, and the intent
// should burn its budget and dead-letter visibly rather than wait in
// silence.
const WinnersWatermarkStaleFailureClass = "advisory_group_winners_watermark_stale"

// PayloadKeyFirstUnderlyingDataAt is the intent payload key under which the
// enqueue pass stamps the advisory group's first underlying data time
// (RFC3339Nano) as provenance for the watermark stale bound; an origin
// with no underlying times stamps nothing and the handler falls back to
// the post-claim deferral clock.
const PayloadKeyFirstUnderlyingDataAt = "first_underlying_data_at"
