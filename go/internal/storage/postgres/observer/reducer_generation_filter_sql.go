// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observer

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// The active fact-work-item CTE family lives in pgshared
// (ActiveFactWorkItemsScopeStateCTE, ActiveFactWorkItemsScopeJoinWhere,
// ActiveFactWorkItemsCTE, ActiveFactWorkItemsPerRowCTE) so the status store
// leaf and the root observers compose byte-identical SQL; these root names
// bind those definitions for the existing root callers.
const (
	activeFactWorkItemsScopeStateCTE  = pgshared.ActiveFactWorkItemsScopeStateCTE
	activeFactWorkItemsScopeJoinWhere = pgshared.ActiveFactWorkItemsScopeJoinWhere
	activeFactWorkItemsFromWhere      = pgshared.ActiveFactWorkItemsFromWhere
	activeFactWorkItemsCTE            = pgshared.ActiveFactWorkItemsCTE
	activeFactWorkItemsPerRowCTE      = pgshared.ActiveFactWorkItemsPerRowCTE
)

// The stale-generation supersede SQL lives in internal/pgshared (Wave
// 1A-L3, #13538) so the reducer queue package shares it without importing
// root. Root callers keep the historical unexported names through these
// aliases.
// SupersedeInactiveReducerGenerationsPredicate is the shipped stale-generation predicate.
var SupersedeInactiveReducerGenerationsPredicate = pgshared.SupersedeInactiveReducerGenerationsPredicate

// SupersedeInactiveReducerGenerationsCTE is the shipped stale-generation CTE.
var SupersedeInactiveReducerGenerationsCTE = pgshared.SupersedeInactiveReducerGenerationsCTE

// The prior-failure fold constants live in internal/pgshared (Wave 1A-L3,
// #13538) so the projector queue and retirement stores share them without
// importing root. Root callers keep the historical names through these
// aliases.
const (
	// PriorFailureStaleSQL is the shipped prior-failure fold for the stale alias.
	PriorFailureStaleSQL = pgshared.PriorFailureStaleSQL

	// PriorFailureWorkSQL is the shipped prior-failure fold for a writer outside this package
	// that updates fact_work_items under the `work` alias and rewrites
	// failure_details, such as the admin operator note (#7388): it keeps the row's
	// current failure evidence under `prior_failure` instead of replacing it. It is
	// the same constant, so the fold keeps one definition.
	PriorFailureWorkSQL = pgshared.PriorFailureWorkSQL
)
