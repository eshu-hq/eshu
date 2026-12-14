// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"strings"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestRetirementPlanRetractsScopeOwnedDocumentAndWorkItemNodes pins the
// #12263 scope-retirement ruling. DocumentationDocument and WorkItem nodes
// carry one owning scope_id and evidence_source and no repository id.
// Repository retirement deletes the scope with no later generation, so the
// document writer's complete-generation sweep and the work item writer's
// fenced tombstone can never run for a retired scope. The reasons must cite
// the G5s scope-keyed retirement retract and its index instead, and must not
// claim the writer-owned mechanisms retract these nodes after retirement.
func TestRetirementPlanRetractsScopeOwnedDocumentAndWorkItemNodes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		domain  reducercontract.Domain
		class   RetireDomainClass
		cites   []string
		forbids []string
	}{
		{
			domain: reducercontract.DomainDocumentationMaterialization,
			class:  RetireDomainRetractByRepo,
			cites: []string{
				"DocumentationDocument", "G5s", "BuildRetirementScopeNodeRetractStatements",
				"documentation_document_scope_id", "DOCUMENTED_IN", "NodeSweepCypher",
			},
			forbids: []string{"swept per scope by the document writer"},
		},
		{
			domain: reducercontract.DomainWorkItemReadModel,
			class:  RetireDomainNotRepositoryScoped,
			cites: []string{
				"WorkItem", "G5s", "BuildRetirementScopeNodeRetractStatements",
				"work_item_scope_id", "jira:", "retirementScopesOfRepoSQL",
			},
			forbids: []string{"DETACH DELETEd only by its own fenced tombstone"},
		},
	} {
		entry, ok := RetirementDomainPlanFor(tc.domain)
		if !ok {
			t.Fatalf("RetirementDomainPlanFor missing %q", tc.domain)
		}
		if entry.Class != tc.class {
			t.Errorf("%s class = %q, want %q", tc.domain, entry.Class, tc.class)
		}
		for _, cite := range tc.cites {
			if !strings.Contains(entry.Reason, cite) {
				t.Errorf("%s reason %q does not cite %q", tc.domain, entry.Reason, cite)
			}
		}
		for _, forbid := range tc.forbids {
			if strings.Contains(entry.Reason, forbid) {
				t.Errorf("%s reason %q claims %q, which cannot run after retirement", tc.domain, entry.Reason, forbid)
			}
		}
	}
}
