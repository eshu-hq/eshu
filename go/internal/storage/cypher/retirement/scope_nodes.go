// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"fmt"
	"sort"
	"strings"

	docgraph "github.com/eshu-hq/eshu/go/internal/contract/model/doc"
	workitemgraph "github.com/eshu-hq/eshu/go/internal/contract/model/workitem"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type retirementScopeOwnedNode struct {
	label, evidenceSource, variable, residue string
}

var retirementScopeOwnedNodes = []retirementScopeOwnedNode{
	{label: "DocumentationDocument", evidenceSource: docgraph.EvidenceSourceDocument, variable: "d", residue: "documentation_document_residue"},
	{label: "WorkItem", evidenceSource: workitemgraph.EvidenceSourceWorkItem, variable: "w", residue: "work_item_residue"},
}

func normalizeRetirementScopeIDs(scopeIDs []string) ([]string, error) {
	if len(scopeIDs) == 0 {
		return nil, fmt.Errorf("empty tombstone scope ids")
	}
	seen := make(map[string]struct{}, len(scopeIDs))
	out := make([]string, 0, len(scopeIDs))
	for _, raw := range scopeIDs {
		scopeID := strings.TrimSpace(raw)
		if scopeID == "" {
			return nil, fmt.Errorf("blank tombstone scope id")
		}
		if _, ok := seen[scopeID]; ok {
			continue
		}
		seen[scopeID] = struct{}{}
		out = append(out, scopeID)
	}
	sort.Strings(out)
	return out, nil
}

// BuildRetirementScopeNodeRetractStatements builds the G5s cascade: one
// scope-keyed DETACH DELETE per tombstone scope for every scope-owned label,
// in sorted scope order.
func BuildRetirementScopeNodeRetractStatements(scopeIDs []string) ([]sourcecypher.Statement, error) {
	scopes, err := normalizeRetirementScopeIDs(scopeIDs)
	if err != nil {
		return nil, fmt.Errorf("retirement scope node retract: %w", err)
	}
	statements := make([]sourcecypher.Statement, 0, len(scopes)*len(retirementScopeOwnedNodes))
	for _, scopeID := range scopes {
		for _, owned := range retirementScopeOwnedNodes {
			statements = append(statements, sourcecypher.Statement{
				Operation: sourcecypher.OperationCanonicalRetract,
				Cypher: fmt.Sprintf(`MATCH (%s:%s)
WHERE %s.scope_id = $scope_id AND %s.evidence_source = $evidence_source
DETACH DELETE %s`, owned.variable, owned.label, owned.variable, owned.variable, owned.variable),
				Parameters: map[string]any{
					"scope_id":        scopeID,
					"evidence_source": owned.evidenceSource,
				},
			})
		}
	}
	return statements, nil
}
