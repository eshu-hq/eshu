// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package winners maintains the materialized supply-chain impact winners read
// model and evaluates enrichment carry and latency budgets.
//
// SupplyChainImpactWinnersMaintainer reconciles the active highest-priority
// finding per canonical winners key across scopes. Each tick consults the
// persisted winners contract version: a missing or lower stored version drives
// one leased full resweep, an equal version drives keyed ticks over dirty keys
// and budgeted scope marks, and a higher version stands the worker down so
// rolling upgrades never regress schema state. Lease claim and release calls
// run on bounded shutdown-surviving contexts so an interrupted worker always
// attempts owner-scoped lease release before exiting.
package winners
