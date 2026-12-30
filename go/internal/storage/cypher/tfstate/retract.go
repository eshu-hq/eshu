// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"github.com/eshu-hq/eshu/go/internal/contract/canonical"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	terraformstate "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/terraform"
)

const (
	// TerraformStateResourceMigrationCypher is the legacy-label migration template.
	TerraformStateResourceMigrationCypher = terraformstate.TerraformStateResourceMigrationCypher
	// CanonicalTerraformStateResourceRetractCurrentLabelCypher is the current-label retract template.
	CanonicalTerraformStateResourceRetractCurrentLabelCypher = terraformstate.TerraformStateResourceRetractCurrentLabelCypher
	// CanonicalTerraformStateResourceRetractLegacyLabelCypher is the legacy-label retract template.
	CanonicalTerraformStateResourceRetractLegacyLabelCypher = terraformstate.TerraformStateResourceRetractLegacyLabelCypher
	// TerraformStateResourceStaleContentPropRemoveCypher is the stale content property removal template.
	TerraformStateResourceStaleContentPropRemoveCypher = terraformstate.TerraformStateResourceStaleContentPropRemoveCypher
)

// BuildStaleContentPropRemoveStatements builds stale content-property removal statements for mat.
func BuildStaleContentPropRemoveStatements(mat canonical.CanonicalMaterialization, batchSize int) []sourcecypher.Statement {
	return WrapParts(terraformstate.TerraformStateResourceStaleContentPropRemoveParts(mat, batchSize))
}

// BuildRetractStatements builds stale Terraform state resource retract statements for mat.
func BuildRetractStatements(mat canonical.CanonicalMaterialization) []sourcecypher.Statement {
	return WrapParts(terraformstate.TerraformStateResourceRetractParts(mat))
}
