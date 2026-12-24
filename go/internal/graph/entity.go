// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"

// EntityProps aliases sdkgraph.EntityProps for core callers.
type EntityProps = sdkgraph.EntityProps

// Variables and functions aliasing sdkgraph for core callers.
var (
	BuildEntityMergeStatement  = sdkgraph.BuildEntityMergeStatement
	MergeEntity                = sdkgraph.MergeEntity
	ValidateCypherLabel        = sdkgraph.ValidateCypherLabel
	ValidateCypherPropertyKeys = sdkgraph.ValidateCypherPropertyKeys
)
