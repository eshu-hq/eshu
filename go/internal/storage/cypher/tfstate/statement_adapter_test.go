// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate_test

import (
	"reflect"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/tfstate"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	terraformstate "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/terraform"
)

func TestTerraformStatePartsAdaptWithoutChangingStatements(t *testing.T) {
	t.Parallel()

	mat := canonical.CanonicalMaterialization{
		ScopeID:         "scope",
		GenerationID:    "generation",
		FirstGeneration: false,
		TerraformStateResources: []canonical.TerraformStateResourceRow{{
			UID:              "resource",
			Address:          "aws_instance.web",
			ResourceType:     "aws_instance",
			OwningRepoID:     "repo",
			OwnershipOutcome: canonical.TerraformStateOwnershipResolved,
		}},
	}
	parts := terraformstate.BuildTerraformStateStatements(mat, 0, 500)
	statements := tfstate.WrapParts(parts)
	if len(statements) != len(parts) {
		t.Fatalf("statement count = %d, part count = %d", len(statements), len(parts))
	}
	for i, part := range parts {
		wantOperation := sourcecypher.OperationCanonicalUpsert
		if part.IsRetract {
			wantOperation = sourcecypher.OperationCanonicalRetract
		}
		want := sourcecypher.Statement{
			Operation:  wantOperation,
			Cypher:     part.Cypher,
			Parameters: part.Parameters,
		}
		if !reflect.DeepEqual(statements[i], want) {
			t.Fatalf("statement[%d] = %#v, want %#v", i, statements[i], want)
		}
	}

	var matchesStateRetract bool
	for _, stmt := range statements {
		if stmt.Operation == sourcecypher.OperationCanonicalRetract &&
			stmt.Parameters[sourcecypher.StatementMetadataEntityLabelKey] == "MATCHES_STATE" {
			matchesStateRetract = true
		}
	}
	if !matchesStateRetract {
		t.Fatal("MATCHES_STATE relationship retract missing from adapted statements")
	}
}
