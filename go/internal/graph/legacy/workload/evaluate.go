// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"slices"
	"strings"

	workloadid "github.com/eshu-hq/eshu/go/internal/contract/workload/id"
)

// Blocked reasons name why a name-only Workload node is not eligible for
// retirement. The empty string means eligible. The values are a cross-file
// contract with the admin route body, the retirement counter outcome labels,
// and the runbook.
const (
	// BlockedNone marks an eligible candidate.
	BlockedNone = ""
	// BlockedHasInstances marks a node referenced (by INSTANCE_OF edge or by
	// workload_id property) by at least one WorkloadInstance that is not a
	// verified superseded legacy twin on the canonical Workload.
	BlockedHasInstances = "has_instances"
	// BlockedNoTwin marks a node with no repository-scoped, generation-stamped
	// twin that the same repository defines.
	BlockedNoTwin = "no_twin"
	// BlockedRelationships marks a node with an incident relationship outside
	// the safe set (DEFINES from its own repository, SAME_NAME, or incoming
	// INSTANCE_OF from a verified superseded legacy WorkloadInstance).
	BlockedRelationships = "relationships"
)

const (
	relDefines            = "DEFINES"
	relSameName           = "SAME_NAME"
	relInstanceOf         = "INSTANCE_OF"
	relDeploymentSource   = "DEPLOYMENT_SOURCE"
	relRunsOn             = "RUNS_ON"
	labelRepo             = "Repository"
	labelWorkld           = "Workload"
	labelWorkloadInstance = "WorkloadInstance"
	labelPlatform         = "Platform"
	legacyInstancePrefix  = "workload-instance:"
)

// Candidate is a Workload node whose id has the exact legacy handle shape
// (workload:<name>) and carries no generation_id.
type Candidate struct {
	ID     string
	Name   string
	RepoID string
}

// Relationship is one relationship incident on a candidate, seen from the
// candidate: Outgoing is true when the candidate is the start node.
type Relationship struct {
	Type        string
	Outgoing    bool
	OtherID     string
	OtherLabels []string
}

// InstanceRef describes one WorkloadInstance node referencing a candidate
// legacy Workload by INSTANCE_OF edge or workload_id property.
type InstanceRef struct {
	ID            string
	Name          string
	RepoID        string
	Environment   string
	WorkloadID    string
	HasGeneration bool
}

// InstanceTwin describes one generation-stamped canonical WorkloadInstance
// attached by INSTANCE_OF to a Workload whose id matches ci.workload_id.
type InstanceTwin struct {
	ID         string
	WorkloadID string
	RepoID     string
}

// Facts is everything Evaluate needs, read from the graph in bounded,
// identity-anchored queries. Every map is keyed by the node id it describes.
type Facts struct {
	Candidates []Candidate
	// EdgeInstances holds candidate ids a WorkloadInstance reaches by an
	// INSTANCE_OF edge.
	EdgeInstances map[string]bool
	// PropInstances holds candidate ids a WorkloadInstance names in its
	// workload_id property; the handle resolver joins instances this way.
	PropInstances map[string]bool
	// Twins maps a generation-stamped scoped Workload id to the ids of the
	// Repository nodes that DEFINE it.
	Twins map[string][]string
	// Relationships maps a candidate id to every relationship incident on it.
	Relationships map[string][]Relationship
	// Instances maps a candidate Workload id to the deduplicated
	// WorkloadInstance nodes referencing it by INSTANCE_OF edge or
	// workload_id property.
	Instances map[string][]InstanceRef
	// InstanceTwins maps a generation-stamped canonical WorkloadInstance id to
	// its verified (ci:WorkloadInstance)-[:INSTANCE_OF]->(t:Workload) records
	// where ci.workload_id = t.id.
	InstanceTwins map[string][]InstanceTwin
	// InstanceRelationships maps a referencing WorkloadInstance id to every
	// relationship incident on it.
	InstanceRelationships map[string][]Relationship
}

