// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Test-only aliases binding historical root winners names to supply/winners
// for staying root unit tests and legacy-exempt live-Postgres proofs.

type (
	supplyChainImpactTx = winners.SupplyChainImpactTx
)

var (
	supplyChainImpactCanonicalKeyArgs = pgshared.SupplyChainImpactCanonicalKeyArgs
	winnersKeyedTop1Statements        = winners.WinnersKeyedTop1Statements
)

func newSupplyChainImpactTxForTest(tx db.Transaction, instruments *telemetry.Instruments) *supplyChainImpactTx {
	return winners.NewSupplyChainImpactTx(fanout.ViewSupplyChainImpactTx(tx, instruments, nil, nil, 0, 0))
}

var collapseWinnersStaging = winners.CollapseWinnersStaging
