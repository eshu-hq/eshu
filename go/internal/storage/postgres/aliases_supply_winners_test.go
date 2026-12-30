// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Test-only aliases binding historical root winners names to supply/winners
// for staying root unit tests and legacy-exempt live-Postgres proofs.

type (
	supplyChainImpactTx           = winners.SupplyChainImpactTx
	winnersCaptureTally           = winners.WinnersCaptureTally
	winnersChunkBounds            = winners.WinnersChunkBounds
	winnersKeyedChunkIdent        = winners.WinnersKeyedChunkIdent
	winnersStagingCollapseOutcome = winners.WinnersStagingCollapseOutcome
)

const (
	winnersFullUnlessCurrent             = winners.FullUnlessCurrent
	winnersFullUnlessNewer               = winners.FullUnlessNewer
	defaultWinnersChunkMaxDirtyRows      = winners.DefaultWinnersChunkMaxDirtyRows
	defaultWinnersStagingCollapseMaxRows = winners.DefaultWinnersStagingCollapseMaxRows
	winnersStagingCollapseWorkMem        = winners.WinnersStagingCollapseWorkMem
	winnersStagingExactCountCap          = winners.WinnersStagingExactCountCap
)

var (
	supplyChainImpactCanonicalKeyArgs        = pgshared.SupplyChainImpactCanonicalKeyArgs
	supplyChainImpactCanonicalKeyConcat      = pgshared.SupplyChainImpactCanonicalKeyConcat
	supplyChainImpactPriorityScoreExpr       = pgshared.SupplyChainImpactPriorityScoreExpr
	supplyChainImpactHasPayloadFindingIDExpr = pgshared.SupplyChainImpactHasPayloadFindingIDExpr
	supplyChainImpactSuppressionStateExpr    = pgshared.SupplyChainImpactSuppressionStateExpr
	admitWinnersDirtyWindow                  = winners.AdmitWinnersDirtyWindow
	buildWinnersKeyedChunk                   = winners.BuildWinnersKeyedChunk
	buildWinnersKeyedIdentsPhase             = winners.BuildWinnersKeyedIdentsPhase
	buildWinnersKeyedIdentsPhaseShard        = winners.BuildWinnersKeyedIdentsPhaseShard
	claimSupplyChainImpactWinnersResweep     = winners.ClaimSupplyChainImpactWinnersResweep
	collapseWinnersStaging                   = winners.CollapseWinnersStaging
	collapseWinnersStagingShardFact          = winners.CollapseWinnersStagingShardFact
	countWinnersStagingResidual              = winners.CountWinnersStagingResidual
	foldWinnersStagingRange                  = winners.FoldWinnersStagingRange
	horizonCandidate                         = winners.HorizonCandidate
	readWinnersShardResidual                 = winners.ReadWinnersShardResidual
	readWinnersStagingCollapseBound          = winners.ReadWinnersStagingCollapseBound
	scanWinnersInt64                         = winners.ScanWinnersInt64
	scanWinnersStagingRow                    = winners.ScanWinnersStagingRow
	scanWinnersStagingText                   = winners.ScanWinnersStagingText
	scanWinnersTime                          = winners.ScanWinnersTime
	selectWinnersRemainingMin                = winners.SelectWinnersRemainingMin
	settleWinnersKeyedDirtyLog               = winners.SettleWinnersKeyedDirtyLog
	stagingUnionRemaining                    = winners.StagingUnionRemaining
	stampWinnersWatermark                    = winners.StampWinnersWatermark
	supplyChainImpactWinnerConflictSet       = winners.SupplyChainImpactWinnerConflictSet
	supplyChainImpactWinnerDataColumns       = winners.SupplyChainImpactWinnerDataColumns
	supplyChainImpactWinnerRowExpr           = winners.SupplyChainImpactWinnerRowExpr
	supplyChainImpactWinnersContractHash     = winners.SupplyChainImpactWinnersContractHash
	winnersDetoastFactLateral                = winners.WinnersDetoastFactLateral
	winnersDetoastFields                     = winners.WinnersDetoastFields
	winnersKeyedTop1Statements               = winners.WinnersKeyedTop1Statements
	winnersWriteConflictClass                = winners.WinnersWriteConflictClass
)

func newSupplyChainImpactTxForTest(tx db.Transaction, instruments *telemetry.Instruments) *supplyChainImpactTx {
	return winners.NewSupplyChainImpactTx(fanout.ViewSupplyChainImpactTx(tx, instruments, nil, nil, 0, 0))
}

type conflictFakeResult struct{}

func (conflictFakeResult) LastInsertId() (int64, error) { return 0, nil }
func (conflictFakeResult) RowsAffected() (int64, error) { return 1, nil }

func conflictTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return inst, reader
}

func collectConflicts(t *testing.T, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	return rm
}
