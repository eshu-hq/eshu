// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// factKindRegistryFullFamily holds the family-level fields needed by the D1
// route-serves-data gate and the D2 per-kind consumer existence gate.
type factKindRegistryFullFamily struct {
	ReadSurface   string   `yaml:"read_surface"`
	ReducerDomain string   `yaml:"reducer_domain"`
	Kinds         []string `yaml:"kinds"`
}

// factKindRegistryFullFile is the complete family-level shape from
// specs/fact-kind-registry.v1.yaml — richer than factKindRegistryFamiliesFile
// because it includes reducer_domain and kinds, not only read_surface.
type factKindRegistryFullFile struct {
	Families map[string]factKindRegistryFullFamily `yaml:"families"`
}

// loadFactKindRegistryFull reads the full registry — every family's
// read_surface, reducer_domain, and kinds list — from the committed YAML file.
func loadFactKindRegistryFull(path string) (map[string]factKindRegistryFullFamily, error) {
	raw, err := os.ReadFile(path) // #nosec G304 — path is the committed specs/ file
	if err != nil {
		return nil, fmt.Errorf("read fact-kind registry %s: %w", path, err)
	}
	var parsed factKindRegistryFullFile
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("parse fact-kind registry %s: %w", path, err)
	}
	if len(parsed.Families) == 0 {
		return nil, fmt.Errorf("fact-kind registry %s: no families found", path)
	}
	out := make(map[string]factKindRegistryFullFamily, len(parsed.Families))
	for name, entry := range parsed.Families {
		out[name] = entry
	}
	return out, nil
}

// routeServesDataFindings walks a loaded registry and returns one message per
// family whose read_surface does not resolve to a route serving that family's
// reducer_domain. Families with no read surface, or the explicit "none"
// sentinel, are skipped.
//
// This is the D1 gate's whole decision, factored out so
// TestFactKindRegistryReadSurfacesServeConsistentData and the poisoned-file
// BITES proof in read_surface_domain_semantic_bites_test.go run the SAME code
// (#5480). Before the split, the BITES test called resolveRouteServesData
// directly: if this gate ever stopped asserting per family, that test stayed
// green and its claim to prove the gate became false. Now gutting the check
// here fails both.
func routeServesDataFindings(registry map[string]factKindRegistryFullFamily) []string {
	families := make([]string, 0, len(registry))
	for name := range registry {
		families = append(families, name)
	}
	sort.Strings(families)

	findings := make([]string, 0, len(families))
	for _, name := range families {
		entry := registry[name]
		rs := strings.TrimSpace(entry.ReadSurface)
		rd := strings.TrimSpace(entry.ReducerDomain)
		if rs == "" || rs == factKindReadSurfaceNone {
			continue // no read surface to check
		}
		if rd == "" {
			findings = append(findings, fmt.Sprintf("family %q has read_surface %q but no reducer_domain", name, rs))
			continue
		}
		if ok, reason := resolveRouteServesData(name, rd, rs); !ok {
			findings = append(findings, reason)
		}
	}
	return findings
}

// TestFactKindRegistryReadSurfacesServeConsistentData is the #5474 D1
// route-serves-data gate. It walks every family in
// specs/fact-kind-registry.v1.yaml and asserts that the route named by
// read_surface actually serves data from that family's reducer_domain —
// not merely that the route exists and is mounted (the #5359 gate), but
// that it serves the RIGHT data. This closes the #5480 defect class:
// a route can be live and mounted while serving data from an entirely
// different reducer domain (the kubernetes_live→cloud/resources mis-mapping).
//
// Scope: only the family-level read_surface field. read_surface_overrides
// are out of scope for v1; a family that uses overrides passes as long as
// its family-level route is consistent.
func TestFactKindRegistryReadSurfacesServeConsistentData(t *testing.T) {
	registry, err := loadFactKindRegistryFull(
		filepath.Join(readSurfaceGateSpecsDir(t), "fact-kind-registry.v1.yaml"),
	)
	if err != nil {
		t.Fatalf("loadFactKindRegistryFull: %v", err)
	}

	for _, finding := range routeServesDataFindings(registry) {
		t.Errorf("%s", finding)
	}
}

