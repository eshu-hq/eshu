// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import "testing"

func TestAnnotateAppliesOverlay(t *testing.T) {
	t.Parallel()
	// Pick a real overlay entry dynamically so the test is robust to curated
	// annotation changes. find_symbol is present in sampleInventory and must
	// appear in the overlay; read its expected values directly from annotations()
	// rather than hard-coding them.
	const probe = "find_symbol"
	overlay := annotations()
	want, ok := overlay[probe]
	if !ok {
		t.Fatalf("annotations() is missing %q; update annotations_tools.go", probe)
	}
	cat, err := Parse([]byte(sampleInventory))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cat.Annotate()
	for _, e := range cat.Entries() {
		if e.Name == probe {
			if e.Backend != want.Backend {
				t.Fatalf("%s backend = %q, want %q (from overlay)", probe, e.Backend, want.Backend)
			}
			if e.Cost != want.Cost {
				t.Fatalf("%s cost = %q, want %q (from overlay)", probe, e.Cost, want.Cost)
			}
			return
		}
	}
	t.Fatalf("%q entry not found in parsed catalog", probe)
}

func TestUnannotatedReportsMissingOverlay(t *testing.T) {
	t.Parallel()
	// An implemented surface with no overlay entry must be reported.
	inv := `{"version":"v1","surfaces":[
		{"category":"mcp_tool","name":"surface_without_annotation","readiness":"implemented"}
	]}`
	cat, err := Parse([]byte(inv))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cat.Annotate()
	missing := cat.Unannotated()
	if len(missing) != 1 || missing[0] != "surface_without_annotation" {
		t.Fatalf("Unannotated() = %v, want [surface_without_annotation]", missing)
	}
}

func TestAnnotationOverlayHasNoUnknownBackends(t *testing.T) {
	t.Parallel()
	for name, a := range annotations() {
		if a.Backend == BackendUnknown || a.Backend == "" {
			t.Fatalf("overlay entry %q has invalid backend %q", name, a.Backend)
		}
		switch a.Cost {
		case CostLow, CostModerate, CostHigh:
		default:
			t.Fatalf("overlay entry %q has invalid cost %q", name, a.Cost)
		}
	}
}

func TestRouteAnnotationsClassifyGraphAndRelationshipReads(t *testing.T) {
	t.Parallel()

	overlay := askRouteAnnotations()
	tests := []struct {
		name    string
		backend Backend
		cost    CostClass
	}{
		{name: "GET /api/v0/graph/entities", backend: BackendNornicDB, cost: CostModerate},
		{name: "GET /api/v0/package-registry/dependency-chains", backend: BackendBoth, cost: CostModerate},
		{name: "POST /api/v0/relationships/catalog", backend: BackendNornicDB, cost: CostModerate},
		{name: "POST /api/v0/relationships/edges", backend: BackendNornicDB, cost: CostModerate},
		{name: "GET /api/v0/replatforming/posture", backend: BackendNornicDB, cost: CostHigh},
		{name: "GET /api/v0/replatforming/rogue-resources", backend: BackendNornicDB, cost: CostModerate},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := overlay[tt.name]
			if !ok {
				t.Fatalf("route annotation missing")
			}
			if got.Backend != tt.backend {
				t.Fatalf("backend = %q, want %q", got.Backend, tt.backend)
			}
			if got.Cost != tt.cost {
				t.Fatalf("cost = %q, want %q", got.Cost, tt.cost)
			}
		})
	}
}

