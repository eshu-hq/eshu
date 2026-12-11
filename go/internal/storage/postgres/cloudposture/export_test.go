// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

// Shipped exposure-reconcile SQL, exported to the external live-plan tests so
// their EXPLAIN runs the production text rather than a hand-copied query.
const (
	SelectPostureExposureKeysSQLForTest = selectPostureExposureKeysSQL
	UpdatePostureExposureSQLForTest     = updatePostureExposureSQL
)
