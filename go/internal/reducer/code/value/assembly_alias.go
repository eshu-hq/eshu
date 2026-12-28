// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package value

import (
	"sort"

	"github.com/eshu-hq/eshu-sdk/parsercontract/analysis/summary"
	valuecontract "github.com/eshu-hq/eshu/go/internal/contract/code/value"
)

// ProgramInput aliases the Layer 0 contract definition.
type ProgramInput = valuecontract.ProgramInput

// CallEdge aliases the Layer 0 contract definition.
type CallEdge = valuecontract.CallEdge

// ProgramAssemblyStats aliases the Layer 0 contract definition.
type ProgramAssemblyStats = valuecontract.ProgramAssemblyStats

// BuildProgram aliases the Layer 0 assembly.
var BuildProgram = valuecontract.BuildProgram

// sortedFunctionIDs is retained for the fixpoint cache in this package; the
// Layer 0 assembly carries its own copy.
func sortedFunctionIDs(ids map[summary.FunctionID]struct{}) []summary.FunctionID {
	out := make([]summary.FunctionID, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
