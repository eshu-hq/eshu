// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"sync"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The finding-fact write stop's armed check (#10880 PR-C2 k, #12921). The
// impact handler's entry gate reads the reject trigger on fact_records
// through this one process-wide watch and defers, non-counting, while it is
// not enabled. The former 30-second reducer poll that only kept the armed
// gauge warm on an idle reducer is deleted now that migration 358 makes the
// stop permanent; the gate still exports
// eshu_dp_supply_chain_impact_fact_write_stop_armed on every fresh Armed
// read.

var (
	factWriteStopOnce  sync.Once
	factWriteStopWatch *postgres.SupplyChainImpactFactWriteStopWatch
)

// factWriteStopWatchFor returns the process's one watch of the reject trigger, built on first use
// over the reducer's database. A reducer process has one database, so the gate wired into the
// handlers shares it.
func factWriteStopWatchFor(database db.ExecQueryer, instruments *telemetry.Instruments) *postgres.SupplyChainImpactFactWriteStopWatch {
	factWriteStopOnce.Do(func() {
		factWriteStopWatch = &postgres.SupplyChainImpactFactWriteStopWatch{DB: database, Instruments: instruments}
	})
	return factWriteStopWatch
}

// ResetFactWriteStopWatchForTest drops the process-global write-stop watch so
// tests can bind their own fake database. Callers must not run in parallel
// with other tests that build the reducer service.
func ResetFactWriteStopWatchForTest() {
	factWriteStopWatch = nil
	factWriteStopOnce = sync.Once{}
}