// Verdict is the retirement decision for one candidate.
type Verdict struct {
	Candidate
	// TwinID is the scoped id the candidate would be retired in favor of. It
	// is set even when the twin is missing, so a report can name what was
	// looked for.
	TwinID string
	// Relationships counts the incident relationships outside the safe set,
	// by type. It is empty for an eligible node.
	Relationships map[string]int
	Eligible      bool
	// BlockedReason is one of the Blocked constants; the first that applies
	// wins, in the order has_instances, no_twin, relationships.
	BlockedReason string
}

// IsLegacyID reports whether id is exactly the legacy handle shape for name:
// the prefix plus the name, compared byte for byte with no trimming or prefix
// stripping, the same test the detection and delete Cypher apply
// ('workload:' + w.name = w.id). A repository-scoped id never matches. A blank
// name never matches here. The detection Cypher can list such a node, but
// candidatesFromRows drops it, so Detect never reports or deletes it.
func IsLegacyID(id, name string) bool {
	return name != "" && id == workloadid.WorkloadHandlePrefix+name
}

// TwinID returns the repository-scoped id for the same name and repository,
// built by the production constructor from the trimmed parts. It is empty
// when either trimmed part is blank or when the name carries a colon, so it
// can never equal a node id. A padded name or repository id resolves to its
// trimmed twin, exactly as the delete Cypher does with trim(): the two agree
// on ASCII space, tab, LF, and CR by live probe, and the live seed proves
// space. No-break space is out of claim scope (TrimSpace strips it, trim
// does not).
func TwinID(repoID, name string) string {
	return workloadid.NewWorkloadID(repoID, name).String()
}

// IsLegacyInstanceID reports whether id is exactly the pre-#5385 legacy
// WorkloadInstance id shape (`workload-instance:<name>:<environment>`),
// compared byte for byte with no trimming. Canonical repository-scoped
// instance ids never match.
func IsLegacyInstanceID(id, name, environment string) bool {
	return name != "" && environment != "" && id == legacyInstancePrefix+name+":"+environment
}

// TwinInstanceID returns the canonical repository-scoped WorkloadInstance id
// for the same repository, name, and environment, built by the production
// constructor from the trimmed parts. It is empty when any trimmed part is
// blank or when the name or environment carries a colon.
func TwinInstanceID(repoID, name, environment string) string {
	return workloadid.NewWorkloadInstanceID(repoID, name, environment).String()
}

// Evaluate decides every candidate against the facts. It is pure: the same
// Facts give the same Verdicts, in candidate order.
func Evaluate(facts Facts) []Verdict {
	verdicts := make([]Verdict, 0, len(facts.Candidates))
	for _, c := range facts.Candidates {
		verdicts = append(verdicts, evaluateOne(c, facts))
	}
	return verdicts
}

func evaluateOne(c Candidate, facts Facts) Verdict {
	v := Verdict{Candidate: c, TwinID: TwinID(c.RepoID, c.Name), Relationships: map[string]int{}}
	hasTwin := v.TwinID != "" && slices.Contains(facts.Twins[v.TwinID], strings.TrimSpace(c.RepoID))
	hasInstances := facts.EdgeInstances[c.ID] || facts.PropInstances[c.ID] || len(facts.Instances[c.ID]) > 0

	var supersededInstIDs map[string]bool
	if hasInstances {
		insts := facts.Instances[c.ID]
		// Fail closed if the candidate lacks a verified scoped twin, if no
		// concrete InstanceRef rows were supplied (e.g. legacy stub rows), or
		// if any referencing instance is not a verified superseded legacy
		// WorkloadInstance. Precedence keeps has_instances ahead of no_twin.
		if !hasTwin || len(insts) == 0 {
			v.BlockedReason = BlockedHasInstances
			return v
		}
		supersededInstIDs = make(map[string]bool, len(insts))
		for _, inst := range insts {
			if !supersededInstance(c, v.TwinID, inst, facts) {
				v.BlockedReason = BlockedHasInstances
				return v
			}
			supersededInstIDs[inst.ID] = true
		}
	} else if !hasTwin {
		v.BlockedReason = BlockedNoTwin
		return v
	}

	for _, rel := range facts.Relationships[c.ID] {
		if !safeRelationship(c, rel, supersededInstIDs) {
			v.Relationships[rel.Type]++
		}
	}
	if len(v.Relationships) > 0 {
		v.BlockedReason = BlockedRelationships
		return v
	}
	v.Eligible = true
	return v
}

