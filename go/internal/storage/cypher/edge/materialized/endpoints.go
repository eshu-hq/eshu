// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materialized

import (
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossrepo"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/inheritance"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/exposure"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/kubernetes/topology"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/semantic/entity"
)

// Endpoint-label constraints for materialized-edge families whose relationship
// types are shared with another family (#5543).
//
// `eshu-ifa assert-edges` filters a family's edges by relationship TYPE alone,
// which is weaker than the ownership the writers and retracts actually express:
// the production retracts are label-scoped. That gap is invisible while each
// family owns its types outright, and becomes wrong the moment two families
// share one.
//
// DEPENDS_ON is shared. repo_dependency writes it Repository→Repository
// (CanonicalRepoDependencyUpsertCypher) and workload_dependency writes it
// Workload→Workload (CanonicalWorkloadDependencyUpsertCypher). Asserting either
// family by type alone would count the other family's edges as spurious
// extras — so proving both in one batched live cell, which is the plan, needs
// the endpoints to partition them.
//
// The constraint is per EDGE TYPE, not per family. A per-family constraint
// would be wrong for repo_dependency: six of its seven types are
// Repository→Repository, but RUNS_ON is (WorkloadInstance)→(Platform), reached
// through DEFINES/INSTANCE_OF and written by workload materialization.

// MaterializedEdgeEndpoint names the source and target node labels an edge of a
// given type must connect for it to belong to the family.
type MaterializedEdgeEndpoint struct {
	// FromLabel is the required source node label.
	FromLabel string
	// ToLabel is the required target node label.
	ToLabel string
	// FromLabels, when non-empty, replaces FromLabel with an any-of set:
	// the source endpoint must carry at least one of these labels. It
	// exists for a family whose writer materializes its one type from
	// several source labels (semantic_entity_containment writes CONTAINS
	// from File and from ImplBlock), where a single required label would
	// silently drop part of the family's own population.
	FromLabels []string
	// ToLabels is the target-side counterpart of FromLabels.
	ToLabels []string
	// EvidenceSource, when non-empty, additionally requires the edge's own
	// evidence_source property to equal it.
	//
	// Labels are not always enough. RUNS_ON is written with the identical
	// (WorkloadInstance)->(Platform) shape by two live writers: the cross-repo
	// resolver for repo_dependency, and workload materialization for its own
	// domain. Nothing about the type or the endpoints separates them, so without
	// provenance the family's exact set counts the other writer's edges as
	// spurious extras on any graph where workload materialization has run.
	//
	// This asserts the boundary production already enforces:
	// RetractRepoRunsOnEdgesCypher deletes `WHERE rel.evidence_source =
	// $evidence_source`, so the family owns the edges it stamped, not the whole
	// RUNS_ON population. The gate now asserts what the retract reaps.
	EvidenceSource string
	// OneEdgePerEndpointPair, when true, declares that every writer of this
	// type converges on ONE canonical edge per (source, target) node pair, so
	// the live gate must count every label-matching edge's multiplicity per
	// pair BEFORE the EvidenceSource filter drops the other writer's edges.
	//
	// RUNS_ON needs it (#6671). Both writers MERGE
	// `[:RUNS_ON {identity_key: 'canonical'}]` and differ only in the
	// evidence_source they stamp, so a second edge on the same pair — the
	// racing copy #6671 observed carried no stamp at all — is a broken shared
	// identity whichever writer created it. Filtering by provenance first made
	// that duplicate invisible: the resolver-stamped copy matched the expected
	// set exactly and the unstamped copy was skipped as "another writer's".
	//
	// Leave it false where distinct stamps are distinct edges by design, or
	// the gate would report legitimate parallel edges as duplicates.
	OneEdgePerEndpointPair bool
}

