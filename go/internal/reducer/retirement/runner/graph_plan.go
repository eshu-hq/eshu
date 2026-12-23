// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// GraphStepKind names how one graph-retract step reaches the graph.
type GraphStepKind string

const (
	// GraphStepDomain retracts through the wiring layer's EdgeWriter
	// adapter for one shared-projection domain (G1-G4).
	GraphStepDomain GraphStepKind = "domain"
	// GraphStepDedicated retracts through a dedicated writer the wiring
	// layer owns (semantic entities, taint evidence, runtime
	// declarations, incident routing, provenance, platform infra).
	GraphStepDedicated GraphStepKind = "dedicated"
	// GraphStepStatements executes Cypher statements the wiring layer
	// builds for the step (G5, G5f, G5w, G5s, G6).
	GraphStepStatements GraphStepKind = "statements"
	// GraphStepParameter is G5p: the root-prefix Parameter retract,
	// skipped (and recorded) when another live repository shares the
	// captured root or no root was captured.
	GraphStepParameter GraphStepKind = "parameter"
)

// Named steps whose identity other code keys on: the dedicated-writer
// dispatch, the statement builders, and the G5p/G6 anchors. Domain steps
// are named after their domain.
const (
	StepSemanticEntity         = "dedicated_semantic_entity"
	StepCodeTaintEvidence      = "dedicated_code_taint_evidence"
	StepRuntimeDeclaration     = "dedicated_runtime_declaration"
	StepIncidentRouting        = "dedicated_incident_routing"
	StepProvenanceBuiltFrom    = "dedicated_provenance_built_from"
	StepPlatformInfra          = "dedicated_platform_infra"
	StepG5Canonical            = "g5_canonical"
	StepG5File                 = "g5f_file"
	StepG5Workload             = "g5w_workload"
	StepG5ScopeNodes           = "g5s_scope_nodes"
	StepG5Parameter            = "g5p_parameter"
	StepG5RepoOutgoingEdges    = "g5r_repository_outgoing_edges"
	StepG6Demote               = "g6_repository_demote"
	StepCensus                 = "census"
	FailureClassGraphResidue   = "graph_residue_remaining"
	FailureClassCursorPlan     = "plan_hash_mismatch"
	FailureClassGraphPlanBuild = "graph_plan_build_failed"
	BlockedGraphUnavailable    = "graph_unavailable"
)

// GraphStep is one ordered, replay-safe unit of the 2c graph retraction.
// Domains lists every plan.go domain the step retracts (an edge domain
// and its materialization half share one step), which
// TestGraphRetractPlanCoversEveryRetractByRepoDomain pins against the
// RetireDomainRetractByRepo classification in both directions.
type GraphStep struct {
	Name    string
	Kind    GraphStepKind
	Domain  string
	Domains []reducercontract.Domain
}

func domainStep(domain reducercontract.Domain, covers ...reducercontract.Domain) GraphStep {
	return GraphStep{
		Name: "edge_" + string(domain), Kind: GraphStepDomain,
		Domain: string(domain), Domains: covers,
	}
}

