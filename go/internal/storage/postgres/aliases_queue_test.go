// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

// Test-only aliases for the unexported queue SQL fragments and classifiers
// that moved to the queue leaf packages (Wave 1A-L3, #13538), under their
// historical root names. Sibling-lane root tests
// (work_queue_lifecycle_test.go, source_backpressure_*,
// eshu_search_document_supersede_*) reference these names until their lanes
// repoint at the leaf packages.
const (
	activateProjectorGenerationQuery      = projectorqueue.ActivateProjectorGenerationQuery
	updateProjectorScopeGenerationQuery   = projectorqueue.UpdateProjectorScopeGenerationQuery
	heldWorkItemsQuery                    = reducerqueue.HeldWorkItemsQuery
	terminalGenerationActiveWaitKeysQuery = reducerqueue.TerminalGenerationActiveWaitKeysQuery
	waitingSatisfiedQuery                 = reducerqueue.WaitingSatisfiedQuery
	claimProjectorWorkQuery               = projectorqueue.ClaimProjectorWorkQuery
	reducerConflictDomainPlatformGraph    = reducerqueue.ReducerConflictDomainPlatformGraph
)

var (
	reducerWorkItemID               = reducerqueue.ReducerWorkItemID
	reducerConflictDomainKey        = reducerqueue.ReducerConflictDomainKey
	reducerPlatformGraphConflictKey = reducerqueue.ReducerPlatformGraphConflictKey
)
