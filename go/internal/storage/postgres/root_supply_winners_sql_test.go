// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// Test-only aliases binding historical root winners names to supply/winners
// for staying root unit tests and legacy-exempt live-Postgres proofs.

const (
	abortWinnersFullSweepSQL                            = winners.AbortWinnersFullSweepSQL
	addWinnersKeyedOperatorFactsSQL                     = winners.AddWinnersKeyedOperatorFactsSQL
	admitWinnersKeyedWindowShardSQL                     = winners.AdmitWinnersKeyedWindowShardSQL
	advisoryGroupWinnerPayloadSQL                       = winners.AdvisoryGroupWinnerPayloadSQL
	analyzeWinnersFullIdentsSQL                         = winners.AnalyzeWinnersFullIdentsSQL
	analyzeWinnersKeyedActiveFactsSQL                   = winners.AnalyzeWinnersKeyedActiveFactsSQL
	analyzeWinnersKeyedConsumedSQL                      = winners.AnalyzeWinnersKeyedConsumedSQL
	analyzeWinnersKeyedIdentsSQL                        = winners.AnalyzeWinnersKeyedIdentsSQL
	analyzeWinnersKeyedNarrowSQL                        = winners.AnalyzeWinnersKeyedNarrowSQL
	authorizeImpactPublicationQuery                     = winners.AuthorizeImpactPublicationQuery
	buildWinnersKeyedActiveFactsSQL                     = winners.BuildWinnersKeyedActiveFactsSQL
	buildWinnersKeyedTop1OpSQL                          = winners.BuildWinnersKeyedTop1OpSQL
	captureWinnersDirtyFactsSQL                         = winners.CaptureWinnersDirtyFactsSQL
	claimSupplyChainImpactWinnersEnrichmentCarryFullSQL = winners.ClaimSupplyChainImpactWinnersEnrichmentCarryFullSQL
	// ClaimSupplyChainImpactWinnersEnrichmentCarryFullSQLForTest exposes the
	// full enrichment-carry statement to package postgres_test live proofs.
	ClaimSupplyChainImpactWinnersEnrichmentCarryFullSQLForTest = winners.ClaimSupplyChainImpactWinnersEnrichmentCarryFullSQL
	claimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL       = winners.ClaimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL
	clearWinnersKeyedActiveFactsSQL                            = winners.ClearWinnersKeyedActiveFactsSQL
	clearWinnersKeyedIdentsSQL                                 = winners.ClearWinnersKeyedIdentsSQL
	clearWinnersKeyedNarrowSQL                                 = winners.ClearWinnersKeyedNarrowSQL
	collapseWinnersStagingFactSelectSQL                        = winners.CollapseWinnersStagingFactSelectSQL
	collapseWinnersStagingScopeSelectSQL                       = winners.CollapseWinnersStagingScopeSelectSQL
	countWinnersFirstIdentCopiesSQL                            = winners.CountWinnersFirstIdentCopiesSQL
	countWinnersKeyedIdentsSQL                                 = winners.CountWinnersKeyedIdentsSQL
	countWinnersKeyedRemainingSQL                              = winners.CountWinnersKeyedRemainingSQL
	countWinnersKeyedScannedCopiesSQL                          = winners.CountWinnersKeyedScannedCopiesSQL
	createWinnersKeyedActiveFactsNarrowSQL                     = winners.CreateWinnersKeyedActiveFactsNarrowSQL
	createWinnersKeyedBatchIdentsSQL                           = winners.CreateWinnersKeyedBatchIdentsSQL
	createWinnersKeyedChunkIdentsSQL                           = winners.CreateWinnersKeyedChunkIdentsSQL
	createWinnersKeyedConsumedSQL                              = winners.CreateWinnersKeyedConsumedSQL
	createWinnersKeyedIdentsSQL                                = winners.CreateWinnersKeyedIdentsSQL
	createWinnersKeyedNarrowSQL                                = winners.CreateWinnersKeyedNarrowSQL
	createWinnersKeyedTop1NarrowSQL                            = winners.CreateWinnersKeyedTop1NarrowSQL
	deleteWinnersKeyedDeferredScopeRowsSQL                     = winners.DeleteWinnersKeyedDeferredScopeRowsSQL
	dropWinnersFullChunkTempSQL                                = winners.DropWinnersFullChunkTempSQL
	indexWinnersKeyedConsumedSeqSQL                            = winners.IndexWinnersKeyedConsumedSeqSQL
	indexWinnersKeyedTop1ActiveSQL                             = winners.IndexWinnersKeyedTop1ActiveSQL
	indexWinnersKeyedTop1OpSQL                                 = winners.IndexWinnersKeyedTop1OpSQL
	insertWinnersKeyedIdentsPrefix                             = winners.InsertWinnersKeyedIdentsPrefix
	insertWinnersKeyedScopePairIdentsShardSQL                  = winners.InsertWinnersKeyedScopePairIdentsShardSQL
	pinWinnersFullReadCommittedSQL                             = winners.PinWinnersFullReadCommittedSQL
	publishImpactPublicationQuery                              = winners.PublishImpactPublicationQuery
	readWinnersStagingWorkMemSQL                               = winners.ReadWinnersStagingWorkMemSQL
	selectSupplyChainImpactWinnersContractSQL                  = winners.SelectSupplyChainImpactWinnersContractSQL
	selectSupplyChainImpactWinnersFullSweepStateSQL            = winners.SelectSupplyChainImpactWinnersFullSweepStateSQL
	selectWinnersFullChunkPageSQL                              = winners.SelectWinnersFullChunkPageSQL
	selectWinnersKeyedScopePairsSQL                            = winners.SelectWinnersKeyedScopePairsSQL
	selectWinnersKeyedTickClockSQL                             = winners.SelectWinnersKeyedTickClockSQL
	selectWinnersStagingCollapseBoundSQL                       = winners.SelectWinnersStagingCollapseBoundSQL
	selectWinnersStagingResidualSQL                            = winners.SelectWinnersStagingResidualSQL
	selectWinnersStagingShardFactBoundSQL                      = winners.SelectWinnersStagingShardFactBoundSQL
	selectWinnersWatermarkSQL                                  = winners.SelectWinnersWatermarkSQL
	stampSupplyChainImpactWinnersContractSQL                   = winners.StampSupplyChainImpactWinnersContractSQL
	stampWinnersFullWatermarkSQL                               = winners.StampWinnersFullWatermarkSQL
	stampWinnersShardWatermarkSQL                              = winners.StampWinnersShardWatermarkSQL
	supplyChainImpactPolicyPinsQuery                           = winners.SupplyChainImpactPolicyPinsQuery
	supplyChainImpactWinnerActiveFactsInnerSQL                 = winners.SupplyChainImpactWinnerActiveFactsInnerSQL
	supplyChainImpactWinnerActiveFactsSQL                      = winners.SupplyChainImpactWinnerActiveFactsSQL
	tryClaimSupplyChainImpactWinnersResweepSQL                 = winners.TryClaimSupplyChainImpactWinnersResweepSQL
	winnersKeyedActiveFactsTable                               = winners.WinnersKeyedActiveFactsTable
	winnersKeyedBatchIdentsTable                               = winners.WinnersKeyedBatchIdentsTable
	winnersKeyedIdentsTable                                    = winners.WinnersKeyedIdentsTable
	winnersKeyedNarrowTable                                    = winners.WinnersKeyedNarrowTable
	winnersKeyedScopePairIdentsSelectSQL                       = winners.WinnersKeyedScopePairIdentsSelectSQL
	winnersKeyedTop1NarrowTable                                = winners.WinnersKeyedTop1NarrowTable
	winnersStagingTable                                        = winners.WinnersStagingTable
	winnersSupportsTable                                       = winners.WinnersSupportsTable
)

var (
	buildWinnersKeyedNarrowSQL           = winners.BuildWinnersKeyedNarrowSQL
	buildWinnersKeyedScopeIdentsSQL      = winners.BuildWinnersKeyedScopeIdentsSQL
	insertWinnersKeyedTop1NarrowBatchSQL = winners.InsertWinnersKeyedTop1NarrowBatchSQL
	supplyChainImpactWinnerBodySQL       = winners.SupplyChainImpactWinnerBodySQL
	supplyChainImpactWinnerSelectSQL     = winners.SupplyChainImpactWinnerSelectSQL
	winnersKeyedSelectSQL                = winners.WinnersKeyedSelectSQL
	winnersKeyedStreamBodySQL            = winners.WinnersKeyedStreamBodySQL
	winnersKeyedTop1SelectSQL            = winners.WinnersKeyedTop1SelectSQL
)