// TestRouteServesDataBITES_KubernetesLiveCloudResourcesMismatch is the #5474
// D1 BITES proof. It reproduces the #5480 defect class on purpose:
//
//  1. Baseline-green: kubernetes_live's real route
//     ("GET /api/v0/kubernetes/correlations") serves kubernetes_correlation
//     data — the gate PASSES.
//  2. Seeded-RED: re-point kubernetes_live at "GET /api/v0/cloud/resources"
//     — a live, mounted route that serves CloudResource nodes — and assert
//     the gate goes RED with a message naming BOTH fix paths.
//  3. Confirm the production backing map still includes
//     kubernetes_correlation (GREEN stays GREEN).
//
// Follows the baseline-green-then-break pattern from the #5359 BITES
// precedent (go/cmd/api/fact_kind_mounted_route_gate_test.go:59-91).
func TestRouteServesDataBITES_KubernetesLiveCloudResourcesMismatch(t *testing.T) {
	t.Parallel()

	const family = "kubernetes_live"
	const correctRoute = "GET /api/v0/kubernetes/correlations"
	const misroutedRoute = "GET /api/v0/cloud/resources"
	const reducerDomain = "kubernetes_correlation"

	// Phase 1: baseline-green — the real mapping is consistent.
	t.Run("baseline_green", func(t *testing.T) {
		ok, reason := resolveRouteServesData(family, reducerDomain, correctRoute)
		if !ok {
			t.Fatalf("BASELINE BROKEN: %s", reason)
		}
	})

	// Phase 2: seeded-RED — re-point kubernetes_live at cloud/resources.
	t.Run("seeded_red", func(t *testing.T) {
		ok, reason := resolveRouteServesData(family, reducerDomain, misroutedRoute)
		if ok {
			t.Fatalf("BITES FAILED: resolveRouteServesData(%q, %q, %q) returned true — the route serves CloudResource nodes, not kubernetes_correlation facts", family, reducerDomain, misroutedRoute)
		}
		if !strings.Contains(reason, "read_surface") || !strings.Contains(reason, "backing map") {
			t.Errorf("RED message does not name both fix paths — got: %s", reason)
		}
	})

	// Phase 3: production stays GREEN — the backing map's actual
	// kubernetes/correlations entry includes kubernetes_correlation.
	t.Run("production_green", func(t *testing.T) {
		backing, known := routeServesDataBackingMap[correctRoute]
		if !known {
			t.Fatalf("routeServesDataBackingMap is missing %q", correctRoute)
		}
		found := false
		for _, d := range backing.ServedDomains {
			if d == reducerDomain {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("routeServesDataBackingMap[%q].ServedDomains does not include %q", correctRoute, reducerDomain)
		}
	})
}

// TestRouteServesDataBackingMapStaleness asserts the forward and reverse
// coverage of routeServesDataBackingMap against the registry.
// Forward: every route used by a family must be in the backing map (fail closed).
// Reverse: every backing map entry must be used by at least one family (no stale entries).
func TestRouteServesDataBackingMapStaleness(t *testing.T) {
	registry, err := loadFactKindRegistryFull(
		filepath.Join(readSurfaceGateSpecsDir(t), "fact-kind-registry.v1.yaml"),
	)
	if err != nil {
		t.Fatalf("loadFactKindRegistryFull: %v", err)
	}

	usedRoutes := map[string]int{}
	for _, entry := range registry {
		rs := strings.TrimSpace(entry.ReadSurface)
		if rs == "" || rs == factKindReadSurfaceNone {
			continue
		}
		usedRoutes[rs]++
	}

	// Forward: every used route must be in the backing map.
	for route := range usedRoutes {
		if _, known := routeServesDataBackingMap[route]; !known {
			t.Errorf("route %q is used by %d families but is not in routeServesDataBackingMap — add it (fail closed)", route, usedRoutes[route])
		}
	}

	// Reverse: every backing-map entry must be used.
	for route := range routeServesDataBackingMap {
		if usedRoutes[route] == 0 {
			t.Errorf("routeServesDataBackingMap has a stale entry for route %q — no family uses this read_surface; remove it", route)
		}
	}
}

func TestRouteServesDataIncludesSecurityFindings(t *testing.T) {
	t.Parallel()

	const route = "GET /api/v0/security/findings"
	const domain = "cloud_security_finding_materialization"
	backing, ok := routeServesDataBackingMap[route]
	if !ok {
		t.Fatalf("routeServesDataBackingMap missing %q", route)
	}
	found := false
	for _, d := range backing.ServedDomains {
		if d == domain {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("routeServesDataBackingMap[%q].ServedDomains = %v, want %q", route, backing.ServedDomains, domain)
	}
	if _, ok := domainDataSignatures[domain]; !ok {
		t.Fatalf("domainDataSignatures missing %q", domain)
	}
}
