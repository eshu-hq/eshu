// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachability

import intelcontract "github.com/eshu-hq/eshu/go/internal/contract/code/intel"

// CodeReachabilityProjectionInput aliases the Layer 0 contract definition.
type CodeReachabilityProjectionInput = intelcontract.CodeReachabilityProjectionInput

// CodeReachabilityProjectionStats aliases the Layer 0 contract definition.
type CodeReachabilityProjectionStats = intelcontract.CodeReachabilityProjectionStats

// CodeReachabilityRoot aliases the Layer 0 contract definition.
type CodeReachabilityRoot = intelcontract.CodeReachabilityRoot

// CodeReachabilityEdge aliases the Layer 0 contract definition.
type CodeReachabilityEdge = intelcontract.CodeReachabilityEdge

// CodeReachabilityRow aliases the Layer 0 contract definition.
type CodeReachabilityRow = intelcontract.CodeReachabilityRow

// RubyClassEntity aliases the Layer 0 contract definition.
type RubyClassEntity = intelcontract.RubyClassEntity

// CodeRootVerdictBasis aliases the Layer 0 contract definition.
type CodeRootVerdictBasis = intelcontract.CodeRootVerdictBasis

// CodeRootVerdictRow aliases the Layer 0 contract definition.
type CodeRootVerdictRow = intelcontract.CodeRootVerdictRow

// CodeRootVerdictStats aliases the Layer 0 contract definition.
type CodeRootVerdictStats = intelcontract.CodeRootVerdictStats

// RubyRailsRouteFacts aliases the Layer 0 contract definition.
type RubyRailsRouteFacts = intelcontract.RubyRailsRouteFacts

// Constants aliasing the Layer 0 definitions.
const (
	CodeReachabilityStateReachable        = intelcontract.CodeReachabilityStateReachable
	CodeReachabilityStateAmbiguous        = intelcontract.CodeReachabilityStateAmbiguous
	CodeReachabilityTruncationNoRoots     = intelcontract.CodeReachabilityTruncationNoRoots
	CodeReachabilityTruncationMaxVisited  = intelcontract.CodeReachabilityTruncationMaxVisited
	CodeReachabilityTruncationMaxDepth    = intelcontract.CodeReachabilityTruncationMaxDepth
	CodeRootKindRubyRailsControllerAction = intelcontract.CodeRootKindRubyRailsControllerAction
	CodeRootVerdictConfirmed              = intelcontract.CodeRootVerdictConfirmed
	CodeRootVerdictDowngraded             = intelcontract.CodeRootVerdictDowngraded
	ReasonRouteUnreachable                = intelcontract.ReasonRouteUnreachable
	RouteEvidenceNoData                   = intelcontract.RouteEvidenceNoData
	RouteEvidenceAmbiguous                = intelcontract.RouteEvidenceAmbiguous
	RouteEvidenceRouted                   = intelcontract.RouteEvidenceRouted
	RouteEvidenceUnrouted                 = intelcontract.RouteEvidenceUnrouted
)

// BuildCodeReachabilityRows aliases the Layer 0 builder.
var BuildCodeReachabilityRows = intelcontract.BuildCodeReachabilityRows

// BuildCodeReachabilityRowsWithStats aliases the Layer 0 builder.
var BuildCodeReachabilityRowsWithStats = intelcontract.BuildCodeReachabilityRowsWithStats

// Traversal bounds retained for the runner in this package; the Layer 0
// projection carries its own copies.
const (
	defaultCodeReachabilityMaxDepth   = 10
	defaultCodeReachabilityMaxVisited = 200000
)
