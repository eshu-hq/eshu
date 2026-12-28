// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"fmt"
	"sort"
	"strings"

	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	workitemgraph "github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
)

// fileAndDirectoryRetractLabels are the structural graph node labels the retract
// phase tombstones outside the per-domain entity-label sets: File (via
// node.RetractFilesCypher / node.RetractRemovedFilesCypher and the
// delta node.RetractDeltaDeletedFilesCypher) and Directory (via the delta
// node.RetractDeltaEmptyDirectoriesCypher — the #4186 directory-tombstone
// class itself). They are retracted by dedicated statements in
// buildRetractStatements/buildDeltaRetractStatements rather than the entity-label
// scan, so they must be added explicitly or the delta denominator would omit the
// exact node types #4186 is about.
var fileAndDirectoryRetractLabels = []string{"Directory", "File"}

// terraformStateRetractLabels are the tfstate canonical writer's own
// dedicated-statement retract labels (#5443:
// terraformStateResourceRetractStatements in
// tfstate_canonical_writer_retract.go), outside the per-domain entity-label
// sets for the same reason fileAndDirectoryRetractLabels is: they are
// retracted by standalone generation-gated DETACH DELETE statements scoped
// by scope_id, not the repo_id-scoped generic entity-label scan.
var terraformStateRetractLabels = []string{"TerraformStateResource"}

// dnsRecordRetractLabels are the cloud DNS writer's dedicated-statement retract
// labels (#12224), retracted scoped to scope_id and evidence_source rather than
// the repo_id-scoped generic entity-label scan.
var dnsRecordRetractLabels = []string{"DNSRecord"}

// toxicCombinationRetractLabels are the Phase 3 toxic-combination detector's
// dedicated-statement retract labels (#12306), retracted scoped to scope_id and
// evidence_source via DETACH DELETE.
var toxicCombinationRetractLabels = []string{"ToxicCombinationFinding"}

// cloudSecurityFindingRetractLabels are the normalized cloud security finding
// materializer's dedicated-statement retract labels (#12405), retracted scoped
// to scope_id, source_service, and evidence_source via DETACH DELETE.
var cloudSecurityFindingRetractLabels = []string{"CloudSecurityFinding"}

// workItemDocumentRetractLabels are the #12263 work item and documentation
// document writers' dedicated-statement retract labels: each node is DETACH
// DELETEd by its own fenced tombstone statement, and a complete
// documentation generation sweeps its scope's DocumentationDocument nodes
// scoped to scope_id and evidence_source.
var workItemDocumentRetractLabels = []string{"DocumentationDocument", "WorkItem"}

// kubernetesTopologyRetractLabels are the live Kubernetes topology writer's
// dedicated-statement retract labels (#12231), swept per label scoped to
// cluster_id, evidence_source, and generation_id on a complete snapshot. The
// kubernetes/topology leaf pins this list against its own NodeLabels.
var kubernetesTopologyRetractLabels = []string{
	"KubernetesCrossplaneResource", "KubernetesExternalSecret", "KubernetesGatewayRoute", "KubernetesGitOpsApplication", "KubernetesIngress",
	"KubernetesNode", "KubernetesPVC", "KubernetesSecret", "KubernetesService",
}

// RetractableNodeEntityLabels returns the sorted, de-duplicated set of graph node
// labels the canonical retract phase can tombstone: the per-domain entity-label
// sets the retract phase scans, plus the structural File and Directory labels the
// dedicated file/directory retract statements remove, plus the tfstate writer's
// own dedicated-statement labels.
//
// It is the lockstep source of truth for replay depth coverage (epic #4172,
// C-13 issue #4366): the replay-coverage gate requires a delta/tombstone replay
// scenario for every retractable node type, and a lockstep test keeps
// specs/replay-depth-requirements.v1.yaml byte-equal to this set. Adding a label
// to a retract set therefore makes the gate demand a new delta scenario for it
// (the #4186 directory-tombstone class), instead of the gap going unseen.
func RetractableNodeEntityLabels() []string {
	labels := node.RetractEntityLabels()
	labels = append(labels, fileAndDirectoryRetractLabels...)
	labels = append(labels, terraformStateRetractLabels...)
	labels = append(labels, dnsRecordRetractLabels...)
	labels = append(labels, toxicCombinationRetractLabels...)
	labels = append(labels, cloudSecurityFindingRetractLabels...)
	labels = append(labels, kubernetesTopologyRetractLabels...)
	labels = append(labels, workItemDocumentRetractLabels...)
	sort.Strings(labels)
	return labels
}

// retirementScopeOwnedNode is one #12263 node label whose writer stamps the
// owning ingestion scope id and its own evidence_source but no repository
// id, the Cypher variable its statement binds, and the name of its 2z census
// arm (BuildRetirementResidueCensus counts the same predicate, so the G5s
// cascade and the census cannot drift apart).
type retirementScopeOwnedNode struct {
	label, evidenceSource, variable, residue string
}

// retirementScopeOwnedNodes are the scope-owned labels the G5s cascade
// deletes per tombstone scope; their set equals workItemDocumentRetractLabels.
// Each statement seeks the label's scope_id index (documentation_document_scope_id,
// work_item_scope_id), and each filters on the owning writer's
// evidence_source (writer/document and writer/workitem stamp these
// constants), so no other writer's node under the scope is touched.
var retirementScopeOwnedNodes = []retirementScopeOwnedNode{
	{label: "DocumentationDocument", evidenceSource: docgraph.EvidenceSourceDocument, variable: "d", residue: "documentation_document_residue"},
	{label: "WorkItem", evidenceSource: workitemgraph.EvidenceSourceWorkItem, variable: "w", residue: "work_item_residue"},
}

// normalizeRetirementScopeIDs trims, de-duplicates, and sorts the tombstone
// scope ids. It fails closed on an empty list or a blank entry: an empty
// scope_id equality would match every node a writer stamped with an empty
// scope, which no tombstone owns.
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
// in sorted scope order. DocumentationDocument and WorkItem nodes carry one
// owning scope_id and no repository id, and are otherwise removed only by
// their writer's fenced tombstone (writer/workitem NodeDeleteCypher) or a
// complete-generation sweep (writer/document NodeSweepCypher). Repository
// retirement deletes the scope with no later generation, so neither can run
// again; without G5s an orphan DocumentationDocument keeps its source_url and
// blocks the exactly-one-holder AlertRule DOCUMENTED_IN bridge for a live
// document with the same URL. DETACH DELETE takes the DOCUMENTED_IN,
// LINKED_TO_REPO, CHILD_OF, BLOCKS, RELATES_TO, and TRACKED_BY edges with the
// node. Each statement is bounded to one scope and one label, and every
// conjunct names a bound parameter, so it stays inside the group-replay
// classifier and the runner's cursor owns the retry.
//
// WorkItem scopes are Jira site scopes whose partition_key is "jira:..."
// (extensionhost commit admission and the jira planner fairness key), so
// they never match retirementScopesOfRepoSQL and the WorkItem statement is a
// no-op on real tombstones. It is kept so the cascade and the census name
// every scope-owned label.
func BuildRetirementScopeNodeRetractStatements(scopeIDs []string) ([]Statement, error) {
	scopes, err := normalizeRetirementScopeIDs(scopeIDs)
	if err != nil {
		return nil, fmt.Errorf("retirement scope node retract: %w", err)
	}
	statements := make([]Statement, 0, len(scopes)*len(retirementScopeOwnedNodes))
	for _, scopeID := range scopes {
		for _, owned := range retirementScopeOwnedNodes {
			statements = append(statements, Statement{
				Operation: OperationCanonicalRetract,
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
