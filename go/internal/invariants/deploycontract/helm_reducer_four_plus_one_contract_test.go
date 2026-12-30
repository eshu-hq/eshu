// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deploycontract

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"gopkg.in/yaml.v3"
)

type reducerFourPlusOneValuesFile struct {
	ResolutionEngine struct {
		Enabled     bool `yaml:"enabled"`
		Replicas    int  `yaml:"replicas"`
		Maintenance struct {
			Enabled  bool `yaml:"enabled"`
			Replicas int  `yaml:"replicas"`
		} `yaml:"maintenance"`
		Lanes []struct {
			Name     string   `yaml:"name"`
			Replicas int      `yaml:"replicas"`
			Domains  []string `yaml:"domains"`
		} `yaml:"lanes"`
	} `yaml:"resolutionEngine"`
}

var reducerMaintenanceToggleEnvs = []string{
	"ESHU_REDUCER_MAINTENANCE_ENABLED",
	"ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED",
	"ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED",
	"ESHU_SECRET_LINES_REPAIR_ENABLED",
}

func reducerFourPlusOneValuesPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(deployCheckoutRoot(t), "helm", "eshu", "ci", "reducer-four-plus-one-lanes.values.yaml")
}

func resolutionEngineManifestsByKind(manifests []helmManifest, kind string) []helmManifest {
	var matched []helmManifest
	for _, manifest := range manifests {
		if manifest["kind"] != kind {
			continue
		}
		labels := helmMap(helmMap(manifest["metadata"])["labels"])
		if helmString(labels["app.kubernetes.io/component"]) == "resolution-engine" {
			matched = append(matched, manifest)
		}
	}
	return matched
}

func manifestReplicas(t *testing.T, manifest helmManifest) int {
	t.Helper()
	spec := helmMap(manifest["spec"])
	raw, ok := spec["replicas"]
	if !ok {
		t.Fatalf("manifest %s/%s missing spec.replicas", helmString(manifest["kind"]), helmString(helmMap(manifest["metadata"])["name"]))
	}
	return schemaBootstrapInt(raw)
}

func domainStrings(domains []reducercontract.Domain) []string {
	out := make([]string, len(domains))
	for i, domain := range domains {
		out[i] = string(domain)
	}
	return out
}

// TestHelmReducerDefaultSingleDeploymentBackwardCompatibility verifies that
// leaving resolutionEngine.lanes empty and resolutionEngine.maintenance.enabled
// false keeps rendering the single legacy eshu-resolution-engine Deployment
// with zero maintenance Deployment.
func TestHelmReducerDefaultSingleDeploymentBackwardCompatibility(t *testing.T) {
	t.Parallel()

	manifests := renderHelmChart(t)
	deployments := resolutionEngineManifestsByKind(manifests, "Deployment")
	if len(deployments) != 1 {
		t.Fatalf("default resolution-engine Deployment count = %d, want 1", len(deployments))
	}
	deploy := requireHelmManifest(t, manifests, "Deployment", "eshu-resolution-engine")
	if got := manifestReplicas(t, deploy); got != 1 {
		t.Fatalf("eshu-resolution-engine replicas = %d, want 1", got)
	}
	if helmManifestExists(manifests, "Deployment", "eshu-resolution-engine-maintenance") {
		t.Fatal("default render emitted eshu-resolution-engine-maintenance, want none")
	}
	defaultEnv := helmEnvByName(requireHelmContainer(t, deploy, "resolution-engine"))
	if _, ok := defaultEnv["ESHU_REDUCER_CLAIM_DOMAINS"]; ok {
		t.Fatal("default render must not set ESHU_REDUCER_CLAIM_DOMAINS")
	}
	if entry, ok := defaultEnv["ESHU_REDUCER_WORKERS"]; ok && entry["value"] == "0" {
		t.Fatal("default render must not pin ESHU_REDUCER_WORKERS=0")
	}
}

