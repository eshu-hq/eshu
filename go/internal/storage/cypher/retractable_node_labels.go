// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"sort"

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

// WorkItemDocumentRetractLabels returns a copy of the scope-owned node labels
// retracted by the documentation and workitem writers and by repository
// retirement.
func WorkItemDocumentRetractLabels() []string {
	out := make([]string, len(workItemDocumentRetractLabels))
	copy(out, workItemDocumentRetractLabels)
	return out
}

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
	labels = append(labels, correlationPackRetractNodeLabels...)
	sort.Strings(labels)
	out := labels[:0]
	for _, label := range labels {
		if len(out) == 0 || out[len(out)-1] != label {
			out = append(out, label)
		}
	}
	return out
}
