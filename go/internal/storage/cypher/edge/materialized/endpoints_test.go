// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materialized

import (
	"reflect"
	"sort"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/inheritance"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
)

// familyRegistry returns a family's registered edge types regardless of which
// registry holds it, so these tests do not have to know that repo_dependency
// lives beside its writer while workload_dependency lives in the shared table.
func familyRegistry(t *testing.T, family string) map[string]string {
	t.Helper()
	switch family {
	case "repo_dependency":
		return RepoDependencyMaterializedEdgeTypes()
	case "code_calls":
		return node.CodeCallMaterializedEdgeTypes()
	case "inheritance_edges":
		return inheritance.MaterializedEdgeTypes()
	default:
		if reg, ok := SingleTypeMaterializedEdgeTypes(family); ok {
			return reg
		}
		if reg, ok := MultiTypeDirectMaterializedEdgeTypes(family); ok {
			return reg
		}
		t.Fatalf("family %q is not registered anywhere", family)
		return nil
	}
}

// TestEndpointConstraintsCoverEveryRegisteredType is the load-bearing invariant
// for endpoint scoping (#5543).
//
// A constrained family matches an edge only when its type AND endpoints agree.
// If a registered type has no constraint entry, the natural implementation
// treats it as unmatched, so the gate silently stops asserting that type while
// the family still reports exhaustive — the same false-green shape as an
// undercounted type set, arrived at from the other direction.
//
// So constraints must be TOTAL over the family's registered types. Partial
// constraints are rejected here rather than being tolerated by a permissive
// lookup, because a permissive lookup would hide exactly the case this exists
// to catch.
func TestEndpointConstraintsCoverEveryRegisteredType(t *testing.T) {
	t.Parallel()

	for family := range materializedEdgeEndpointsByFamily {
		t.Run(family, func(t *testing.T) {
			t.Parallel()
			constraints, ok := MaterializedEdgeEndpointLabels(family)
			if !ok {
				t.Fatalf("family %q has constraints in the table but the accessor reports none", family)
			}
			registry := familyRegistry(t, family)

			var uncovered, orphaned []string
			for edgeType := range registry {
				if _, ok := constraints[edgeType]; !ok {
					uncovered = append(uncovered, edgeType)
				}
			}
			for edgeType := range constraints {
				if _, ok := registry[edgeType]; !ok {
					orphaned = append(orphaned, edgeType)
				}
			}
			sort.Strings(uncovered)
			sort.Strings(orphaned)

			if len(uncovered) > 0 {
				t.Errorf("registered types %v have no endpoint constraint; the gate would stop asserting them while still calling %s exhaustive",
					uncovered, family)
			}
			if len(orphaned) > 0 {
				t.Errorf("endpoint constraints name %v, which the family does not register; the constraint is dead and its type is asserted by nobody",
					orphaned)
			}
			for edgeType, endpoint := range constraints {
				// A side is declared by its single label or by a non-empty
				// any-of set (#8359); neither present, or a blank entry in
				// the set, would match nothing and silently drop the type.
				for side, singleAndSet := range map[string][2]any{
					"from": {endpoint.FromLabel, endpoint.FromLabels},
					"to":   {endpoint.ToLabel, endpoint.ToLabels},
				} {
					single, _ := singleAndSet[0].(string)
					set, _ := singleAndSet[1].([]string)
					if single == "" && len(set) == 0 {
						t.Errorf("edge type %q has no %s endpoint label; it would match nothing and silently drop the type", edgeType, side)
					}
					for _, label := range set {
						if label == "" {
							t.Errorf("edge type %q has a blank %s endpoint label in its set", edgeType, side)
						}
					}
				}
			}
		})
	}
}

// TestSharedEdgeTypesAreDisambiguatedByEndpoints proves the collision that
// motivated endpoint scoping is actually resolved.
//
// DEPENDS_ON belongs to both repo_dependency (Repository->Repository) and
// workload_dependency (Workload->Workload). Proving both families in one batched
// live cell requires their endpoint constraints to differ; if they ever
// converged, each family's exact-set assertion would count the other's edges as
// spurious extras and both would fail with a misleading cause.
func TestSharedEdgeTypesAreDisambiguatedByEndpoints(t *testing.T) {
	t.Parallel()

	repoConstraints, ok := MaterializedEdgeEndpointLabels("repo_dependency")
	if !ok {
		t.Fatal("repo_dependency has no endpoint constraints; it shares DEPENDS_ON and needs them")
	}
	workloadConstraints, ok := MaterializedEdgeEndpointLabels("workload_dependency")
	if !ok {
		t.Fatal("workload_dependency has no endpoint constraints; it shares DEPENDS_ON and needs them")
	}

	repoDependsOn := repoConstraints["DEPENDS_ON"]
	workloadDependsOn := workloadConstraints["DEPENDS_ON"]
	if reflect.DeepEqual(repoDependsOn, workloadDependsOn) {
		t.Fatalf("both families constrain DEPENDS_ON to %+v; identical endpoints cannot partition the shared type, so each family's exact set would see the other's edges as extras",
			repoDependsOn)
	}
}