// TestHelmReducerFourPlusOneValuesParityWithCanonicalLanes enforces 1:1 parity
// between reducer.CanonicalWorkerLanes() (all KnownDomains()) and the pinned
// eshu-deploy ci/reducer-four-plus-one-lanes.values.yaml overlay.
func TestHelmReducerFourPlusOneValuesParityWithCanonicalLanes(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(reducerFourPlusOneValuesPath(t))
	if err != nil {
		t.Fatalf("read reducer 4+1 values file: %v", err)
	}
	var values reducerFourPlusOneValuesFile
	if err := yaml.Unmarshal(raw, &values); err != nil {
		t.Fatalf("unmarshal reducer 4+1 values file: %v", err)
	}

	if !values.ResolutionEngine.Enabled {
		t.Fatal("resolutionEngine.enabled = false, want true")
	}
	if !values.ResolutionEngine.Maintenance.Enabled {
		t.Fatal("resolutionEngine.maintenance.enabled = false, want true")
	}
	if values.ResolutionEngine.Maintenance.Replicas != 1 {
		t.Fatalf("resolutionEngine.maintenance.replicas = %d, want 1", values.ResolutionEngine.Maintenance.Replicas)
	}

	canonical := reducer.CanonicalWorkerLanes()
	if len(values.ResolutionEngine.Lanes) != len(canonical) {
		t.Fatalf("helm lane count = %d, want %d", len(values.ResolutionEngine.Lanes), len(canonical))
	}

	seen := make(map[string]string)
	for i, wantLane := range canonical {
		gotLane := values.ResolutionEngine.Lanes[i]
		if gotLane.Name != wantLane.Name {
			t.Fatalf("lane[%d].name = %q, want %q", i, gotLane.Name, wantLane.Name)
		}
		if !slices.IsSorted(gotLane.Domains) {
			t.Fatalf("lane %q domains are not sorted", gotLane.Name)
		}
		wantDomains := domainStrings(wantLane.Domains)
		if !stringSlicesEqual(gotLane.Domains, wantDomains) {
			t.Fatalf("lane %q domains mismatch:\ngot:  %v\nwant: %v", gotLane.Name, gotLane.Domains, wantDomains)
		}
		for _, domain := range gotLane.Domains {
			if prev, dup := seen[domain]; dup {
				t.Fatalf("domain %q assigned to both %q and %q", domain, prev, gotLane.Name)
			}
			seen[domain] = gotLane.Name
		}
	}

	known := domainStrings(reducercontract.KnownDomains())
	slices.Sort(known)
	union := make([]string, 0, len(seen))
	for domain := range seen {
		union = append(union, domain)
	}
	slices.Sort(union)
	if !stringSlicesEqual(union, known) {
		t.Fatalf("helm lane domain union count=%d does not match KnownDomains count=%d", len(union), len(known))
	}
}