// graphRetractSteps is the deterministic 2c order: shared-projection
// edge retracts first (G1-G4), then the dedicated writers, then the
// canonical and repo/scope-anchored node retracts (G5 family), and the
// Repository demotion (G6) last, because several edge retracts anchor
// on nodes the node retracts delete and G6 must observe the final
// graph. The durable cursor is the 1-based index into this list.
var graphRetractSteps = []GraphStep{
	domainStep(reducercontract.DomainRepoDependency,
		reducercontract.DomainRepoDependency, reducercontract.DomainCodeImportRepoEdge),
	domainStep(reducercontract.DomainWorkloadDependency,
		reducercontract.DomainWorkloadDependency),
	domainStep(reducercontract.DomainCodeCalls,
		reducercontract.DomainCodeCalls),
	domainStep(reducercontract.DomainSQLRelationships,
		reducercontract.DomainSQLRelationships, reducercontract.DomainSQLRelationshipMaterialization),
	domainStep(reducercontract.DomainShellExec,
		reducercontract.DomainShellExec, reducercontract.DomainShellExecMaterialization),
	domainStep(reducercontract.DomainInheritanceEdges,
		reducercontract.DomainInheritanceEdges, reducercontract.DomainInheritanceMaterialization),
	domainStep(reducercontract.DomainDocumentationEdges,
		reducercontract.DomainDocumentationEdges, reducercontract.DomainDocumentationMaterialization),
	domainStep(reducercontract.DomainRationaleEdges,
		reducercontract.DomainRationaleEdges, reducercontract.DomainRationaleMaterialization),
	domainStep(reducercontract.DomainDeployableUnitEdges,
		reducercontract.DomainDeployableUnitEdges),
	domainStep(reducercontract.DomainHandlesRoute,
		reducercontract.DomainHandlesRoute),
	domainStep(reducercontract.DomainRunsIn,
		reducercontract.DomainRunsIn),
	domainStep(reducercontract.DomainInvokesCloudAction,
		reducercontract.DomainInvokesCloudAction),
	domainStep(reducercontract.DomainCodeownersOwnershipEdges,
		reducercontract.DomainCodeownersOwnershipEdges, reducercontract.DomainCodeownersOwnership),
	domainStep(reducercontract.DomainSubmodulePinEdges,
		reducercontract.DomainSubmodulePinEdges, reducercontract.DomainSubmodulePin),
	{
		Name: StepSemanticEntity, Kind: GraphStepDedicated,
		Domains: []reducercontract.Domain{reducercontract.DomainSemanticEntityMaterialization},
	},
	{
		Name: StepCodeTaintEvidence, Kind: GraphStepDedicated,
		Domains: []reducercontract.Domain{reducercontract.DomainCodeTaintEvidence},
	},
	{
		Name: StepRuntimeDeclaration, Kind: GraphStepDedicated,
		Domains: []reducercontract.Domain{reducercontract.DomainRuntimeDeclarationProjection},
	},
	{
		Name: StepIncidentRouting, Kind: GraphStepDedicated,
		Domains: []reducercontract.Domain{reducercontract.DomainIncidentRoutingMaterialization},
	},
	{
		Name: StepProvenanceBuiltFrom, Kind: GraphStepDedicated,
		Domains: []reducercontract.Domain{
			reducercontract.DomainCICDRunCorrelation, reducercontract.DomainContainerImageIdentity,
		},
	},
	{
		Name: StepPlatformInfra, Kind: GraphStepDedicated,
		Domains: []reducercontract.Domain{reducercontract.DomainPlatformInfraMaterialization},
	},
	{Name: StepG5Canonical, Kind: GraphStepStatements},
	{Name: StepG5File, Kind: GraphStepStatements},
	{
		Name: StepG5Workload, Kind: GraphStepStatements,
		Domains: []reducercontract.Domain{
			reducercontract.DomainWorkloadMaterialization, reducercontract.DomainSecurityAlertReconciliation,
		},
	},
	{Name: StepG5ScopeNodes, Kind: GraphStepStatements},
	{Name: StepG5Parameter, Kind: GraphStepParameter},
	{
		Name: StepG5RepoOutgoingEdges, Kind: GraphStepStatements,
		Domains: []reducercontract.Domain{reducercontract.DomainAdvisoryGroupProjection, reducercontract.DomainPackageSourceCorrelation},
	},
	{Name: StepG6Demote, Kind: GraphStepStatements},
}

// GraphRetractSteps returns the ordered 2c step plan (a copy, so callers
// cannot mutate the plan the hash and cursor key on).
func GraphRetractSteps() []GraphStep {
	return append([]GraphStep(nil), graphRetractSteps...)
}

// GraphPlanStepNames returns the canonical ordered names the plan hash
// covers: every graph-retract step plus the census stage.
func GraphPlanStepNames() []string {
	names := make([]string, 0, len(graphRetractSteps))
	for _, step := range graphRetractSteps {
		names = append(names, step.Name)
	}
	return append(names, StepCensus)
}

// GraphPlanHash is the deterministic plan identity the runner stamps by
// compare-and-set (Runner.PlanHash): the SHA-256 of the ordered step
// names. Adding, removing, renaming, or reordering a step changes the
// hash, so a tombstone mid-retraction under the old plan fails closed
// with plan_hash_mismatch instead of resuming at a cursor whose meaning
// shifted.
func GraphPlanHash() string {
	sum := sha256.Sum256([]byte(strings.Join(GraphPlanStepNames(), "\n")))
	return hex.EncodeToString(sum[:])
}