// materializedEdgeEndpointsByFamily holds constraints only for the families that
// need them. A family absent here owns its types outright and is asserted by
// type alone, exactly as before.
//
// Deliberately narrow: adding a constraint for a family that does NOT share its
// types can only narrow what the gate asserts, which is the silent false-green
// direction. Constraints are added when a type collision is proven, not
// pre-emptively.
var materializedEdgeEndpointsByFamily = map[string]map[string]MaterializedEdgeEndpoint{
	"repo_dependency": {
		"DEPENDS_ON":                {FromLabel: "Repository", ToLabel: "Repository"},
		"DEPLOYS_FROM":              {FromLabel: "Repository", ToLabel: "Repository"},
		"DISCOVERS_CONFIG_IN":       {FromLabel: "Repository", ToLabel: "Repository"},
		"PROVISIONS_DEPENDENCY_FOR": {FromLabel: "Repository", ToLabel: "Repository"},
		"USES_MODULE":               {FromLabel: "Repository", ToLabel: "Repository"},
		"READS_CONFIG_FROM":         {FromLabel: "Repository", ToLabel: "Repository"},
		// Provenance-scoped: workload materialization writes this exact shape too
		// (workload_materializer.go), stamped EvidenceSourceWorkloads. Referencing
		// the writer's own constant rather than a copied literal means the
		// assertion cannot drift from what the resolver actually stamps.
		//
		// OneEdgePerEndpointPair: both writers share the canonical identity_key,
		// so a pair's multiplicity is counted across every stamp (#6671).
		"RUNS_ON": {
			FromLabel:              "WorkloadInstance",
			ToLabel:                "Platform",
			EvidenceSource:         crossrepo.CrossRepoEvidenceSource,
			OneEdgePerEndpointPair: true,
		},
	},
	"workload_dependency": {
		"DEPENDS_ON": {
			FromLabel:      "Workload",
			ToLabel:        "Workload",
			EvidenceSource: reducer.EvidenceSourceWorkloads,
		},
	},
	// TARGETS_ENVIRONMENT is shared, and it is the first DIRECT-materialization
	// family to need a constraint (#6228). CanonicalKubernetesNamespaceWithEnvironmentUpsertCypher
	// writes it KubernetesNamespace->Environment;
	// BatchCanonicalRepoEvidenceArtifactWithEnvironmentUpsertCypher
	// (canonical_relationships.go) writes the same type
	// EvidenceArtifact->Environment for the repo-manifest alias path. Both
	// converge on one canonical Environment node per name by design, so the
	// target label cannot separate them and the type alone certainly cannot:
	// asserting this family by type would count every repo-manifest binding in
	// the graph as a spurious extra.
	//
	// The source label already partitions the two producers. EvidenceSource is
	// declared anyway because it is the predicate the family's own retract
	// scopes by (RetractKubernetesNamespaceStaleTargetsEnvironmentCypher
	// deletes `WHERE rel.evidence_source = $evidence_source`), so the gate
	// asserts exactly the population the reducer owns and reaps rather than
	// every KubernetesNamespace->Environment edge a future third producer might
	// add.
	"kubernetes_namespace_environment": {
		"TARGETS_ENVIRONMENT": {
			FromLabel:      "KubernetesNamespace",
			ToLabel:        "Environment",
			EvidenceSource: reducer.KubernetesNamespaceEvidenceSource,
		},
	},
	// CONTAINS is the canonical node writer's containment type too
	// (canonical_node_cypher.go), and the collision is total: asserting
	// semantic_entity_containment by type alone would count every
	// Repository/Directory/File containment edge in the graph. The
	// endpoint sets partition the producers structurally — the canonical
	// writer's CONTAINS shapes source from Repository, Directory, Class,
	// or Function and target Directory or File, never File|ImplBlock into
	// the eleven semantic entity labels — and EvidenceSource pins the
	// exact population this family's retract reaps (its stamped-edge
	// statement deletes `WHERE rel.evidence_source = $evidence_source`),
	// so the gate asserts what the writer owns. The label sets are
	// derived from the held retract alternation, not copied literals.
	//
	// OneEdgePerEndpointPair stays off: the two writers converge on the
	// same endpoint-only MERGE for File containment of canonical-owned
	// labels, but those edges are outside this constraint's stamp fence
	// in canonical-node mode by design (the canonical writer owns them
	// there), so pair multiplicity across stamps is not this family's
	// invariant to assert.
	"semantic_entity_containment": {
		"CONTAINS": {
			FromLabels:     entity.SemanticEntityContainmentSourceLabels(),
			ToLabels:       entity.SemanticEntityContainmentTargetLabels(),
			EvidenceSource: entity.SemanticEntityEvidenceSource,
		},
	},
	// cloud_resource_container_image and kubernetes_correlation both emit
	// RUNS_IMAGE edges from distinct runtime families (CloudResource vs
	// KubernetesWorkload -> OCI nodes), so both declare explicit endpoint and
	// evidence_source fences.
	"cloud_resource_container_image": {
		"AWS_lambda_function_uses_image": {
			FromLabel:      "CloudResource",
			ToLabel:        "ContainerImage",
			EvidenceSource: "reducer/aws-cloud-image",
		},
		"RUNS_IMAGE": {
			FromLabel:      "CloudResource",
			ToLabel:        "ContainerImage",
			EvidenceSource: "reducer/aws-cloud-image",
		},
	},
	"kubernetes_correlation": {
		"RUNS_IMAGE": {
			FromLabel:      "KubernetesWorkload",
			ToLabels:       []string{"OciImageManifest", "OciImageIndex", "OciImageDescriptor"},
			EvidenceSource: "reducer/kubernetes-correlation",
		},
	},
	// EXPOSED_VIA and DEPLOYS_FROM are shared (#12231). indirect_exposure
	// writes EXPOSED_VIA CloudResource->CloudResource and repo_dependency
	// writes DEPLOYS_FROM Repository->Repository; the live Kubernetes bridges
	// write both types from Kubernetes source labels. Asserting any of these
	// families by type alone would count the others' edges as spurious
	// extras, so each declares its endpoints plus the evidence_source its own
	// retract scopes by.
	"indirect_exposure": {
		"EXPOSED_VIA": {
			FromLabel:      "CloudResource",
			ToLabel:        "CloudResource",
			EvidenceSource: exposure.IndirectExposureEvidenceSource,
		},
	},
	// IMPLEMENTS is shared between code inheritance_edges (code entity ->
	// code entity) and crossplane_satisfied_by (CrossplaneComposition ->
	// CrossplaneXRD, #13461). Endpoint labels plus evidence_source keep the
	// two families cleanly partitioned in assert-edges.
	"crossplane_satisfied_by": {
		"SATISFIED_BY": {
			FromLabel:      "K8sResource",
			ToLabel:        "CrossplaneXRD",
			EvidenceSource: crossplane.EvidenceSource,
		},
		"IMPLEMENTS": {
			FromLabel:      "CrossplaneComposition",
			ToLabel:        "CrossplaneXRD",
			EvidenceSource: crossplane.EvidenceSource,
		},
	},
	"inheritance_edges": {
		"INHERITS": {
			FromLabels: inheritance.InheritanceRetractChildLabels,
			ToLabels:   inheritance.InheritanceRetractChildLabels,
		},
		"OVERRIDES": {
			FromLabels: inheritance.InheritanceRetractChildLabels,
			ToLabels:   inheritance.InheritanceRetractChildLabels,
		},
		"ALIASES": {
			FromLabels: inheritance.InheritanceRetractChildLabels,
			ToLabels:   inheritance.InheritanceRetractChildLabels,
		},
		"IMPLEMENTS": {
			FromLabels: inheritance.InheritanceRetractChildLabels,
			ToLabels:   inheritance.InheritanceRetractChildLabels,
		},
	},
	"kubernetes_topology_bridges": {
		"BACKED_BY": {
			FromLabels:     []string{topology.CrossplaneResourceLabel, topology.NodeLabel, topology.PVCLabel},
			ToLabel:        topology.CloudResourceLabel,
			EvidenceSource: topology.EvidenceSource,
		},
		"EXPOSED_VIA": {
			FromLabels:     []string{topology.GatewayRouteLabel, topology.IngressLabel, topology.ServiceLabel},
			ToLabels:       []string{topology.CloudResourceLabel, topology.DNSRecordLabel},
			EvidenceSource: topology.EvidenceSource,
		},
		"READS_REMOTE_SECRET": {
			FromLabel:      topology.ExternalSecretLabel,
			ToLabel:        topology.CloudResourceLabel,
			EvidenceSource: topology.EvidenceSource,
		},
		"DEPLOYS_FROM": {
			FromLabel:      topology.GitOpsApplicationLabel,
			ToLabel:        topology.RepositoryLabel,
			EvidenceSource: topology.EvidenceSource,
		},
		"SYNCS_RESOURCE": {
			FromLabel:      topology.GitOpsApplicationLabel,
			ToLabel:        topology.WorkloadLabel,
			EvidenceSource: topology.EvidenceSource,
		},
		"BINDS_LIVE_WORKLOAD": {
			FromLabel:      topology.WorkloadLabel,
			ToLabel:        topology.WorkloadInstanceLabel,
			EvidenceSource: topology.EvidenceSource,
		},
	},
}

