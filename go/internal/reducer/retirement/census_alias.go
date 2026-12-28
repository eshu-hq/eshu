// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	retirementcontract "github.com/eshu-hq/eshu/go/internal/contract/retirement"
)

// RetireTableEntry aliases the Layer 0 contract definition.
type RetireTableEntry = retirementcontract.RetireTableEntry

// StandaloneDisposition aliases the Layer 0 contract definition.
type StandaloneDisposition = retirementcontract.StandaloneDisposition

// StandaloneTableEntry aliases the Layer 0 contract definition.
type StandaloneTableEntry = retirementcontract.StandaloneTableEntry

// RetireTableDispositions aliases the Layer 0 census table.
var RetireTableDispositions = retirementcontract.RetireTableDispositions

// Standalone disposition constants aliasing the Layer 0 definitions.
const (
	StandaloneDispositionCascade             = retirementcontract.StandaloneDispositionCascade
	StandaloneDispositionSidecarBeforeScope  = retirementcontract.StandaloneDispositionSidecarBeforeScope
	StandaloneDispositionExplicitBeforeScope = retirementcontract.StandaloneDispositionExplicitBeforeScope
	StandaloneDispositionExplicitAfterScope  = retirementcontract.StandaloneDispositionExplicitAfterScope
	StandaloneDispositionReaped              = retirementcontract.StandaloneDispositionReaped
	StandaloneDispositionKept                = retirementcontract.StandaloneDispositionKept
	StandaloneDispositionNotAKey             = retirementcontract.StandaloneDispositionNotAKey
	StandaloneDispositionRepoOnly            = retirementcontract.StandaloneDispositionRepoOnly
	StandaloneDispositionUnknown             = retirementcontract.StandaloneDispositionUnknown
)

// RetireTableDispositionFor aliases the Layer 0 lookup.
var RetireTableDispositionFor = retirementcontract.RetireTableDispositionFor

// StandaloneScopeTableDispositions aliases the Layer 0 derivation.
var StandaloneScopeTableDispositions = retirementcontract.StandaloneScopeTableDispositions

// StandaloneExplicitDeleteTables aliases the Layer 0 derivation.
var StandaloneExplicitDeleteTables = retirementcontract.StandaloneExplicitDeleteTables

// mapBaseDispositionToStandalone is retained for the census tests in this
// package; the Layer 0 derivation keeps its own copy.
func mapBaseDispositionToStandalone(base string) StandaloneDisposition {
	switch base {
	case "2d", "3", "3+count":
		return StandaloneDispositionCascade
	case "reaped":
		return StandaloneDispositionReaped
	case "kept":
		return StandaloneDispositionKept
	case "not_a_key":
		return StandaloneDispositionNotAKey
	default:
		return StandaloneDispositionUnknown
	}
}
