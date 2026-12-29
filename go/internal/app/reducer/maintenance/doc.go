// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package maintenance wires the reducer's background maintenance loops,
// sweepers, backfill runners, advisory-lock pool helpers, generation retention
// and liveness runners, activation consumers, winners/rollup maintainers, and
// deferred standby-reader access gate.
//
// Callers in go/internal/app/reducer construct and start these runners when
// general maintenance or winners maintenance is enabled on the reducer lane.
package maintenance