// MatchesFrom reports whether a source endpoint carrying labels satisfies
// this constraint's source side: any of FromLabels when set, else
// FromLabel. An endpoint declaring neither matches nothing — the registry
// guard rejects that shape, and matching nothing keeps the failure loud
// if it ever reaches a scan.
func (e MaterializedEdgeEndpoint) MatchesFrom(labels []string) bool {
	return matchesEndpointLabels(labels, e.FromLabel, e.FromLabels)
}

// MatchesTo is MatchesFrom for the target endpoint.
func (e MaterializedEdgeEndpoint) MatchesTo(labels []string) bool {
	return matchesEndpointLabels(labels, e.ToLabel, e.ToLabels)
}

func matchesEndpointLabels(labels []string, single string, set []string) bool {
	required := set
	if len(required) == 0 && single != "" {
		required = []string{single}
	}
	for _, want := range required {
		if want == "" {
			continue
		}
		for _, got := range labels {
			if got == want {
				return true
			}
		}
	}
	return false
}

// MaterializedEdgeEndpointLabels returns the per-edge-type endpoint constraints
// for a family.
//
// The second return is false when the family has no constraints, meaning its
// edges are matched by relationship type alone. Callers MUST treat "no
// constraints" as "match every edge of the family's types" — never as "match
// nothing", which would make the live gate assert an empty population and pass
// any graph.
func MaterializedEdgeEndpointLabels(family string) (map[string]MaterializedEdgeEndpoint, bool) {
	constraints, ok := materializedEdgeEndpointsByFamily[family]
	if !ok {
		return nil, false
	}
	out := make(map[string]MaterializedEdgeEndpoint, len(constraints))
	for edgeType, endpoint := range constraints {
		out[edgeType] = endpoint
	}
	return out, true
}
