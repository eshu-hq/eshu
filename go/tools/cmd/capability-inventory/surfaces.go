// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	capabilitycatalog "github.com/eshu-hq/eshu/go/internal/conformance/catalog"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	"github.com/eshu-hq/eshu/go/internal/facts/semantic"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/runtime/apicontract/toolcatalog"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

const defaultSurfaceArtifactOut = "../internal/conformance/catalog/data/surface-inventory.generated.json"

// liveSurfaces enumerates every platform surface from live code, specs, and the
// source tree rooted at root (the repository root). The collector, reducer
// domain, and MCP tool sets come from in-code registries; command binaries are
// read from the source tree; API routes are fetched from the
// OpenAPI document the eshu-api surface serves (see openapi_source.go). The
// satellite route requires RequireAuth, so the fetch carries the
// admin/all-scope bearer token alongside the satellite base URL. This is the
// authoritative live set the surface inventory drift gate reconciles against,
// so a surface added or removed in code without updating the committed
// artifact is caught. Console pages are no longer enumerated here: the
// console was extracted to the eshu-console repository (eshu-hq/eshu-console),
// so core carries no console_page surfaces.
func liveSurfaces(root string, client *http.Client, apiBaseURL, apiToken string) (capabilitycatalog.LiveSurfaces, error) {
	commands, err := enumerateAllCommandBinaries(root)
	if err != nil {
		return capabilitycatalog.LiveSurfaces{}, err
	}
	routes, err := enumerateAPIRoutes(client, apiBaseURL, apiToken)
	if err != nil {
		return capabilitycatalog.LiveSurfaces{}, err
	}

	surfaces := map[capabilitycatalog.SurfaceCategory][]string{
		capabilitycatalog.SurfaceCommand:       commands,
		capabilitycatalog.SurfaceCollector:     enumerateCollectors(),
		capabilitycatalog.SurfaceReducerDomain: enumerateReducerDomains(),
		capabilitycatalog.SurfaceAPIRoute:      routes,
		capabilitycatalog.SurfaceMCPTool:       enumerateMCPTools(),
	}
	return capabilitycatalog.LiveSurfaces{
		Surfaces:           surfaces,
		CollectorFactKinds: collectorFactKinds(),
	}, nil
}

// enumerateAllCommandBinaries returns the command binary names under both
// go/cmd (runtime binaries) and go/tools/cmd (nested tools module gates and
// fixtures, #13507), sorted and deduplicated.
func enumerateAllCommandBinaries(root string) ([]string, error) {
	var all []string
	for _, dir := range []string{
		filepath.Join(root, "go", "cmd"),
		filepath.Join(root, "go", "tools", "cmd"),
	} {
		names, err := enumerateCommandBinaries(dir)
		if err != nil {
			return nil, err
		}
		all = append(all, names...)
	}
	sort.Strings(all)
	return slices.Compact(all), nil
}

// enumerateCommandBinaries returns the command binary names under go/cmd: one
// per subdirectory. Non-directory entries (such as the package README) are
// skipped.
func enumerateCommandBinaries(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read commands dir %s: %w", dir, err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// enumerateAPIRoutes fetches the OpenAPI document the eshu-api surface
// serves (see openapi_source.go) and returns one surface per method+path
// operation (for example "GET /api/v0/capabilities"). Recording the method,
// not just the path key, means adding a second operation such as
// "POST /api/v0/foo" beside an existing "GET /api/v0/foo" changes the
// inventory, so method-level API surface changes cannot bypass the drift
// gate. The served document is the single declaration of the HTTP surface.
// The satellite serves its liveness probe outside the assembled document
// (mux-level, dest-owned shape, like the doc-UI shells), so GET /health is
// carried explicitly here: the pre-satellite inventory tracked it from the
// core document, and the drift gate requires the re-pointed source to stay
// a superset, never fewer routes.
func enumerateAPIRoutes(client *http.Client, apiBaseURL, apiToken string) ([]string, error) {
	document, err := fetchSatelliteOpenAPISpec(client, apiBaseURL, apiToken)
	if err != nil {
		return nil, err
	}
	routes := openAPIRoutes(document)
	routes = append(routes, "GET /health")
	sort.Strings(routes)
	return compactStrings(routes), nil
}

// compactStrings drops adjacent duplicates from a sorted slice, keeping the
// inventory a set: the explicit liveness-probe entry must not double when a
// served document carries it as a path.
func compactStrings(names []string) []string {
	if len(names) == 0 {
		return names
	}
	out := names[:1]
	for _, name := range names[1:] {
		if name != out[len(out)-1] {
			out = append(out, name)
		}
	}
	return out
}

// enumerateCollectors returns every collector family from the scope registry.
func enumerateCollectors() []string {
	kinds := scope.AllCollectorKinds()
	names := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		names = append(names, string(kind))
	}
	sort.Strings(names)
	return names
}

// enumerateReducerDomains returns every reducer domain from the domain registry.
func enumerateReducerDomains() []string {
	domains := reducer.AllDomains()
	names := make([]string, 0, len(domains))
	for _, domain := range domains {
		names = append(names, string(domain))
	}
	sort.Strings(names)
	return names
}

