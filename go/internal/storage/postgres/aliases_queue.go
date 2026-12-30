// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

// Compatibility aliases for the projector and reducer queue stores moved to
// go/internal/storage/postgres/queue/projector and
// go/internal/storage/postgres/queue/reducer (Wave 1A-L3, #13538). Root
// sibling-lane tests that have not yet repointed at the leaf packages keep
// compiling against the historical root names; production callers already
// use the leaf packages directly.
type (
	// ProjectorQueue aliases projectorqueue.ProjectorQueue.
	ProjectorQueue = projectorqueue.ProjectorQueue
	// ReducerQueue aliases reducerqueue.ReducerQueue.
	ReducerQueue = reducerqueue.ReducerQueue
)

// Compatibility constructor aliases for the queue leaf packages.
var (
	// NewProjectorQueue aliases projectorqueue.NewProjectorQueue.
	NewProjectorQueue = projectorqueue.NewProjectorQueue
	// NewReducerQueue aliases reducerqueue.NewReducerQueue.
	NewReducerQueue = reducerqueue.NewReducerQueue
	// ErrProjectorClaimRejected aliases projectorqueue.ErrProjectorClaimRejected.
	ErrProjectorClaimRejected = projectorqueue.ErrProjectorClaimRejected
)
