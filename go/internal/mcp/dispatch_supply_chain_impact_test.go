// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
)

const repeatedDigestMCPTestDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type repeatedDigestImpactStore struct{}

func (repeatedDigestImpactStore) ListSupplyChainImpactFindings(
	_ context.Context,
	_ query.SupplyChainImpactFindingFilter,
) ([]query.SupplyChainImpactFindingRow, error) {
	rows := make([]query.SupplyChainImpactFindingRow, 50)
	for i := range rows {
		rows[i] = query.SupplyChainImpactFindingRow{
			FindingID:     fmt.Sprintf("finding-%03d", i),
			CVEID:         "CVE-2026-00010",
			PackageID:     fmt.Sprintf("pkg:maven/example/component-%03d@1.0.0", i),
			RepositoryID:  "repository:r_0123456789abcdef",
			SubjectDigest: repeatedDigestMCPTestDigest,
			Status:        "affected_exact",
		}
	}
	return rows, nil
}

type repeatedDigestRuntimeGraph struct{}

func (repeatedDigestRuntimeGraph) Run(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
	limit, _ := params["limit"].(int)
	rows := make([]map[string]any, limit)
	for i := range rows {
		rows[i] = map[string]any{
			"matched_digest":     repeatedDigestMCPTestDigest,
			"workload_uid":       fmt.Sprintf("kubernetes_live:cluster-01:apps/v1/deployments:payments:workload-%03d", i),
			"edge_scope_id":      "kubernetes_live:cluster-01",
			"edge_generation_id": "generation-current",
		}
	}
	return rows, nil
}

func (repeatedDigestRuntimeGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

type repeatedDigestRuntimeInventory struct{}

func (repeatedDigestRuntimeInventory) CurrentAuthorizedKubernetesRuntimeWorkloads(
	_ context.Context,
	candidates []query.KubernetesRuntimeCandidate,
	_ bool,
	_ []string,
	_ []string,
) ([]query.KubernetesRuntimeWorkloadMatch, error) {
	matches := make([]query.KubernetesRuntimeWorkloadMatch, len(candidates))
	for i, candidate := range candidates {
		matches[i] = query.KubernetesRuntimeWorkloadMatch{
			Digest: candidate.Digest,
			WorkloadRef: query.KubernetesRuntimeWorkloadRef{
				UID:       candidate.WorkloadUID,
				ClusterID: "cluster-01",
				Namespace: "payments",
				Name:      fmt.Sprintf("workload-%03d", i),
			},
		}
	}
	return matches, nil
}

func TestResolveRouteMapsSupplyChainImpactFindingsToBoundedQuery(t *testing.T) {
	t.Parallel()

	route, err := resolveRoute("list_supply_chain_impact_findings", map[string]any{
		"after_finding_id": "finding-1",
		"cve_id":           "CVE-2026-0001",
		"image_ref":        "registry.example.com/team/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"impact_status":    "affected_exact",
		"profile":          "comprehensive",
		"limit":            float64(25),
	})
	if err != nil {
		t.Fatalf("resolveRoute() error = %v, want nil", err)
	}
	if got, want := route.Method, "GET"; got != want {
		t.Fatalf("route.Method = %q, want %q", got, want)
	}
	if got, want := route.Path, "/api/v0/supply-chain/impact/findings"; got != want {
		t.Fatalf("route.Path = %q, want %q", got, want)
	}
	if got, want := route.Query["cve_id"], "CVE-2026-0001"; got != want {
		t.Fatalf("route.Query[cve_id] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["impact_status"], "affected_exact"; got != want {
		t.Fatalf("route.Query[impact_status] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["image_ref"], "registry.example.com/team/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"; got != want {
		t.Fatalf("route.Query[image_ref] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["limit"], "25"; got != want {
		t.Fatalf("route.Query[limit] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["profile"], "comprehensive"; got != want {
		t.Fatalf("route.Query[profile] = %#v, want %#v", got, want)
	}
}

func TestDispatchToolSupplyChainImpactFindingsReturnsReadinessEnvelope(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/supply-chain/impact/findings", func(w http.ResponseWriter, r *http.Request) {
		if got, want := r.Header.Get("Accept"), "application/eshu.envelope+json"; got != want {
			t.Fatalf("Accept = %q, want %q", got, want)
		}
		if got, want := r.URL.Query().Get("repository_id"), "repo://example/api"; got != want {
			t.Fatalf("repository_id = %q, want %q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"findings": []any{
					map[string]any{
						"finding_id":       "finding-remediation",
						"missing_evidence": []any{"service/workload catalog anchor missing"},
						"evidence_path":    []any{"reducer_service_catalog_correlation"},
						"kubernetes_runtime_probe": map[string]any{
							"candidate_limit":         1,
							"workload_refs_truncated": false,
						},
						"remediation": map[string]any{
							"ecosystem":             "maven",
							"current_version":       "3.9.8",
							"vulnerable_range":      "[3.8.0,3.9.9)",
							"fixed_version_source":  "ghsa",
							"match_reason":          "maven_range_match",
							"first_patched_version": "3.9.9",
							"manifest_range":        "[3.8.0,4.0.0)",
							"manifest_allows_fix":   "allowed",
							"confidence":            "exact",
							"reason":                "direct_upgrade_allowed",
						},
					},
				},
				"count":     1,
				"limit":     25,
				"truncated": false,
				"readiness": map[string]any{
					"readiness_state": "ready_zero_findings",
					"target_scope":    map[string]any{"repository_id": "repo://example/api"},
					"evidence_sources": []map[string]any{
						{"family": "vulnerability.advisory", "fact_count": 5, "freshness": "fresh"},
						{"family": "package.consumption", "fact_count": 2, "freshness": "fresh"},
					},
					"source_snapshots": []map[string]any{
						{
							"source":                 "first_epss",
							"cache_artifact_version": "vulnerability-source-cache.v1",
							"snapshot_digest":        "sha256:abc",
							"last_updated_at":        "2026-05-24T12:01:00Z",
							"freshness":              "fresh",
							"complete":               true,
						},
					},
					"freshness": "fresh",
					"counts": map[string]any{
						"findings_returned":    0,
						"findings_truncated":   false,
						"evidence_facts_total": 7,
					},
				},
			},
			"truth": map[string]any{
				"level":      "exact",
				"capability": "supply_chain.impact_findings.list",
				"profile":    "production",
				"basis":      "semantic_facts",
				"freshness":  map[string]any{"state": "fresh"},
			},
			"error": nil,
		})
	})

	result, err := dispatchRouteSized(
		context.Background(),
		mux,
		"list_supply_chain_impact_findings",
		map[string]any{
			"repository_id": "repo://example/api",
			"limit":         float64(25),
		},
		"",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err != nil {
		t.Fatalf("dispatchRouteSized() error = %v, want nil", err)
	}
	if result.Envelope == nil {
		t.Fatal("dispatchRouteSized() envelope is nil, want supply-chain impact envelope")
	}
	data, ok := result.Envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("envelope.Data = %T, want map[string]any", result.Envelope.Data)
	}
	readiness, ok := data["readiness"].(map[string]any)
	if !ok {
		t.Fatalf("envelope.Data[readiness] = %T, want map[string]any", data["readiness"])
	}
	if got, want := readiness["readiness_state"], "ready_zero_findings"; got != want {
		t.Fatalf("readiness_state = %#v, want %#v", got, want)
	}
	if got, want := readiness["freshness"], "fresh"; got != want {
		t.Fatalf("freshness = %#v, want %#v", got, want)
	}
	findings := data["findings"].([]any)
	finding := findings[0].(map[string]any)
	missingEvidence := finding["missing_evidence"].([]any)
	if got, want := missingEvidence[0], "service/workload catalog anchor missing"; got != want {
		t.Fatalf("missing_evidence[0] = %#v, want %#v", got, want)
	}
	evidencePath := finding["evidence_path"].([]any)
	if got, want := evidencePath[0], "reducer_service_catalog_correlation"; got != want {
		t.Fatalf("evidence_path[0] = %#v, want %#v", got, want)
	}
	probe := finding["kubernetes_runtime_probe"].(map[string]any)
	if got, want := probe["candidate_limit"], float64(1); got != want {
		t.Fatalf("kubernetes_runtime_probe.candidate_limit = %#v, want %#v", got, want)
	}
	if got, want := probe["workload_refs_truncated"], false; got != want {
		t.Fatalf("kubernetes_runtime_probe.workload_refs_truncated = %#v, want %#v", got, want)
	}
	remediation := finding["remediation"].(map[string]any)
	if got, want := remediation["match_reason"], "maven_range_match"; got != want {
		t.Fatalf("remediation.match_reason = %#v, want %#v", got, want)
	}
	if got, want := remediation["fixed_version_source"], "ghsa"; got != want {
		t.Fatalf("remediation.fixed_version_source = %#v, want %#v", got, want)
	}
	sources, ok := readiness["evidence_sources"].([]any)
	if !ok {
		t.Fatalf("evidence_sources = %T, want []any", readiness["evidence_sources"])
	}
	if got, want := len(sources), 2; got != want {
		t.Fatalf("len(evidence_sources) = %d, want %d", got, want)
	}
	snapshots, ok := readiness["source_snapshots"].([]any)
	if !ok {
		t.Fatalf("source_snapshots = %T, want []any", readiness["source_snapshots"])
	}
	if got, want := len(snapshots), 1; got != want {
		t.Fatalf("len(source_snapshots) = %d, want %d", got, want)
	}
}

func TestDispatchToolSupplyChainImpactFindingsSurfacesIncompleteCoverageStates(t *testing.T) {
	t.Parallel()

	// The implementation plan promises MCP tool contract coverage for
	// zero-findings cases with incomplete coverage — i.e., callers must see
	// the server's not_configured / evidence_incomplete / target_incomplete
	// states through the MCP envelope, not just ready_zero_findings.
	cases := []struct {
		name               string
		readinessState     string
		missing            []string
		unsupportedTargets []map[string]any
	}{
		{
			name:           "not_configured surfaces missing advisory sources",
			readinessState: "not_configured",
			missing:        []string{"advisory_sources"},
		},
		{
			name:           "evidence_incomplete surfaces missing owned packages",
			readinessState: "evidence_incomplete",
			missing:        []string{"owned_packages"},
		},
		{
			name:           "target_incomplete surfaces in-flight collection",
			readinessState: "target_incomplete",
			missing:        []string{"target_collection_incomplete"},
		},
		{
			name:           "unsupported surfaces observed target coverage gap",
			readinessState: "unsupported",
			missing:        []string{"unsupported_targets"},
			unsupportedTargets: []map[string]any{
				{
					"target_kind":   "dependency_source",
					"reason":        "vcs_dependency_unsupported",
					"ecosystem":     "pypi",
					"feature_token": "vcs_dependency",
					"count":         1,
				},
			},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/v0/supply-chain/impact/findings", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"findings":  []any{},
						"count":     0,
						"limit":     25,
						"truncated": false,
						"readiness": map[string]any{
							"readiness_state":     tc.readinessState,
							"target_scope":        map[string]any{"repository_id": "repo://example/api"},
							"evidence_sources":    []map[string]any{},
							"missing_evidence":    tc.missing,
							"unsupported_targets": tc.unsupportedTargets,
							"freshness":           "unknown",
							"counts":              map[string]any{"findings_returned": 0, "findings_truncated": false, "evidence_facts_total": 0},
						},
					},
					"truth": map[string]any{"level": "exact", "capability": "supply_chain.impact_findings.list", "profile": "production", "basis": "semantic_facts", "freshness": map[string]any{"state": "fresh"}},
					"error": nil,
				})
			})

			result, err := dispatchRouteSized(
				context.Background(),
				mux,
				"list_supply_chain_impact_findings",
				map[string]any{"repository_id": "repo://example/api", "limit": float64(25)},
				"",
				slog.New(slog.NewTextHandler(io.Discard, nil)),
			)
			if err != nil {
				t.Fatalf("dispatchRouteSized() error = %v, want nil", err)
			}
			if result.Envelope == nil {
				t.Fatal("envelope = nil, want incomplete-coverage envelope")
			}
			data := result.Envelope.Data.(map[string]any)
			readiness := data["readiness"].(map[string]any)
			if got := readiness["readiness_state"]; got != tc.readinessState {
				t.Fatalf("readiness_state = %#v, want %#v", got, tc.readinessState)
			}
			missingRaw, ok := readiness["missing_evidence"].([]any)
			if !ok {
				t.Fatalf("missing_evidence = %T, want []any", readiness["missing_evidence"])
			}
			if len(missingRaw) != len(tc.missing) {
				t.Fatalf("len(missing_evidence) = %d, want %d", len(missingRaw), len(tc.missing))
			}
			if len(tc.unsupportedTargets) > 0 {
				targets, ok := readiness["unsupported_targets"].([]any)
				if !ok || len(targets) != len(tc.unsupportedTargets) {
					t.Fatalf("unsupported_targets = %#v, want %#v", readiness["unsupported_targets"], tc.unsupportedTargets)
				}
				first := targets[0].(map[string]any)
				if got, want := first["target_kind"], "dependency_source"; got != want {
					t.Fatalf("unsupported_targets[0].target_kind = %#v, want %#v", got, want)
				}
				if got, want := first["reason"], "vcs_dependency_unsupported"; got != want {
					t.Fatalf("unsupported_targets[0].reason = %#v, want %#v", got, want)
				}
			}
		})
	}
}