func TestCloudAndIaCResourceAnnotationsAndIntents(t *testing.T) {
	t.Parallel()

	routes := askRouteAnnotations()
	summaryRoute, ok := routes["GET /api/v0/cloud/resources/summary"]
	if !ok {
		t.Fatal("route annotation missing for GET /api/v0/cloud/resources/summary")
	}
	if summaryRoute.Backend != BackendPostgres || summaryRoute.Cost != CostLow {
		t.Fatalf("GET /api/v0/cloud/resources/summary = %+v, want postgres/low", summaryRoute)
	}
	typesRoute, ok := routes["GET /api/v0/cloud/resource-types"]
	if !ok {
		t.Fatal("route annotation missing for GET /api/v0/cloud/resource-types")
	}
	if typesRoute.Backend != BackendBoth || typesRoute.Cost != CostModerate {
		t.Fatalf("GET /api/v0/cloud/resource-types = %+v, want both/moderate", typesRoute)
	}
	relRoute, ok := routes["GET /api/v0/cloud/resources/{id}/relationships"]
	if !ok {
		t.Fatal("route annotation missing for GET /api/v0/cloud/resources/{id}/relationships")
	}
	if relRoute.Backend != BackendNornicDB || relRoute.Cost != CostModerate {
		t.Fatalf("GET /api/v0/cloud/resources/{id}/relationships = %+v, want nornicdb/moderate", relRoute)
	}

	all := annotations()
	intentMap := iacDriftToolIntents()
	for _, toolName := range []string{"list_cloud_resources", "count_cloud_resources", "list_cloud_resource_types", "list_cloud_resource_relationships", "list_iac_resources"} {
		entry, ok := all[toolName]
		if !ok {
			t.Fatalf("tool annotation missing for %q", toolName)
		}
		if entry.Backend == BackendUnknown || entry.Backend == "" {
			t.Fatalf("tool %q has invalid backend %q", toolName, entry.Backend)
		}
		if len(intentMap[toolName].phrases) == 0 {
			t.Fatalf("tool %q missing router intent phrases for find_tool discoverability", toolName)
		}
	}
}

func TestRouteAndToolAnnotationsCoverDNSRecords(t *testing.T) {
	t.Parallel()

	routeOverlay := askRouteAnnotations()
	routeGot, ok := routeOverlay["GET /api/v0/cloud/dns-records"]
	if !ok {
		t.Fatal("askRouteAnnotations missing GET /api/v0/cloud/dns-records")
	}
	if routeGot.Backend != BackendPostgres || routeGot.Cost != CostModerate {
		t.Fatalf("GET /api/v0/cloud/dns-records annotation = %+v, want BackendPostgres/CostModerate", routeGot)
	}

	toolOverlay := annotations()
	toolGot, ok := toolOverlay["list_dns_records"]
	if !ok {
		t.Fatal("annotations missing list_dns_records")
	}
	if toolGot.Backend != BackendPostgres || toolGot.Cost != CostModerate {
		t.Fatalf("list_dns_records annotation = %+v, want BackendPostgres/CostModerate", toolGot)
	}

	intent, ok := iacDriftToolIntents()["list_dns_records"]
	if !ok || len(intent.phrases) == 0 {
		t.Fatal("iacDriftToolIntents missing list_dns_records phrases")
	}
}

func TestRouteAndToolAnnotationsCoverDeploymentConfigInventory(t *testing.T) {
	t.Parallel()

	routeOverlay := askRouteAnnotations()
	routeGot, ok := routeOverlay["POST /api/v0/deployment-config/query"]
	if !ok {
		t.Fatal("askRouteAnnotations missing POST /api/v0/deployment-config/query")
	}
	if routeGot.Backend != BackendBoth || routeGot.Cost != CostModerate {
		t.Fatalf("POST /api/v0/deployment-config/query annotation = %+v, want BackendBoth/CostModerate", routeGot)
	}

	toolOverlay := annotations()
	toolGot, ok := toolOverlay["list_deployment_config_inventory"]
	if !ok {
		t.Fatal("annotations missing list_deployment_config_inventory")
	}
	if toolGot.Backend != BackendBoth || toolGot.Cost != CostModerate {
		t.Fatalf("list_deployment_config_inventory annotation = %+v, want BackendBoth/CostModerate", toolGot)
	}

	intent, ok := codeToolIntents()["list_deployment_config_inventory"]
	if !ok || len(intent.phrases) == 0 {
		t.Fatal("codeToolIntents missing list_deployment_config_inventory phrases")
	}
}

