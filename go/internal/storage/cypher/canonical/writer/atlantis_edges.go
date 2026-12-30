// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"github.com/eshu-hq/eshu/go/internal/contract/canonical"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
)

// This file is a thin adapter over the canonical/node leaf: it owns the
// sourcecypher.Statement wrapping for the Atlantis governance edge family, while the leaf
// owns the Cypher templates, entity collection, Go resolution, and
// statement-free parts (node.AtlantisEdgeParts). The explicit append in
// buildStructuralEdgeStatements keeps calling atlantisEdgeStatements, so the
// family order (atlantis < flux < gitlab < helm) and the retract-before-upsert
// order are preserved exactly.

// wrapNodeEdgeParts maps canonical/node leaf parts onto executable
// Statements: retract parts become sourcecypher.OperationCanonicalRetract, upsert parts
// sourcecypher.OperationCanonicalUpsert, and the Drain flag passes through so the graph backend
// phase-group executor keeps running retracts as standalone autocommit
// statements. A nil or empty part slice yields nil, so families with no rows
// for this materialization still emit no statements.
func wrapNodeEdgeParts(parts []node.Part) []sourcecypher.Statement {
	if len(parts) == 0 {
		return nil
	}
	stmts := make([]sourcecypher.Statement, 0, len(parts))
	for _, part := range parts {
		operation := sourcecypher.OperationCanonicalUpsert
		if part.IsRetract {
			operation = sourcecypher.OperationCanonicalRetract
		}
		stmts = append(stmts, sourcecypher.Statement{
			Operation:  operation,
			Cypher:     part.Cypher,
			Parameters: part.Parameters,
		})
	}
	return stmts
}

// atlantisEdgeStatements wraps the canonical/node leaf's sourcecypher.Statement-free
// Atlantis parts into executable statements. Returns nil for non-Atlantis
// repos, mirroring the leaf.
func atlantisEdgeStatements(mat canonical.CanonicalMaterialization) []sourcecypher.Statement {
	return wrapNodeEdgeParts(node.AtlantisEdgeParts(mat))
}