// instanceLocallyEligible checks the node-local prerequisites for a
// referencing WorkloadInstance to be a candidate for atomic co-retirement,
// returning its expected canonical TwinInstanceID when all local checks pass.
func instanceLocallyEligible(c Candidate, inst InstanceRef) (string, bool) {
	if inst.ID == "" || !IsLegacyInstanceID(inst.ID, inst.Name, inst.Environment) || inst.HasGeneration {
		return "", false
	}
	trimmedRepo := strings.TrimSpace(c.RepoID)
	if trimmedRepo == "" || strings.TrimSpace(inst.Name) != strings.TrimSpace(c.Name) {
		return "", false
	}
	if strings.TrimSpace(inst.RepoID) == "" || strings.TrimSpace(inst.RepoID) != trimmedRepo {
		return "", false
	}
	if inst.WorkloadID != "" && inst.WorkloadID != c.ID {
		return "", false
	}
	ciID := TwinInstanceID(c.RepoID, c.Name, inst.Environment)
	if ciID == "" {
		return "", false
	}
	return ciID, true
}

func supersededInstance(c Candidate, twinWorkloadID string, inst InstanceRef, facts Facts) bool {
	ciID, ok := instanceLocallyEligible(c, inst)
	if !ok {
		return false
	}
	trimmedRepo := strings.TrimSpace(c.RepoID)
	hasInstanceTwin := false
	for _, twin := range facts.InstanceTwins[ciID] {
		if (twin.ID == "" || twin.ID == ciID) && twin.WorkloadID == twinWorkloadID && strings.TrimSpace(twin.RepoID) == trimmedRepo {
			hasInstanceTwin = true
			break
		}
	}
	if !hasInstanceTwin {
		return false
	}
	for _, rel := range facts.InstanceRelationships[inst.ID] {
		if !safeInstanceRelationship(c, rel) {
			return false
		}
	}
	return true
}

// safeInstanceRelationship reports whether an incident edge on a superseded
// legacy WorkloadInstance may be dropped with it: outgoing INSTANCE_OF to its
// candidate Workload, outgoing DEPLOYMENT_SOURCE to a Repository, or outgoing
// RUNS_ON to a Platform. DeleteNeo4jCypher encodes the same rule; keep them
// together.
func safeInstanceRelationship(c Candidate, rel Relationship) bool {
	if !rel.Outgoing {
		return false
	}
	switch rel.Type {
	case relInstanceOf:
		return rel.OtherID == c.ID && slices.Contains(rel.OtherLabels, labelWorkld)
	case relDeploymentSource:
		return slices.Contains(rel.OtherLabels, labelRepo)
	case relRunsOn:
		return slices.Contains(rel.OtherLabels, labelPlatform)
	}
	return false
}

// safeRelationship reports whether a retirement may drop rel with the node:
// DEFINES arriving from the candidate's own Repository (repo ids compared
// trimmed, so a DEFINES edge from the trimmed repository node covers a padded
// leftover), SAME_NAME to another Workload in either direction, or incoming
// INSTANCE_OF from a verified superseded legacy WorkloadInstance being
// co-retired in the same transaction. Anything else carries evidence the twin
// does not necessarily hold. The Neo4j delete statement encodes the same rule;
// keep them together.
func safeRelationship(c Candidate, rel Relationship, supersededInstIDs map[string]bool) bool {
	switch rel.Type {
	case relSameName:
		return slices.Contains(rel.OtherLabels, labelWorkld)
	case relDefines:
		return !rel.Outgoing && c.RepoID != "" && strings.TrimSpace(rel.OtherID) == strings.TrimSpace(c.RepoID) && slices.Contains(rel.OtherLabels, labelRepo)
	case relInstanceOf:
		return !rel.Outgoing && supersededInstIDs[rel.OtherID] && slices.Contains(rel.OtherLabels, labelWorkloadInstance)
	}
	return false
}
