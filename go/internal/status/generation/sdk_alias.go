// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import sdkgeneration "github.com/eshu-hq/eshu-sdk/runtimecontract/status/generation"

// LatestFailure aliases sdkgeneration.LatestFailure for core callers.
type LatestFailure = sdkgeneration.LatestFailure

// LifecycleFilter aliases sdkgeneration.LifecycleFilter for core callers.
type LifecycleFilter = sdkgeneration.LifecycleFilter

// LifecyclePage aliases sdkgeneration.LifecyclePage for core callers.
type LifecyclePage = sdkgeneration.LifecyclePage

// LifecycleRecord aliases sdkgeneration.LifecycleRecord for core callers.
type LifecycleRecord = sdkgeneration.LifecycleRecord

// PriorFailure aliases sdkgeneration.PriorFailure for core callers.
type PriorFailure = sdkgeneration.PriorFailure

// QueueStatus aliases sdkgeneration.QueueStatus for core callers.
type QueueStatus = sdkgeneration.QueueStatus

// TransitionJSON aliases sdkgeneration.TransitionJSON for core callers.
type TransitionJSON = sdkgeneration.TransitionJSON

// TransitionSnapshot aliases sdkgeneration.TransitionSnapshot for core callers.
type TransitionSnapshot = sdkgeneration.TransitionSnapshot

// Constants aliasing sdkgeneration for core callers.
const (
	DefaultLifecycleLimit = sdkgeneration.DefaultLifecycleLimit
	MaxLifecycleLimit     = sdkgeneration.MaxLifecycleLimit
	MaxLifecycleOffset    = sdkgeneration.MaxLifecycleOffset
)

// Variables and functions aliasing sdkgeneration for core callers.
var (
	CloneTransitions   = sdkgeneration.CloneTransitions
	LifecycleTimestamp = sdkgeneration.LifecycleTimestamp
	TransitionJSONFrom = sdkgeneration.TransitionJSONFrom
	TransitionsJSON    = sdkgeneration.TransitionsJSON
	TransitionsText    = sdkgeneration.TransitionsText
)
