// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package recovery owns Postgres replay of dead-letter and failed work
// items, collector-generation replay requests, scope refinalize, and the
// graph-projection phase-repair queue:
//
//   - [RecoveryStore] (via [NewRecoveryStore]) replays terminal work items
//     to pending, counts dead-letter backlog, and refinalizes scope
//     projections under the rebuild-reset fence.
//   - [GraphProjectionPhaseRepairQueueStore] (via
//     [NewGraphProjectionPhaseRepairQueueStore]) enqueues, lists, and
//     deletes due graph-projection phase repairs.
//
// This package is a storage leaf: it imports Postgres leaf helpers, rebuild
// reset, wake, contracts, and telemetry, and never imports the parent
// storage/postgres package.
package recovery
