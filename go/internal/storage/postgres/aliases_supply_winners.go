// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"

// Compatibility aliases for the supply winners subpackage. Existing callers
// keep using the root package surface until a later repoint moves them to
// the subpackage import directly.
type (
	// SupplyChainImpactBeginner aliases winners.SupplyChainImpactBeginner.
	SupplyChainImpactBeginner = winners.SupplyChainImpactBeginner
	// SupplyChainImpactWinnersStore aliases winners.SupplyChainImpactWinnersStore.
	SupplyChainImpactWinnersStore = winners.SupplyChainImpactWinnersStore
	// PostgresSupplyChainImpactFencingTokenIssuer aliases winners.PostgresSupplyChainImpactFencingTokenIssuer.
	PostgresSupplyChainImpactFencingTokenIssuer = winners.PostgresSupplyChainImpactFencingTokenIssuer
)

// Compatibility constructor and function aliases for the supply winners leaf.
var (
	// NewSupplyChainImpactWinnersStore aliases winners.NewSupplyChainImpactWinnersStore.
	NewSupplyChainImpactWinnersStore = winners.NewSupplyChainImpactWinnersStore
	// SupplyChainImpactWinnersShardID aliases winners.SupplyChainImpactWinnersShardID.
	SupplyChainImpactWinnersShardID = winners.SupplyChainImpactWinnersShardID
)

// Compatibility constants for the supply winners leaf.
const (
	// SupplyChainImpactWinnersShardCount aliases winners.SupplyChainImpactWinnersShardCount.
	SupplyChainImpactWinnersShardCount = winners.SupplyChainImpactWinnersShardCount
	// SupplyChainImpactWinnersContractVersion aliases winners.SupplyChainImpactWinnersContractVersion.
	SupplyChainImpactWinnersContractVersion = winners.SupplyChainImpactWinnersContractVersion
	// WinnersFullSweepMaxCopies aliases winners.WinnersFullSweepMaxCopies.
	WinnersFullSweepMaxCopies = winners.WinnersFullSweepMaxCopies
	// WinnersFullSweepMinCopies aliases winners.WinnersFullSweepMinCopies.
	WinnersFullSweepMinCopies = winners.WinnersFullSweepMinCopies
	// WinnersFullSweepBatchTarget aliases winners.WinnersFullSweepBatchTarget.
	WinnersFullSweepBatchTarget = winners.WinnersFullSweepBatchTarget
	// WinnersPostCommitWakeTimeout aliases winners.WinnersPostCommitWakeTimeout.
	WinnersPostCommitWakeTimeout = winners.WinnersPostCommitWakeTimeout
)
