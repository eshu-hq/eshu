// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"slices"
	"sort"
	"testing"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	reducerregistry "github.com/eshu-hq/eshu/go/internal/reducer/registry"
)

func TestCanonicalWorkerLanesPartitionKnownDomains(t *testing.T) {
	t.Parallel()

	lanes := CanonicalWorkerLanes()
	wantNames := []string{
		WorkerLaneVulnImpact,
		WorkerLaneCodeSearch,
		WorkerLaneCloudInfra,
		WorkerLaneCorrelation,
	}
	wantCounts := map[string]int{
		WorkerLaneVulnImpact:  2,
		WorkerLaneCodeSearch:  16,
		WorkerLaneCloudInfra:  44,
		WorkerLaneCorrelation: 21,
	}
	if len(lanes) != len(wantNames) {
		t.Fatalf("len(CanonicalWorkerLanes()) = %d, want %d", len(lanes), len(wantNames))
	}

	seen := make(map[reducercontract.Domain]string, len(reducercontract.KnownDomains()))
	var union []reducercontract.Domain

	for i, lane := range lanes {
		if lane.Name != wantNames[i] {
			t.Fatalf("lanes[%d].Name = %q, want %q", i, lane.Name, wantNames[i])
		}
		if got, want := len(lane.Domains), wantCounts[lane.Name]; got != want {
			t.Fatalf("lane %q has %d domains, want %d", lane.Name, got, want)
		}
		if !slices.IsSorted(lane.Domains) {
			t.Fatalf("lane %q domains are not sorted lexicographically: %v", lane.Name, lane.Domains)
		}
		for _, domain := range lane.Domains {
			if err := domain.Validate(); err != nil {
				t.Fatalf("lane %q contains invalid domain %q: %v", lane.Name, domain, err)
			}
			if prev, dup := seen[domain]; dup {
				t.Fatalf("domain %q assigned to both %q and %q", domain, prev, lane.Name)
			}
			seen[domain] = lane.Name
			union = append(union, domain)
		}
	}

	sort.Slice(union, func(i, j int) bool { return union[i] < union[j] })
	known := reducercontract.KnownDomains()
	if !slices.Equal(union, known) {
		t.Fatalf("union(CanonicalWorkerLanes()) (%d domains) != reducercontract.KnownDomains() (%d domains)", len(union), len(known))
	}
	if len(known) != 83 {
		t.Fatalf("expected 83 known reducer domains, got %d; update CanonicalWorkerLanes when domains change", len(known))
	}
}

func TestCanonicalWorkerLanesCoverRegistryAndExcludeProjectionDomains(t *testing.T) {
	t.Parallel()

	lanes := CanonicalWorkerLanes()
	inLane := make(map[reducercontract.Domain]string, len(reducercontract.KnownDomains()))
	for _, lane := range lanes {
		for _, domain := range lane.Domains {
			inLane[domain] = lane.Name
		}
	}

	registry, err := reducerregistry.NewDefaultRegistry(reducerregistry.DefaultHandlers{})
	if err != nil {
		t.Fatalf("NewDefaultRegistry(DefaultHandlers{}) error = %v", err)
	}
	for _, def := range registry.Definitions() {
		if _, ok := inLane[def.Domain]; !ok {
			t.Fatalf("default registered domain %q is missing from CanonicalWorkerLanes()", def.Domain)
		}
	}

	for _, domain := range registrableReducerDomains() {
		if _, ok := inLane[domain]; !ok {
			t.Fatalf("registrable domain %q is missing from CanonicalWorkerLanes()", domain)
		}
	}

	for _, proj := range reducercontract.ProjectionDomains() {
		if laneName, overlap := inLane[proj]; overlap {
			t.Fatalf("projection domain %q must not appear in worker lane %q", proj, laneName)
		}
	}
	if laneName, overlap := inLane[reducercontract.DomainSearchVectorBuild]; overlap {
		t.Fatalf("search-vector domain %q must not appear in worker lane %q", reducercontract.DomainSearchVectorBuild, laneName)
	}
}

func TestCanonicalWorkerLanesReturnsDefensiveCopies(t *testing.T) {
	t.Parallel()

	first := CanonicalWorkerLanes()
	origName := first[0].Name
	origDomain := first[0].Domains[0]
	first[0].Name = "mutated"
	first[0].Domains[0] = "mutated_domain"

	second := CanonicalWorkerLanes()
	if second[0].Name != origName {
		t.Fatalf("CanonicalWorkerLanes()[0].Name mutated to %q, want %q", second[0].Name, origName)
	}
	if second[0].Domains[0] != origDomain {
		t.Fatalf("CanonicalWorkerLanes()[0].Domains[0] mutated to %q, want %q", second[0].Domains[0], origDomain)
	}
}

func TestCanonicalWorkerLanesIncludesKnownRulePackDomains(t *testing.T) {
	// Not t.Parallel(): mutates the process-wide rule-pack domain registry.
	const testDomain reducercontract.Domain = "test_canonical_lane_rule_pack"
	const wantLane = WorkerLaneCloudInfra

	unregister, err := contractdomain.RegisterRulePackDomain(testDomain, wantLane)
	if err != nil {
		t.Fatalf("RegisterRulePackDomain(%q, %q) error = %v", testDomain, wantLane, err)
	}
	t.Cleanup(unregister)

	lanes := CanonicalWorkerLanes()
	if len(lanes) == 0 {
		t.Fatal("CanonicalWorkerLanes() returned no lanes")
	}
	foundInWant := false
	for _, lane := range lanes {
		for _, d := range lane.Domains {
			if d != testDomain {
				continue
			}
			if lane.Name != wantLane {
				t.Fatalf("rule-pack domain %q assigned to lane %q, want %q", testDomain, lane.Name, wantLane)
			}
			foundInWant = true
		}
	}
	if !foundInWant {
		t.Fatalf("CanonicalWorkerLanes() missing dynamically registered rule-pack domain %q in lane %q", testDomain, wantLane)
	}
}
