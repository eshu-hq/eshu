// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// The stale-generation sweep SQL fragments live in internal/pgshared (Wave
// 1A-L3, #13538) so the reducer queue package shares them without importing
// root. Root callers keep the historical unexported names through these
// aliases.
const (
	supersedeInactiveReducerExpiredHoldSQL      = pgshared.SupersedeInactiveReducerExpiredHoldSQL
	supersedeInactiveReducerSweepableStatusSQL  = pgshared.SupersedeInactiveReducerSweepableStatusSQL
	supersedeInactiveReducerLockedColumnsSQL    = pgshared.SupersedeInactiveReducerLockedColumnsSQL
	supersedeInactiveReducerCarrierArmSQL       = pgshared.SupersedeInactiveReducerCarrierArmSQL
	supersededCrossplaneNewestCarrierCTE        = pgshared.SupersededCrossplaneNewestCarrierCTE
	supersedeInactiveReducerUpdateRowFiltersSQL = pgshared.SupersedeInactiveReducerUpdateRowFiltersSQL
)
