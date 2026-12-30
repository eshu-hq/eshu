// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"github.com/eshu-hq/eshu/go/internal/contract/canonical"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	terraformstate "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/terraform"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

// PhaseCanonicalTerraformState is the canonical writer phase name for Terraform state writes.
const PhaseCanonicalTerraformState = "terraform_state"

const (
	// CanonicalTerraformStateResourceUpsertCypher is the canonical TerraformStateResource upsert template.
	CanonicalTerraformStateResourceUpsertCypher = terraformstate.TerraformStateResourceUpsertCypher
	// CanonicalTerraformStateModuleUpsertCypher is the canonical TerraformStateModule upsert template.
	CanonicalTerraformStateModuleUpsertCypher = terraformstate.TerraformStateModuleUpsertCypher
	// CanonicalTerraformStateOutputUpsertCypher is the canonical TerraformStateOutput upsert template.
	CanonicalTerraformStateOutputUpsertCypher = terraformstate.TerraformStateOutputUpsertCypher
)

// ResourceAttributeRemoveCypherByType maps Terraform state resource type to its stale attribute removal query.
var ResourceAttributeRemoveCypherByType = terraformstate.ResourceAttributeRemoveCypherByType

// BuildStatements builds the canonical Terraform state upsert statements for mat.
func BuildStatements(mat canonical.CanonicalMaterialization, searchKey search.Dialect, batchSize int) []sourcecypher.Statement {
	return WrapParts(terraformstate.BuildTerraformStateStatements(mat, searchKey, batchSize))
}

// ResourceRows builds the TerraformStateResource row maps for mat.
func ResourceRows(mat canonical.CanonicalMaterialization) []map[string]any {
	return terraformstate.ResourceRows(mat)
}

// OwningRepoIDValue normalizes an optional owning repo ID for Cypher row maps.
func OwningRepoIDValue(repoID string) any {
	return terraformstate.OwningRepoIDValue(repoID)
}

// WrapParts converts canonical/terraform leaf parts into executable Cypher Statements.
func WrapParts(parts []terraformstate.Part) []sourcecypher.Statement {
	if len(parts) == 0 {
		return nil
	}
	statements := make([]sourcecypher.Statement, 0, len(parts))
	for _, part := range parts {
		operation := sourcecypher.OperationCanonicalUpsert
		if part.IsRetract {
			operation = sourcecypher.OperationCanonicalRetract
		}
		statements = append(statements, sourcecypher.Statement{
			Operation:  operation,
			Cypher:     part.Cypher,
			Parameters: part.Parameters,
		})
	}
	return statements
}
