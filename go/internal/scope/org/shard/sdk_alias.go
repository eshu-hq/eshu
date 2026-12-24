// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shard

import sdkshard "github.com/eshu-hq/eshu-sdk/runtimecontract/scope/org/shard"

// Leaf aliases sdkshard.Leaf for core callers.
type Leaf = sdkshard.Leaf

// Constants aliasing sdkshard for core callers.
const (
	Marker                  = sdkshard.Marker
	MaxDepth                = sdkshard.MaxDepth
	MaxRepositories         = sdkshard.MaxRepositories
	MaxSuffixLength         = sdkshard.MaxSuffixLength
	RetirementFreshnessHint = sdkshard.RetirementFreshnessHint
	RetirementMarker        = sdkshard.RetirementMarker
)

// Variables and functions aliasing sdkshard for core callers.
var (
	For                        = sdkshard.For
	HasMarker                  = sdkshard.HasMarker
	IsRetirement               = sdkshard.IsRetirement
	NormalizeOrganization      = sdkshard.NormalizeOrganization
	NormalizeRepository        = sdkshard.NormalizeRepository
	ParseScopeID               = sdkshard.ParseScopeID
	Partition                  = sdkshard.Partition
	RetirementAcceptanceUnitID = sdkshard.RetirementAcceptanceUnitID
	ScopeID                    = sdkshard.ScopeID
)
