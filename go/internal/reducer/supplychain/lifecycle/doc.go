// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package lifecycle evaluates Java runtime and framework end-of-life risk
// signals via go/internal/env/eol for supply-chain impact findings and owned
// repository/host inventory.
//
// Every EOL risk carries explicit product, vendor, status, cycle, eol_date,
// support_date, maintenance_status, and human-readable reason derived strictly
// from the embedded offline endoflife.date snapshot and curated catalog.
package lifecycle