func TestWorkloadDependencyConstraintPinsWriterOwnership(t *testing.T) {
	t.Parallel()

	constraints, ok := MaterializedEdgeEndpointLabels("workload_dependency")
	if !ok {
		t.Fatal("workload_dependency has no endpoint constraints")
	}
	dependsOn := constraints["DEPENDS_ON"]
	if got, want := dependsOn.EvidenceSource, workload.EvidenceSourceWorkloads; got != want {
		t.Fatalf("workload_dependency DEPENDS_ON evidence source = %q, want %q so the live exact-set assertion proves the same ownership boundary its retract uses", got, want)
	}
}

// TestUnconstrainedFamilyReportsAbsenceNotEmptiness pins the distinction the
// caller depends on.
//
// Most families own their types outright and carry no constraints. The accessor
// must say "none" so the caller matches every edge of the family's types; if it
// returned an empty map with ok=true, a caller applying constraints strictly
// would match nothing and the family's live proof would assert an empty graph.
func TestUnconstrainedFamilyReportsAbsenceNotEmptiness(t *testing.T) {
	t.Parallel()

	got, ok := MaterializedEdgeEndpointLabels("runs_in")
	if ok {
		t.Errorf("runs_in reported constraints %+v; it owns RUNS_IN outright and must report none", got)
	}
	if got != nil {
		t.Errorf("unconstrained family returned a non-nil map %+v", got)
	}
}

// TestRunsOnDeclaresOneEdgePerEndpointPair pins the #6671 wiring: RUNS_ON's
// two writers share one canonical identity, so the live gate must count a
// pair's multiplicity across every evidence_source stamp. Dropping the flag
// lets an unstamped duplicate slip past the provenance filter again.
func TestRunsOnDeclaresOneEdgePerEndpointPair(t *testing.T) {
	t.Parallel()

	constraints, ok := MaterializedEdgeEndpointLabels("repo_dependency")
	if !ok {
		t.Fatal("repo_dependency has no endpoint constraints")
	}
	if !constraints["RUNS_ON"].OneEdgePerEndpointPair {
		t.Fatal("RUNS_ON does not declare OneEdgePerEndpointPair; a duplicate carrying another writer's stamp, or none, is invisible to assert-edges")
	}
}

// TestOneEdgePerEndpointPairStaysOffWhereStampsPartition pins the negative
// side: DEPENDS_ON and TARGETS_ENVIRONMENT are partitioned by evidence_source,
// so the flag must stay false there or the gate would report legitimate
// parallel edges from another writer as duplicates.
func TestOneEdgePerEndpointPairStaysOffWhereStampsPartition(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ family, edgeType string }{
		{family: "repo_dependency", edgeType: "DEPENDS_ON"},
		{family: "workload_dependency", edgeType: "DEPENDS_ON"},
		{family: "kubernetes_namespace_environment", edgeType: "TARGETS_ENVIRONMENT"},
	} {
		constraints, ok := MaterializedEdgeEndpointLabels(tc.family)
		if !ok {
			t.Fatalf("%s has no endpoint constraints", tc.family)
		}
		endpoint, ok := constraints[tc.edgeType]
		if !ok {
			t.Fatalf("%s has no %s constraint", tc.family, tc.edgeType)
		}
		if endpoint.OneEdgePerEndpointPair {
			t.Errorf("%s %s sets OneEdgePerEndpointPair; its writers are not declared to share one canonical edge per pair", tc.family, tc.edgeType)
		}
	}
}

// TestSyncsResourceEndpointLivesInKubernetesTopologyBridges pins the #13458
// contract move: SYNCS_RESOURCE is declared in kubernetes_topology_bridges
// (KubernetesGitOpsApplication -> KubernetesWorkload) and absent from
// kubernetes_topology_intra.
func TestSyncsResourceEndpointLivesInKubernetesTopologyBridges(t *testing.T) {
	t.Parallel()

	bridgeConstraints, ok := MaterializedEdgeEndpointLabels("kubernetes_topology_bridges")
	if !ok {
		t.Fatal("kubernetes_topology_bridges has no endpoint constraints")
	}
	ep, ok := bridgeConstraints["SYNCS_RESOURCE"]
	if !ok {
		t.Fatal("kubernetes_topology_bridges missing SYNCS_RESOURCE endpoint constraint")
	}
	if ep.FromLabel != "KubernetesGitOpsApplication" || ep.ToLabel != "KubernetesWorkload" {
		t.Fatalf("SYNCS_RESOURCE endpoints = (%q -> %q), want (KubernetesGitOpsApplication -> KubernetesWorkload)", ep.FromLabel, ep.ToLabel)
	}
	if intraConstraints, ok := MaterializedEdgeEndpointLabels("kubernetes_topology_intra"); ok {
		if _, found := intraConstraints["SYNCS_RESOURCE"]; found {
			t.Fatal("kubernetes_topology_intra must not declare SYNCS_RESOURCE after bridge move")
		}
	}
}
