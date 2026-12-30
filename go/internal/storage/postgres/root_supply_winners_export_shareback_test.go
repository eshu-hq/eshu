// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// root_supply_winners_export_shareback_test.go holds copies of the winners
// proof export bindings that root-retained proofs still use after the
// winners proof exports moved to supply/winners; bindings resolve to
// the same leaf declarations.

var (
	CountWinnersFirstIdentCopiesSQLForTest  = winners.CountWinnersFirstIdentCopiesSQL
	CreateWinnersKeyedBatchIdentsSQLForTest = winners.CreateWinnersKeyedBatchIdentsSQL
	WinnersKeyedBatchIdentsTableForTest     = winners.WinnersKeyedBatchIdentsTable
	WinnerSelectFromSupportsSQLForTest      = winners.SupplyChainImpactWinnerSelectSQL
)

// WinnersTop1NarrowProbeSelectForTest exposes the TOP-1 narrow probe body.
func WinnersTop1NarrowProbeSelectForTest(identsTable string) string {
	return winners.WinnersTop1NarrowProbeSelect(identsTable)
}

var ActivationPointerMoveSQLForTest = projectorqueue.UpdateProjectorScopeGenerationQuery

// ProofSupportRowsUpsertSQL returns the supports upsert statement.
func ProofSupportRowsUpsertSQL() string { return fanout.UpsertSupplyChainImpactSupportRowsSQL }

func SetWinnersFullSweepBatchHookForTest(hook func(ctx context.Context, tx db.Transaction, budget int64) error) (restore func()) {
	previous := *winners.FullSweepBatchHook
	*winners.FullSweepBatchHook = hook
	return func() { *winners.FullSweepBatchHook = previous }
}
