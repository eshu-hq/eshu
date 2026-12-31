// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/advisory"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// WinnersReader exposes canonical advisory-group winner reads and active
// finding CVE discovery over Postgres without requiring the root FactStore.
type WinnersReader struct {
	database db.ExecQueryer
}

// NewWinnersReader binds a supply-chain winners reader over database.
func NewWinnersReader(database db.ExecQueryer) WinnersReader {
	return WinnersReader{database: database}
}

var (
	_ advisory.WinnersReader = WinnersReader{}
	_ advisory.WinnersReader = (*WinnersReader)(nil)
)

// QualifyingAdvisoryGroupWinners returns the qualifying canonical winners
// behind one advisory group through supply/winners.
func (r WinnersReader) QualifyingAdvisoryGroupWinners(ctx context.Context, groupID string) ([]advisory.WinnerRow, error) {
	return winners.QualifyingAdvisoryGroupWinners(ctx, r.database, groupID)
}

// AdvisoryGroupWinnersWatermark returns the winners maintainer's
// last-successful-rebuild timestamp through supply/winners.
func (r WinnersReader) AdvisoryGroupWinnersWatermark(ctx context.Context) (time.Time, error) {
	return winners.AdvisoryGroupWinnersWatermark(ctx, r.database)
}

// AdvisoryGroupWinnersFullSweepState returns the read-only snapshot of the
// bounded full winners resweep singleton through supply/winners.
func (r WinnersReader) AdvisoryGroupWinnersFullSweepState(ctx context.Context) (advisory.WinnersFullSweepState, error) {
	return winners.AdvisoryGroupWinnersFullSweepState(ctx, r.database)
}

// ListActiveFindingCVEIDs returns the distinct non-blank CVE ids on
// effectively visible canonical winners through supply/winners.
func (r WinnersReader) ListActiveFindingCVEIDs(ctx context.Context) ([]string, error) {
	return winners.ListActiveFindingCVEIDs(ctx, r.database)
}