func TestDispatchToolSupplyChainImpactRepeatedDigestPageStaysWithinBudget(t *testing.T) {
	t.Parallel()

	handler := &query.SupplyChainHandler{
		ImpactFindings:              repeatedDigestImpactStore{},
		Neo4j:                       repeatedDigestRuntimeGraph{},
		KubernetesWorkloadInventory: repeatedDigestRuntimeInventory{},
		Profile:                     query.ProfileProduction,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)
	result, err := dispatchRouteSized(
		context.Background(),
		mux,
		"list_supply_chain_impact_findings",
		map[string]any{"cve_id": "CVE-2026-00010", "limit": float64(50)},
		"",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err != nil {
		t.Fatalf("dispatchRouteSized() error = %v, want nil", err)
	}
	if result == nil || result.IsError || result.Envelope == nil || result.Envelope.Error != nil {
		t.Fatalf("max-cardinality repeated-digest page must remain a success, got %#v", result)
	}
	fixedSize := estimateResponseBytes(result)
	if fixedSize > routeSizedResponseByteBudget {
		t.Fatalf("MCP response bytes = %d, want <= %d", fixedSize, routeSizedResponseByteBudget)
	}
	data, ok := result.Envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("envelope data = %T, want object", result.Envelope.Data)
	}
	findings, ok := data["findings"].([]any)
	if !ok || len(findings) != 50 {
		t.Fatalf("findings = %#v, want 50 rows", data["findings"])
	}
	totalRefs := 0
	for i, raw := range findings {
		finding, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("finding %d = %T, want object", i, raw)
		}
		refs, ok := finding["kubernetes_runtime_workload_refs"].([]any)
		if !ok || len(refs) == 0 {
			t.Fatalf("finding %d refs = %#v, want non-empty bounded evidence", i, finding["kubernetes_runtime_workload_refs"])
		}
		totalRefs += len(refs)
	}
	if totalRefs > 200 {
		t.Fatalf("serialized runtime refs = %d, want <= 200", totalRefs)
	}
	for i, raw := range findings {
		finding := raw.(map[string]any)
		refs := finding["kubernetes_runtime_workload_refs"].([]any)
		legacyRefs := make([]any, 200)
		for j := range legacyRefs {
			legacyRefs[j] = refs[j%len(refs)]
		}
		finding["kubernetes_runtime_workload_refs"] = legacyRefs
		findings[i] = finding
	}
	legacySize := estimateResponseBytes(result)
	if legacySize <= routeSizedResponseByteBudget {
		t.Fatalf("legacy repeated-ref response bytes = %d, want > %d to bind regression premise", legacySize, routeSizedResponseByteBudget)
	}
	t.Logf(
		"50-finding repeated-digest MCP response bytes: legacy=%d page_bounded=%d budget=%d",
		legacySize,
		fixedSize,
		routeSizedResponseByteBudget,
	)
}
