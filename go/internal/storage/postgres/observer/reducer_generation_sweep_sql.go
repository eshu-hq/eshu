// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observer

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// The stale-generation sweep SQL fragments live in internal/pgshared (Wave
// 1A-L3, #13538) so the reducer queue package shares them without importing
// root. Root callers keep the historical unexported names through these
// aliases.
const (
	// SupersedeInactiveReducerExpiredHoldSQL is the shipped expired-hold sweep fragment.
	SupersedeInactiveReducerExpiredHoldSQL = pgshared.SupersedeInactiveReducerExpiredHoldSQL
	// SupersedeInactiveReducerSweepableStatusSQL is the shipped sweepable-status fragment.
	SupersedeInactiveReducerSweepableStatusSQL = pgshared.SupersedeInactiveReducerSweepableStatusSQL
	// SupersedeInactiveReducerLockedColumnsSQL is the shipped locked-columns fragment.
	SupersedeInactiveReducerLockedColumnsSQL = pgshared.SupersedeInactiveReducerLockedColumnsSQL
	// SupersedeInactiveReducerCarrierArmSQL is the shipped carrier-arm fragment.
	SupersedeInactiveReducerCarrierArmSQL = pgshared.SupersedeInactiveReducerCarrierArmSQL
	// SupersededCrossplaneNewestCarrierCTE is the shipped newest-carrier CTE.
	SupersededCrossplaneNewestCarrierCTE = pgshared.SupersededCrossplaneNewestCarrierCTE
	// SupersedeInactiveReducerUpdateRowFiltersSQL is the shipped update-row filter fragment.
	SupersedeInactiveReducerUpdateRowFiltersSQL = pgshared.SupersedeInactiveReducerUpdateRowFiltersSQL
)
