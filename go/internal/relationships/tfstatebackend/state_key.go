// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstatebackend

import tfbackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"

// StateKeyResolutionMode aliases tfstate/backend.StateKeyResolutionMode.
type StateKeyResolutionMode = tfbackend.StateKeyResolutionMode

// State-key resolution modes aliasing tfstate/backend.
const (
	StateKeyModeExactLocator      = tfbackend.StateKeyModeExactLocator
	StateKeyModeUniqueKeyFallback = tfbackend.StateKeyModeUniqueKeyFallback
)

// BackendStateKey aliases tfstate/backend.BackendStateKey.
type BackendStateKey = tfbackend.BackendStateKey

// StateKeyOwner aliases tfstate/backend.StateKeyOwner.
type StateKeyOwner = tfbackend.StateKeyOwner

// StateKeyRequest aliases tfstate/backend.StateKeyRequest.
type StateKeyRequest = tfbackend.StateKeyRequest

// StateKeyResolution aliases tfstate/backend.StateKeyResolution.
type StateKeyResolution = tfbackend.StateKeyResolution

// StateKeyBackendQuery aliases tfstate/backend.StateKeyBackendQuery.
type StateKeyBackendQuery = tfbackend.StateKeyBackendQuery

// MatchStateKeyOwners aliases tfstate/backend.MatchStateKeyOwners.
var MatchStateKeyOwners = tfbackend.MatchStateKeyOwners

var hasCompetingOwners = tfbackend.HasCompetingOwners