// TestHelmReducerFourPlusOneRenderedTopology proves rendering the chart with
// ci/reducer-four-plus-one-lanes.values.yaml produces 4 stateless worker
// Deployments, 1 singleton maintenance Deployment, and 5 isolated metrics
// Services with the expected claim-domain and maintenance-toggle env pins.
func TestHelmReducerFourPlusOneRenderedTopology(t *testing.T) {
	t.Parallel()

	manifests := renderHelmChart(t, "-f", reducerFourPlusOneValuesPath(t))

	if helmManifestExists(manifests, "Deployment", "eshu-resolution-engine") {
		t.Fatal("4+1 render emitted legacy single Deployment eshu-resolution-engine")
	}
	if helmManifestExists(manifests, "Service", "eshu-resolution-engine-metrics") {
		t.Fatal("4+1 render emitted legacy Service eshu-resolution-engine-metrics")
	}

	canonical := reducer.CanonicalWorkerLanes()
	deployments := resolutionEngineManifestsByKind(manifests, "Deployment")
	if got, want := len(deployments), len(canonical)+1; got != want {
		t.Fatalf("resolution-engine Deployment count = %d, want %d", got, want)
	}
	services := resolutionEngineManifestsByKind(manifests, "Service")
	if got, want := len(services), len(canonical)+1; got != want {
		t.Fatalf("resolution-engine metrics Service count = %d, want %d", got, want)
	}

	for _, lane := range canonical {
		deployName := "eshu-resolution-engine-" + lane.Name
		deploy := requireHelmManifest(t, manifests, "Deployment", deployName)
		if got := manifestReplicas(t, deploy); got != 1 {
			t.Fatalf("%s replicas = %d, want 1", deployName, got)
		}
		labels := helmMap(helmMap(deploy["metadata"])["labels"])
		if got := helmString(labels["eshu.io/reducer-lane"]); got != lane.Name {
			t.Fatalf("%s label eshu.io/reducer-lane = %q, want %q", deployName, got, lane.Name)
		}

		env := helmEnvByName(requireHelmContainer(t, deploy, "resolution-engine"))
		wantClaimDomains := strings.Join(domainStrings(lane.Domains), ",")
		assertHelmLiteralEnv(t, env, "ESHU_REDUCER_CLAIM_DOMAINS", wantClaimDomains)
		for _, toggle := range reducerMaintenanceToggleEnvs {
			assertHelmLiteralEnv(t, env, toggle, "false")
		}
		if entry, ok := env["ESHU_REDUCER_WORKERS"]; ok && entry["value"] == "0" {
			t.Fatalf("%s pinned ESHU_REDUCER_WORKERS=0 on worker lane", deployName)
		}

		svcName := deployName + "-metrics"
		svc := requireHelmManifest(t, manifests, "Service", svcName)
		selector := helmMap(helmMap(svc["spec"])["selector"])
		if got := helmString(selector["eshu.io/reducer-lane"]); got != lane.Name {
			t.Fatalf("%s selector eshu.io/reducer-lane = %q, want %q", svcName, got, lane.Name)
		}
	}

	maintDeploy := requireHelmManifest(t, manifests, "Deployment", "eshu-resolution-engine-maintenance")
	if got := manifestReplicas(t, maintDeploy); got != 1 {
		t.Fatalf("eshu-resolution-engine-maintenance replicas = %d, want 1", got)
	}
	maintLabels := helmMap(helmMap(maintDeploy["metadata"])["labels"])
	if got := helmString(maintLabels["eshu.io/reducer-lane"]); got != "maintenance" {
		t.Fatalf("maintenance label eshu.io/reducer-lane = %q, want %q", got, "maintenance")
	}

	maintEnv := helmEnvByName(requireHelmContainer(t, maintDeploy, "resolution-engine"))
	assertHelmLiteralEnv(t, maintEnv, "ESHU_REDUCER_WORKERS", "0")
	for _, toggle := range reducerMaintenanceToggleEnvs {
		assertHelmLiteralEnv(t, maintEnv, toggle, "true")
	}
	if _, ok := maintEnv["ESHU_REDUCER_CLAIM_DOMAINS"]; ok {
		t.Fatal("eshu-resolution-engine-maintenance must not set ESHU_REDUCER_CLAIM_DOMAINS")
	}

	maintSvc := requireHelmManifest(t, manifests, "Service", "eshu-resolution-engine-maintenance-metrics")
	maintSelector := helmMap(helmMap(maintSvc["spec"])["selector"])
	if got := helmString(maintSelector["eshu.io/reducer-lane"]); got != "maintenance" {
		t.Fatalf("maintenance metrics selector eshu.io/reducer-lane = %q, want %q", got, "maintenance")
	}
}