// enumerateMCPTools returns every read-only MCP tool name from the registry.
func enumerateMCPTools() []string {
	tools := toolcatalog.ReadOnlyTools()
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	return names
}

// collectorFactKinds maps each first-party collector kind to the core fact
// families it can emit. capabilitycatalog reconciles this live map against the
// surface-inventory overlay so a newly registered fact kind cannot ship without
// source-to-read-surface provenance.
func collectorFactKinds() map[string][]string {
	return map[string][]string{
		string(scope.CollectorGit): appendFactKinds(
			docs.FactKinds(),
			facts.ServiceCatalogFactKinds(),
		),
		string(scope.CollectorAWS): appendFactKinds(
			cloud.AWSFactKinds(),
			cloud.EC2InstancePostureFactKinds(),
			cloud.RDSPostureFactKinds(),
			cloud.S3BucketPostureFactKinds(),
			cloud.S3ExternalPrincipalGrantFactKinds(),
			filterFactKinds(factsidentity.SecretsIAMFactKinds(), "aws_", "eks_"),
		),
		string(scope.CollectorAzure):      cloud.AzureFactKinds(),
		string(scope.CollectorCloudflare): cloud.CloudflareFactKinds(),
		string(scope.CollectorGCP): appendFactKinds(
			cloud.GCPFactKinds(),
			filterFactKinds(factsidentity.SecretsIAMFactKinds(), "gcp_"),
		),
		string(scope.CollectorTerraformState):            cloud.TerraformStateFactKinds(),
		string(scope.CollectorDocumentation):             docs.FactKinds(),
		string(scope.CollectorOCIRegistry):               chain.OCIRegistryFactKinds(),
		string(scope.CollectorPackageRegistry):           chain.PackageRegistryFactKinds(),
		string(scope.CollectorVulnerabilityIntelligence): chain.VulnerabilityIntelligenceFactKinds(),
		string(scope.CollectorSBOMAttestation):           chain.SBOMAttestationFactKinds(),
		string(scope.CollectorSecurityAlert):             facts.SecurityAlertFactKinds(),
		string(scope.CollectorCICDRun):                   facts.CICDRunFactKinds(),
		string(scope.CollectorPagerDuty): appendFactKinds(
			factsincident.IncidentContextFactKinds(),
			factsincident.IncidentRoutingFactKinds(),
		),
		string(scope.CollectorJira):               facts.WorkItemFactKinds(),
		string(scope.CollectorScannerWorker):      facts.ScannerWorkerFactKinds(),
		string(scope.CollectorSemanticExtraction): semantic.SemanticFactKinds(),
		string(scope.CollectorKubernetesLive): appendFactKinds(
			cloud.KubernetesLiveFactKinds(),
			filterFactKinds(factsidentity.SecretsIAMFactKinds(), "k8s_", "eks_"),
		),
		string(scope.CollectorVaultLive):       filterFactKinds(factsidentity.SecretsIAMFactKinds(), "vault_", "secrets_iam_"),
		string(scope.CollectorPrometheusMimir): facts.ObservabilityFactKinds(),
		string(scope.CollectorTempo):           facts.ObservabilityFactKinds(),
		string(scope.CollectorGrafana):         facts.ObservabilityFactKinds(),
		string(scope.CollectorLoki):            facts.ObservabilityFactKinds(),
	}
}

func appendFactKinds(groups ...[]string) []string {
	var out []string
	for _, group := range groups {
		out = append(out, group...)
	}
	sort.Strings(out)
	return compactFactKinds(out)
}

func filterFactKinds(kinds []string, prefixes ...string) []string {
	var out []string
	for _, kind := range kinds {
		for _, prefix := range prefixes {
			if strings.HasPrefix(kind, prefix) {
				out = append(out, kind)
				break
			}
		}
	}
	sort.Strings(out)
	return compactFactKinds(out)
}

func compactFactKinds(kinds []string) []string {
	if len(kinds) == 0 {
		return nil
	}
	out := kinds[:0]
	var previous string
	for i, kind := range kinds {
		if kind == "" || (i > 0 && kind == previous) {
			continue
		}
		out = append(out, kind)
		previous = kind
	}
	return out
}

// buildSurfaceInventory enumerates live surfaces under root, loads the editorial
// overlay from specsDir, and reconciles them into the surface inventory plus
// findings.
func buildSurfaceInventory(specsDir, root string, client *http.Client, apiBaseURL, apiToken string) (capabilitycatalog.SurfaceInventory, []capabilitycatalog.Finding, error) {
	live, err := liveSurfaces(root, client, apiBaseURL, apiToken)
	if err != nil {
		return capabilitycatalog.SurfaceInventory{}, nil, err
	}
	overlay, err := capabilitycatalog.LoadSurfaceOverlay(filepath.Join(specsDir, capabilitycatalog.SurfaceOverlayFileName))
	if err != nil {
		return capabilitycatalog.SurfaceInventory{}, nil, err
	}
	inv, findings := capabilitycatalog.BuildSurfaceInventory(live, overlay)
	return inv, findings, nil
}