func TestRouteAndToolAnnotationsCoverDeployedInfrastructure(t *testing.T) {
	t.Parallel()

	routeOverlay := askRouteAnnotations()
	routeGot, ok := routeOverlay["GET /api/v0/repositories/{repo_id}/deployed-infrastructure"]
	if !ok {
		t.Fatal("askRouteAnnotations missing GET /api/v0/repositories/{repo_id}/deployed-infrastructure")
	}
	if routeGot.Backend != BackendNornicDB || routeGot.Cost != CostModerate {
		t.Fatalf("GET /api/v0/repositories/{repo_id}/deployed-infrastructure annotation = %+v, want BackendNornicDB/CostModerate", routeGot)
	}

	toolOverlay := annotations()
	toolGot, ok := toolOverlay["trace_repo_to_infrastructure"]
	if !ok {
		t.Fatal("annotations missing trace_repo_to_infrastructure")
	}
	if toolGot.Backend != BackendNornicDB || toolGot.Cost != CostModerate {
		t.Fatalf("trace_repo_to_infrastructure annotation = %+v, want BackendNornicDB/CostModerate", toolGot)
	}

	intent, ok := repoServiceToolIntents()["trace_repo_to_infrastructure"]
	if !ok || len(intent.phrases) == 0 {
		t.Fatal("repoServiceToolIntents missing trace_repo_to_infrastructure phrases")
	}

	var foundInFamily bool
	for _, fam := range toolFamilies() {
		if fam.Name != "repository-overview" {
			continue
		}
		for _, member := range fam.Members {
			if member == "trace_repo_to_infrastructure" {
				foundInFamily = true
				break
			}
		}
	}
	if !foundInFamily {
		t.Fatal("repository-overview family missing trace_repo_to_infrastructure")
	}
}

func TestRouteAndToolAnnotationsCoverHostSecurityAndBlastRadius(t *testing.T) {
	t.Parallel()

	routeOverlay := askRouteAnnotations()
	for _, route := range []string{
		"GET /api/v0/security/cve/{cve_id}/correlation",
		"GET /api/v0/security/edge/cloudflare",
		"GET /api/v0/security/findings",
		"GET /api/v0/security/findings/coverage",
		"GET /api/v0/security/findings/summary",
		"GET /api/v0/security/network/security-groups",
		"GET /api/v0/cloud/security-groups/rules",
		"GET /api/v0/security/posture",
		"GET /api/v0/security/remediation/resources",
		"GET /api/v0/security/remediation/top-actions",
		"GET /api/v0/security/toxic-combinations",
		"POST /api/v0/impact/host-blast-radius",
	} {
		if _, ok := routeOverlay[route]; !ok {
			t.Fatalf("askRouteAnnotations missing %s", route)
		}
	}

	toolOverlay := annotations()
	for _, tool := range []string{"list_toxic_exposure_combinations", "investigate_host_blast_radius"} {
		if _, ok := toolOverlay[tool]; !ok {
			t.Fatalf("annotations missing %s", tool)
		}
		if _, ok := iacDriftToolIntents()[tool]; !ok {
			t.Fatalf("iacDriftToolIntents missing %s phrases", tool)
		}
	}
}

