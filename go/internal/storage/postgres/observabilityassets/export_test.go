// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassets

// ScopeProbeSQLForTest exposes the shipped #12436 probe statement so the
// external live plan test EXPLAINs the exact production query instead of a
// hand-copied string that could drift.
const ScopeProbeSQLForTest = scopeProbeSQL
