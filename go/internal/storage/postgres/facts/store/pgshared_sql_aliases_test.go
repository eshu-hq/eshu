// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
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
)
