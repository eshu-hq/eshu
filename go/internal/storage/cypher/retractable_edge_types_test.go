// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"reflect"
	"slices"
	"sort"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

func TestRetractableEdgeTypesAreSortedRegisteredAndDefensive(t *testing.T) {
	got := RetractableEdgeTypes()
	if len(got) == 0 {
		t.Fatal("RetractableEdgeTypes returned no edge types")
	}

	sorted := append([]string(nil), got...)
	sort.Strings(sorted)
	if !reflect.DeepEqual(got, sorted) {
		t.Fatalf("RetractableEdgeTypes not sorted:\n got %v\nwant %v", got, sorted)
	}

	seen := make(map[string]struct{}, len(got))
	for _, edgeType := range got {
		if !edgetype.IsRegistered(edgeType) {
			t.Fatalf("RetractableEdgeTypes includes unregistered edge type %q", edgeType)
		}
		if _, exists := seen[edgeType]; exists {
			t.Fatalf("RetractableEdgeTypes includes duplicate edge type %q", edgeType)
		}
		seen[edgeType] = struct{}{}
	}

	got[0] = "BROKEN"
	again := RetractableEdgeTypes()
	if again[0] == "BROKEN" {
		t.Fatal("RetractableEdgeTypes returned mutable backing storage")
	}
}

func TestRetractableEdgeTypesCoverStaticRetractFamilies(t *testing.T) {
	got := make(map[string]struct{})
	for _, edgeType := range RetractableEdgeTypes() {
		got[edgeType] = struct{}{}
	}

	for _, edgeType := range []edgetype.EdgeType{
		edgetype.MatchesState,
		edgetype.TracksState,
		edgetype.AppliedAs,
		edgetype.Calls,
		edgetype.Inherits,
		edgetype.Contains,
		edgetype.HelmValueReference,
		edgetype.DefinesJob,
		edgetype.AtlantisDependsOn,
		edgetype.Triggers,
		edgetype.ReferencesTable,
		edgetype.WritesTo,
		edgetype.RunsImage,
		edgetype.EvidencesRepositoryRelationship,
		edgetype.TargetsEnvironment,
		edgetype.CanPerform,
		edgetype.CanReachLaterally,
		edgetype.AllowsIngress,
		edgetype.TaintFlowsTo,
		edgetype.SecretsIamUsesServiceAccount,
		edgetype.InZone,
		edgetype.RoutesTo,
		edgetype.ExposedVia,
		edgetype.CanPerformBroad,
		edgetype.AppliedFromModule,
		edgetype.ReadsRemoteState,
		edgetype.ReadsCloudResource,
		edgetype.TagCorrelatedWith,
		edgetype.FrontedBy,
		edgetype.InvolvesResource,
		edgetype.Affects,
		edgetype.OwnsWorkload,
		edgetype.RoutesToService,
		edgetype.SelectsPod,
		edgetype.ScheduledOn,
		edgetype.MountsPVC,
		edgetype.UsesSecretRef,
		edgetype.MaterializesSecret,
		edgetype.SyncsResource,
		edgetype.BackedBy,
		edgetype.BindsLiveWorkload,
		edgetype.ReadsRemoteSecret,
		edgetype.DeploysFrom,
		edgetype.DerivedOwnedBy,
	} {
		if _, exists := got[string(edgeType)]; !exists {
			t.Fatalf("RetractableEdgeTypes missing %s", edgeType)
		}
	}
}

func TestRetractableNodeEntityLabelsIncludesDNSRecord(t *testing.T) {
	got := RetractableNodeEntityLabels()
	for _, label := range []string{
		"DNSRecord", "ToxicCombinationFinding", "CloudSecurityFinding",
		"KubernetesService", "KubernetesIngress", "KubernetesNode", "KubernetesPVC",
		"KubernetesSecret", "KubernetesExternalSecret", "KubernetesGatewayRoute", "KubernetesGitOpsApplication", "KubernetesCrossplaneResource",
	} {
		if !slices.Contains(got, label) {
			t.Fatalf("RetractableNodeEntityLabels missing %s", label)
		}
	}
	if !sort.StringsAreSorted(got) {
		t.Fatalf("RetractableNodeEntityLabels not sorted: %v", got)
	}
}

func TestRetractableSurfacesIncludeGeneratedCorrelationPackSurfaces(t *testing.T) {
	edges := RetractableEdgeTypes()
	for _, edgeType := range correlationPackRetractEdgeTypes {
		if !slices.Contains(edges, string(edgeType)) {
			t.Fatalf("RetractableEdgeTypes() missing generated pack edge type %q", edgeType)
		}
	}
	nodes := RetractableNodeEntityLabels()
	for _, label := range correlationPackRetractNodeLabels {
		if !slices.Contains(nodes, label) {
			t.Fatalf("RetractableNodeEntityLabels() missing generated pack node label %q", label)
		}
	}
	// Verify deduplication invariant on RetractableNodeEntityLabels.
	for i := 1; i < len(nodes); i++ {
		if nodes[i] == nodes[i-1] {
			t.Fatalf("RetractableNodeEntityLabels() contains duplicate %q", nodes[i])
		}
	}
}
