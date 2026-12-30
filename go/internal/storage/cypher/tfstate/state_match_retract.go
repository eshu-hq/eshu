// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"github.com/eshu-hq/eshu/go/internal/contract/canonical"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	terraformstate "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/terraform"
)

// BuildMatchesConfigEdgeRetractStatements builds MATCHES_STATE edge retract statements for mat.
func BuildMatchesConfigEdgeRetractStatements(mat canonical.CanonicalMaterialization, batchSize int) []sourcecypher.Statement {
	return WrapParts(terraformstate.TerraformStateMatchesConfigEdgeRetractParts(mat, batchSize))
}

// BuildTracksStateEdgeRetractStatements builds TRACKS_STATE edge retract statements for mat.
func BuildTracksStateEdgeRetractStatements(mat canonical.CanonicalMaterialization, batchSize int) []sourcecypher.Statement {
	return WrapParts(terraformstate.TerraformStateTracksStateEdgeRetractParts(mat, batchSize))
}
