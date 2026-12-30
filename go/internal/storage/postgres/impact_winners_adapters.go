// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/advisory"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

var (
	_ advisory.WinnersReader = FactStore{}
	_ advisory.WinnersReader = (*FactStore)(nil)
)

// QualifyingAdvisoryGroupWinners returns the qualifying canonical winners
// behind one advisory group through the winners leaf.
func (s FactStore) QualifyingAdvisoryGroupWinners(ctx context.Context, groupID string) ([]advisory.WinnerRow, error) {
	return winners.QualifyingAdvisoryGroupWinners(ctx, s.database, groupID)
}

// AdvisoryGroupWinnersWatermark returns the winners maintainer's
// last-successful-rebuild timestamp through the winners leaf.
func (s FactStore) AdvisoryGroupWinnersWatermark(ctx context.Context) (time.Time, error) {
	return winners.AdvisoryGroupWinnersWatermark(ctx, s.database)
}

// AdvisoryGroupWinnersFullSweepState returns the read-only snapshot of the
// bounded full winners resweep singleton through the winners leaf.
func (s FactStore) AdvisoryGroupWinnersFullSweepState(ctx context.Context) (advisory.WinnersFullSweepState, error) {
	return winners.AdvisoryGroupWinnersFullSweepState(ctx, s.database)
}

// ListActiveFindingCVEIDs returns the distinct non-blank CVE ids on
// effectively visible canonical winners through the winners leaf.
func (s FactStore) ListActiveFindingCVEIDs(ctx context.Context) ([]string, error) {
	return winners.ListActiveFindingCVEIDs(ctx, s.database)
}
