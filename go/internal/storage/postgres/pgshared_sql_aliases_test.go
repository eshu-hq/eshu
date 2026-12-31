// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"
)

// Remaining root tests compose the same pgshared SQL fragments the observer
// leaf binds. These names keep those tests compiling without importing observer
// internals.
const (
	activeFactWorkItemsScopeStateCTE  = pgshared.ActiveFactWorkItemsScopeStateCTE
	activeFactWorkItemsScopeJoinWhere = pgshared.ActiveFactWorkItemsScopeJoinWhere
	activeFactWorkItemsFromWhere      = pgshared.ActiveFactWorkItemsFromWhere
	activeFactWorkItemsCTE            = pgshared.ActiveFactWorkItemsCTE
	activeFactWorkItemsPerRowCTE      = pgshared.ActiveFactWorkItemsPerRowCTE

	supersedeInactiveReducerExpiredHoldSQL      = pgshared.SupersedeInactiveReducerExpiredHoldSQL
	supersedeInactiveReducerSweepableStatusSQL  = pgshared.SupersedeInactiveReducerSweepableStatusSQL
	supersedeInactiveReducerLockedColumnsSQL    = pgshared.SupersedeInactiveReducerLockedColumnsSQL
	supersedeInactiveReducerCarrierArmSQL       = pgshared.SupersedeInactiveReducerCarrierArmSQL
	supersededCrossplaneNewestCarrierCTE        = pgshared.SupersededCrossplaneNewestCarrierCTE
	supersedeInactiveReducerUpdateRowFiltersSQL = pgshared.SupersedeInactiveReducerUpdateRowFiltersSQL

	priorFailureStaleSQL = pgshared.PriorFailureStaleSQL
	priorFailureWorkSQL  = pgshared.PriorFailureWorkSQL

	semanticQueueDepthQuery     = observer.SemanticQueueDepthQuery
	semanticQueueOldestAgeQuery = observer.SemanticQueueOldestAgeQuery
)

var (
	supersedeInactiveReducerGenerationsPredicate = pgshared.SupersedeInactiveReducerGenerationsPredicate
	supersedeInactiveReducerGenerationsCTE       = pgshared.SupersedeInactiveReducerGenerationsCTE
)