func TestKubernetesLiveAnnotationsAndIntents(t *testing.T) {
	t.Parallel()

	routes := askRouteAnnotations()
	for route, want := range map[string]Backend{
		"GET /api/v0/kubernetes/resources":            BackendPostgres,
		"GET /api/v0/kubernetes/resources/summary":    BackendPostgres,
		"GET /api/v0/kubernetes/topology/{object_id}": BackendBoth,
	} {
		got, ok := routes[route]
		if !ok || got.Backend != want {
			t.Fatalf("route annotation %s = %+v (present %v), want backend %q", route, got, ok, want)
		}
	}
	all := annotations()
	intentMap := iacDriftToolIntents()
	for _, toolName := range []string{"list_kubernetes_resources", "count_kubernetes_resources", "get_kubernetes_topology"} {
		if entry, ok := all[toolName]; !ok || entry.Backend == BackendUnknown || entry.Backend == "" {
			t.Fatalf("tool annotation for %q = %+v (present %v), want a known backend", toolName, entry, ok)
		}
		if len(intentMap[toolName].phrases) == 0 {
			t.Fatalf("tool %q missing router intent phrases", toolName)
		}
	}
}

func TestObservabilityAssetsAndIncidentFleetAnnotationsAndIntents(t *testing.T) {
	t.Parallel()

	routes := askRouteAnnotations()
	for route, want := range map[string]Backend{
		"GET /api/v0/observability/dashboards":      BackendPostgres,
		"GET /api/v0/observability/rules":           BackendPostgres,
		"GET /api/v0/observability/signals":         BackendPostgres,
		"GET /api/v0/incidents":                     BackendPostgres,
		"GET /api/v0/incidents/services":            BackendPostgres,
		"GET /api/v0/incidents/escalation-policies": BackendPostgres,
		"GET /api/v0/incidents/oncall":              BackendPostgres,
	} {
		got, ok := routes[route]
		if !ok || got.Backend != want {
			t.Fatalf("route annotation %s = %+v (present %v), want backend %q", route, got, ok, want)
		}
	}

	all := annotations()
	intentMap := iacDriftToolIntents()
	for _, toolName := range []string{
		"list_observability_dashboards",
		"list_observability_rules",
		"list_observability_signals",
		"list_incidents",
		"list_pagerduty_services",
		"list_escalation_policies",
		"get_oncall_schedule",
	} {
		if entry, ok := all[toolName]; !ok || entry.Backend == BackendUnknown || entry.Backend == "" {
			t.Fatalf("tool annotation for %q = %+v (present %v), want a known backend", toolName, entry, ok)
		}
		if len(intentMap[toolName].phrases) < 3 {
			t.Fatalf("tool %q has %d router intent phrases, want at least 3", toolName, len(intentMap[toolName].phrases))
		}
	}
}

func TestComputePostureProgressTrustedAdvisorAndSSMSummaryAnnotations(t *testing.T) {
	t.Parallel()

	routes := askRouteAnnotations()
	for _, route := range []string{
		"GET /api/v0/security/compute-posture/summary",
		"GET /api/v0/security/compute-posture",
		"GET /api/v0/security/remediation/progress",
		"GET /api/v0/security/trusted-advisor/checks/summary",
		"GET /api/v0/security/trusted-advisor/checks",
		"GET /api/v0/security/trusted-advisor/resources",
		"GET /api/v0/security/cloudtrail/activity",
		"GET /api/v0/cloud/ssm-host-inventory/summary",
	} {
		got, ok := routes[route]
		if !ok || got.Backend == BackendUnknown || got.Backend == "" {
			t.Fatalf("route annotation %s = %+v (present %v), want known backend", route, got, ok)
		}
	}

	all := annotations()
	intentMap := iacDriftToolIntents()
	for _, toolName := range []string{
		"count_compute_posture",
		"list_compute_posture",
		"get_security_remediation_progress",
		"count_trusted_advisor_checks",
		"list_trusted_advisor_checks",
		"list_trusted_advisor_resources",
		"count_ssm_host_inventory",
	} {
		if entry, ok := all[toolName]; !ok || entry.Backend == BackendUnknown || entry.Backend == "" {
			t.Fatalf("tool annotation for %q = %+v (present %v), want known backend", toolName, entry, ok)
		}
		if len(intentMap[toolName].phrases) == 0 {
			t.Fatalf("tool %q missing router intent phrases", toolName)
		}
	}
}
