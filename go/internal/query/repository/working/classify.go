// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import "strings"

// sectionKind names the response section a repository edge belongs to.
type sectionKind int

const (
	sectionOther sectionKind = iota
	sectionGitOps
	sectionCI
	sectionPackage
)

func (k sectionKind) String() string {
	switch k {
	case sectionGitOps:
		return "gitops_controllers"
	case sectionCI:
		return "ci_cd_dependencies"
	case sectionPackage:
		return "package_and_tf_deps"
	default:
		return "other"
	}
}

// edgeFact is the classification input for one Repository-to-Repository edge.
// ciKind is true when the edge's persisted evidence_kinds hold one of
// ciEvidenceKinds; the Cypher computes it so the kinds list never leaves the
// database.
type edgeFact struct {
	relType      string
	evidenceType string
	sourceTool   string
	ciKind       bool
}

// ciEvidenceKinds are the persisted EvidenceKind values that mark a CI or
// workflow dependency. They mirror the relationships.EvidenceKind constants
// (pinned by TestCIEvidenceKindsMatchRelationshipConstants) without importing
// the relationships domain into the query layer.
var ciEvidenceKinds = []string{
	"GITHUB_ACTIONS_REUSABLE_WORKFLOW",
	"GITHUB_ACTIONS_LOCAL_REUSABLE_WORKFLOW",
	"GITHUB_ACTIONS_CHECKOUT_REPOSITORY",
	"GITHUB_ACTIONS_WORKFLOW_INPUT_REPOSITORY",
	"GITHUB_ACTIONS_ACTION_REPOSITORY",
	"JENKINS_SHARED_LIBRARY",
	"JENKINS_GITHUB_REPOSITORY",
}

// ciSourceTools are the edge source_tool tokens of CI systems, as stamped by
// the cross-repo reducer (docs/public/reference/edge-source-tool-provenance.md).
var ciSourceTools = map[string]struct{}{
	"github_actions": {},
	"jenkins":        {},
}

// ciEvidenceTypePrefixes catch CI evidence types whose spelling has drifted:
// live edges carry both github_actions_reusable_workflow and the reducer's
// github_actions_reusable_workflow_ref.
var ciEvidenceTypePrefixes = []string{"github_actions_", "jenkins_"}

// classifyEdge files one edge into a section. Evidence decides before the
// relationship type, because DEPLOYS_FROM carries GitOps sources and CI
// reusable workflows alike:
//
//  1. CORRELATES_DEPLOYABLE_UNIT is always GitOps. Its evidence_kinds hold
//     lowercase tool tokens (github_actions, helm) describing the correlated
//     unit, not a CI dependency.
//  2. A CI evidence kind, a CI source_tool, or a CI evidence_type prefix files
//     the edge under CI/CD.
//  3. DEPLOYS_FROM, DISCOVERS_CONFIG_IN, and PROVISIONS_DEPENDENCY_FOR are
//     GitOps; DEPENDS_ON, USES_MODULE, and READS_CONFIG_FROM are packages and
//     Terraform modules.
//  4. Anything else (RUNS_ON, or a type added later) is counted as other, so no
//     edge disappears silently.
func classifyEdge(edge edgeFact) sectionKind {
	if edge.relType == "CORRELATES_DEPLOYABLE_UNIT" {
		return sectionGitOps
	}
	if isCIEdge(edge) {
		return sectionCI
	}
	switch edge.relType {
	case "DEPLOYS_FROM", "DISCOVERS_CONFIG_IN", "PROVISIONS_DEPENDENCY_FOR":
		return sectionGitOps
	case "DEPENDS_ON", "USES_MODULE", "READS_CONFIG_FROM":
		return sectionPackage
	default:
		return sectionOther
	}
}

func isCIEdge(edge edgeFact) bool {
	if edge.ciKind {
		return true
	}
	if _, ok := ciSourceTools[edge.sourceTool]; ok {
		return true
	}
	for _, prefix := range ciEvidenceTypePrefixes {
		if strings.HasPrefix(edge.evidenceType, prefix) {
			return true
		}
	}
	return false
}

// directionOf names an item's direction from which edge directions it has.
func directionOf(outgoing, incoming bool) string {
	switch {
	case outgoing && incoming:
		return DirectionBoth
	case incoming:
		return DirectionIncoming
	default:
		return DirectionOutgoing
	}
}