// TestHelmReducerFourPlusOneWorkerLaneScaleAndIsolatedConnectionTuning proves
// scaling one worker lane and overriding its connectionTuning isolates pool
// env vars per lane while keeping the maintenance Deployment singleton.
func TestHelmReducerFourPlusOneWorkerLaneScaleAndIsolatedConnectionTuning(t *testing.T) {
	t.Parallel()

	manifests := renderHelmChart(t,
		"-f", reducerFourPlusOneValuesPath(t),
		"--set-string", "resolutionEngine.connectionTuning.postgres.maxOpenConns=8",
		"--set", "resolutionEngine.lanes[0].replicas=3",
		"--set-string", "resolutionEngine.lanes[0].connectionTuning.postgres.maxOpenConns=12",
		"--set-string", "resolutionEngine.lanes[0].connectionTuning.postgres.maxIdleConns=6",
		"--set-string", "resolutionEngine.lanes[0].connectionTuning.neo4j.maxConnectionPoolSize=24",
		"--set-string", "resolutionEngine.maintenance.connectionTuning.postgres.maxOpenConns=4",
	)

	scaledName := "eshu-resolution-engine-" + reducer.WorkerLaneVulnImpact
	scaledDeploy := requireHelmManifest(t, manifests, "Deployment", scaledName)
	if got := manifestReplicas(t, scaledDeploy); got != 3 {
		t.Fatalf("%s replicas = %d, want 3", scaledName, got)
	}
	scaledEnv := helmEnvByName(requireHelmContainer(t, scaledDeploy, "resolution-engine"))
	canonical := reducer.CanonicalWorkerLanes()
	assertHelmLiteralEnv(t, scaledEnv, "ESHU_REDUCER_CLAIM_DOMAINS", strings.Join(domainStrings(canonical[0].Domains), ","))
	assertHelmLiteralEnv(t, scaledEnv, "ESHU_POSTGRES_MAX_OPEN_CONNS", "12")
	assertHelmLiteralEnv(t, scaledEnv, "ESHU_POSTGRES_MAX_IDLE_CONNS", "6")
	assertHelmLiteralEnv(t, scaledEnv, "ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE", "24")

	for _, laneName := range []string{
		reducer.WorkerLaneCodeSearch,
		reducer.WorkerLaneCloudInfra,
		reducer.WorkerLaneCorrelation,
	} {
		deployName := "eshu-resolution-engine-" + laneName
		deploy := requireHelmManifest(t, manifests, "Deployment", deployName)
		if got := manifestReplicas(t, deploy); got != 1 {
			t.Fatalf("%s replicas = %d, want 1", deployName, got)
		}
		env := helmEnvByName(requireHelmContainer(t, deploy, "resolution-engine"))
		assertHelmLiteralEnv(t, env, "ESHU_POSTGRES_MAX_OPEN_CONNS", "8")
		if _, ok := env["ESHU_POSTGRES_MAX_IDLE_CONNS"]; ok {
			t.Fatalf("%s leaked lane[0] ESHU_POSTGRES_MAX_IDLE_CONNS", deployName)
		}
		if _, ok := env["ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE"]; ok {
			t.Fatalf("%s leaked lane[0] ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE", deployName)
		}
	}

	maintDeploy := requireHelmManifest(t, manifests, "Deployment", "eshu-resolution-engine-maintenance")
	if got := manifestReplicas(t, maintDeploy); got != 1 {
		t.Fatalf("eshu-resolution-engine-maintenance replicas = %d, want 1", got)
	}
	maintEnv := helmEnvByName(requireHelmContainer(t, maintDeploy, "resolution-engine"))
	assertHelmLiteralEnv(t, maintEnv, "ESHU_REDUCER_WORKERS", "0")
	assertHelmLiteralEnv(t, maintEnv, "ESHU_POSTGRES_MAX_OPEN_CONNS", "4")
	if _, ok := maintEnv["ESHU_POSTGRES_MAX_IDLE_CONNS"]; ok {
		t.Fatal("maintenance Deployment leaked lane[0] ESHU_POSTGRES_MAX_IDLE_CONNS")
	}
	if _, ok := maintEnv["ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE"]; ok {
		t.Fatal("maintenance Deployment leaked lane[0] ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE")
	}
	if _, ok := maintEnv["ESHU_REDUCER_CLAIM_DOMAINS"]; ok {
		t.Fatal("maintenance Deployment must not set ESHU_REDUCER_CLAIM_DOMAINS")
	}
}
