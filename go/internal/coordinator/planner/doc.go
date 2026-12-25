// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package planner groups the coordinator planner packages that remain
// in tree after the workflow-coordinator service moved to the
// eshu-workflow satellite (#8875).
//
// This package is a documentation-only namespace. The surviving
// children are contract (the shared scheduler plan-key grammar) and
// component/extension (component-extension source-evidence planning).
// No in-tree service schedules them; scheduling and admission live in
// the satellite.
package planner
