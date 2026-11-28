// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/query/workitem"
)

// collectorProbes drives the capabilities that answer from collector-owned fact
// reads: work-item evidence, the documentation evidence packet, packet
// freshness and findings aggregates, and the four code-flow reads.
//
// documentation_findings.list, documentation_facts.list and the two
// semantic_evidence.* lists stay waived: their statements select
// jsonb_build_object('fact_kind', fact_records.fact_kind, ...) or
// target_facts.payload with fact_kind as a function argument, which the
// classifier refuses even though the WHERE clause names the kind. The
// classifier belongs to another lane.
func collectorProbes() []probe {
	const workItem = "work_item.evidence.list"
	workItemRun := func(filter workitem.EvidenceFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			filter.Limit = 11
			_, _ = workitem.NewPostgresEvidenceStoreWithReadStore(recorder).ListWorkItemEvidence(ctx, filter)
		}
	}
	packet := func(filter querycontract.DocumentationEvidencePacketFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = query.NewContentReaderWithReadStore(recorder).DocumentationEvidencePacketWithFilter(ctx, filter)
		}
	}
	freshness := func(filter querycontract.DocumentationEvidencePacketFreshnessFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = query.NewContentReaderWithReadStore(recorder).DocumentationEvidencePacketFreshnessWithFilter(ctx, filter)
		}
	}
	docAggregates := func(filter query.DocumentationFindingAggregateFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			store := query.NewPostgresDocumentationFindingAggregateStoreWithReadStore(recorder)
			_, _ = store.CountDocumentationFindings(ctx, filter)
			_, _ = store.DocumentationFindingInventory(ctx, filter, query.DocumentationFindingInventoryByStatus, 10, 0)
		}
	}
	flow := func(kind codemodel.CodeFlowKind, filter codemodel.CodeFlowFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			filter.Kind, filter.RepoID, filter.Limit = kind, "repository:r", 11
			_, _ = codemodel.NewPostgresCodeFlowStoreWithReadStore(recorder).ListCodeFlow(ctx, filter)
		}
	}
	out := []probe{
		{workItem, "scope anchored", workItemRun(workitem.EvidenceFilter{ScopeID: "scope:a"})},
		{workItem, "all payload filters, granted", workItemRun(workitem.EvidenceFilter{
			ScopeID: "scope:a", ProjectKey: "P", WorkItemKey: "P-1", ProviderWorkItemID: "1", URLFingerprint: "fp",
			AfterFactID: "fact:1", AllowedRepositoryIDs: []string{"repository:r"},
		})},
		{"documentation_evidence_packet.read", "by finding", packet(querycontract.DocumentationEvidencePacketFilter{FindingID: "finding:f"})},
		{"documentation_evidence_packet.read", "by finding, granted", packet(querycontract.DocumentationEvidencePacketFilter{
			FindingID: "finding:f", AllowedRepositoryIDs: []string{"repository:r"}, AllowedScopeIDs: []string{"scope:a"},
		})},
		{"documentation_evidence_packet.freshness", "by packet", freshness(querycontract.DocumentationEvidencePacketFreshnessFilter{PacketID: "packet:p"})},
		{"documentation_evidence_packet.freshness", "by packet, saved version, granted", freshness(querycontract.DocumentationEvidencePacketFreshnessFilter{
			PacketID: "packet:p", SavedPacketVersion: "v1", AllowedRepositoryIDs: []string{"repository:r"}, AllowedScopeIDs: []string{"scope:a"},
		})},
		{"documentation_findings.aggregate", "scope anchored", docAggregates(query.DocumentationFindingAggregateFilter{ScopeID: "scope:a"})},
	}
	flows := map[string]codemodel.CodeFlowKind{
		"code_flow.cfg_summary":  codemodel.CodeFlowKindCFGSummary,
		"code_flow.pdg_summary":  codemodel.CodeFlowKindPDGSummary,
		"code_flow.reaching_def": codemodel.CodeFlowKindReachingDef,
		"code_flow.taint_path":   codemodel.CodeFlowKindTaintPath,
	}
	for capability, kind := range flows {
		out = append(out,
			probe{capability, "repository anchored", flow(kind, codemodel.CodeFlowFilter{})},
			probe{capability, "language, file, symbol and line filters", flow(kind, codemodel.CodeFlowFilter{
				Language: "go", FilePath: "a.go", Symbol: "F", Line: 3,
			})},
		)
	}
	return out
}
