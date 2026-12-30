// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The finding-fact write stop's armed check (#10880 PR-C2 k, #12921). The
// impact handler's entry gate reads the reject trigger on fact_records
// through the watch wired into its fan-out and defers, non-counting, while
// it is not enabled. The former 30-second reducer poll that only kept the
// armed gauge warm on an idle reducer is deleted now that migration 358
// makes the stop permanent; the gate still exports
// eshu_dp_supply_chain_impact_fact_write_stop_armed on every fresh Armed
// read.
//
// factWriteStopWatchFor builds the watch for one service assembly, bound to
// that assembly's database. A reducer process assembles its service once,
// so per-assembly construction preserves the single-watch behavior without
// process-global state.
func factWriteStopWatchFor(database db.ExecQueryer, instruments *telemetry.Instruments) *supplyevidence.SupplyChainImpactFactWriteStopWatch {
	return &supplyevidence.SupplyChainImpactFactWriteStopWatch{DB: database, Instruments: instruments}
}
