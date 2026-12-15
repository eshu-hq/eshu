// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
)

func coverageGraph(k8s, iac map[string]any) *stubPostureGraph {
	return &stubPostureGraph{
		runSingleFn: func(_ context.Context, cypher string, _ map[string]any) (map[string]any, error) {
			switch {
			case strings.Contains(cypher, "ToxicCombinationFinding"):
				return map[string]any{}, nil
			case strings.Contains(cypher, "KubernetesWorkload"):
				return k8s, nil
			case strings.Contains(cypher, "CloudResource"):
				return iac, nil
			}
			return nil, nil
		},
	}
}

func servePostureCoverage(t *testing.T, h *Handler) (PostureCorrelationCoverage, []querycontract.TruthOmission) {
	t.Helper()
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data  SecurityPostureResponse      `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Truth == nil {
		t.Fatal("missing truth envelope")
	}
	return env.Data.CorrelationCoverage, env.Truth.Omissions
}

func TestSecurityPostureCoverageBreakdownCounts(t *testing.T) {
	t.Parallel()
	h := &Handler{
		Neo4j: coverageGraph(
			map[string]any{
				"total_workloads":         int64(10),
				"linked_workloads":        int64(7),
				"live_bound_workloads":    int64(4),
				"gitops_synced_workloads": int64(6),
			},
			map[string]any{
				"total_cloud":          int64(20),
				"owned_cloud":          int64(15),
				"tag_correlated_cloud": int64(3),
				"derived_owned_cloud":  int64(9),
			},
		),
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	cov, _ := servePostureCoverage(t, h)
	want := map[string]int{
		"k8s_workloads_total":            10,
		"k8s_workloads_linked":           7,
		"k8s_workloads_live_bound":       4,
		"k8s_workloads_gitops_synced":    6,
		"cloud_resources_total":          20,
		"cloud_resources_iac_owned":      15,
		"cloud_resources_tag_correlated": 3,
		"cloud_resources_derived_owned":  9,
	}
	for key, v := range want {
		if got, ok := cov.ObservedCounts[key]; !ok || got != v {
			t.Errorf("observed_counts[%s] = %d (present=%v), want %d", key, got, ok, v)
		}
	}
	// Headline percentages stay on the exact edges only.
	if cov.K8sWorkloadLinkedPct == nil || *cov.K8sWorkloadLinkedPct != 70.0 {
		t.Fatalf("k8s_workload_linked_pct = %v, want 70.0 (RUNS_IMAGE only)", cov.K8sWorkloadLinkedPct)
	}
	if cov.IaCOwnedPct == nil || *cov.IaCOwnedPct != 75.0 {
		t.Fatalf("iac_owned_pct = %v, want 75.0 (APPLIED_AS only)", cov.IaCOwnedPct)
	}
}

func sbomCoverageHandler(imgTotal, imgExact, attachedRows, distinctDigests int) *Handler {
	return &Handler{
		ContainerImageAggregates: &stubContainerImageAggStore{
			count: supplychain.ContainerImageIdentityAggregateCount{
				TotalIdentities: imgTotal,
				ByOutcome:       map[string]int{"exact_digest": imgExact, "tag_resolved": imgTotal - imgExact},
			},
		},
		SBOMAttachmentAggregates: &stubSBOMAggStore{
			count: supplychain.SBOMAttestationAttachmentAggregateCount{
				TotalAttachments:                   attachedRows,
				ByAttachmentStatus:                 map[string]int{"attached_verified": attachedRows},
				AttachedSBOMDistinctSubjectDigests: distinctDigests,
			},
		},
		CollectorReadiness: &stubCollectorReadinessSummaryStore{},
		Profile:            querycontract.ProfileLocalAuthoritative,
	}
}

func TestSecurityPostureSBOMCoverageCountsDistinctDigestsOverExactDigestImages(t *testing.T) {
	t.Parallel()
	// 12 attachment rows over 3 distinct digests; 6 of 10 images are exact
	// digests. Old math: min(12,10)/10 = 100%. Honest math: 3/6 = 50%.
	cov, _ := servePostureCoverage(t, sbomCoverageHandler(10, 6, 12, 3))
	if cov.SBOMCoveragePct == nil || *cov.SBOMCoveragePct != 50.0 {
		t.Fatalf("sbom_coverage_pct = %v, want 50.0 (3 distinct digests / 6 exact-digest images)", cov.SBOMCoveragePct)
	}
	if cov.ObservedCounts["sbom_attached"] != 12 {
		t.Fatalf("observed_counts[sbom_attached] = %d, want 12 (row count unchanged)", cov.ObservedCounts["sbom_attached"])
	}
	if cov.ObservedCounts["sbom_attached_distinct_digests"] != 3 {
		t.Fatalf("observed_counts[sbom_attached_distinct_digests] = %d, want 3", cov.ObservedCounts["sbom_attached_distinct_digests"])
	}
}

func TestSecurityPostureSBOMCoverageNumeratorAboveDenominatorIsOmittedNotClamped(t *testing.T) {
	t.Parallel()
	cov, omissions := servePostureCoverage(t, sbomCoverageHandler(10, 2, 9, 5))
	if cov.SBOMCoveragePct != nil {
		t.Fatalf("sbom_coverage_pct = %v, want nil when distinct digests (5) exceed exact-digest images (2)", *cov.SBOMCoveragePct)
	}
	found := false
	for _, om := range omissions {
		if om.Section == "correlation_coverage.sbom_coverage_pct" && strings.Contains(om.Detail, "exceeds") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing numerator-exceeds-denominator omission; got %+v", omissions)
	}
}

func TestSecurityPostureSBOMCoverageZeroExactDigestImagesIsNotObserved(t *testing.T) {
	t.Parallel()
	cov, omissions := servePostureCoverage(t, sbomCoverageHandler(4, 0, 0, 0))
	if cov.SBOMCoveragePct != nil {
		t.Fatalf("sbom_coverage_pct = %v, want nil with zero exact-digest images", *cov.SBOMCoveragePct)
	}
	found := false
	for _, om := range omissions {
		if om.Section == "correlation_coverage.sbom_coverage_pct" && strings.Contains(om.Detail, "NOT_OBSERVED: zero exact-digest container images") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing zero exact-digest omission; got %+v", omissions)
	}
}

func TestPostureIaCCoverageCypherCountsExactAppliedAsOnly(t *testing.T) {
	t.Parallel()
	if strings.Contains(postureIaCCoverageCypher, "owning_repo_id") {
		t.Fatalf("iac coverage still reads the unwritten CloudResource.owning_repo_id:\n%s", postureIaCCoverageCypher)
	}
	if strings.Contains(postureIaCCoverageCypher, "UNION") {
		t.Fatalf("iac coverage must not UNION derived evidence into the headline:\n%s", postureIaCCoverageCypher)
	}
	for _, want := range []string{
		"MATCH (:TerraformStateResource)-[:APPLIED_AS]->(c:CloudResource)\n  RETURN count(DISTINCT c) AS owned_cloud",
		"MATCH (:TerraformStateResource)-[:TAG_CORRELATED_WITH]->(c:CloudResource)\n  RETURN count(DISTINCT c) AS tag_correlated_cloud",
		"MATCH (c:CloudResource)-[:DERIVED_OWNED_BY]->(:Repository)\n  RETURN count(DISTINCT c) AS derived_owned_cloud",
	} {
		if !strings.Contains(postureIaCCoverageCypher, want) {
			t.Fatalf("iac coverage cypher missing %q:\n%s", want, postureIaCCoverageCypher)
		}
	}
}

func TestPostureK8sCoverageCypherBreakdowns(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"MATCH (w:KubernetesWorkload)-[:RUNS_IMAGE]->()\n  RETURN count(DISTINCT w) AS linked_workloads",
		"MATCH (w:KubernetesWorkload)-[:BINDS_LIVE_WORKLOAD]->()\n  RETURN count(DISTINCT w) AS live_bound_workloads",
		"MATCH ()-[:SYNCS_RESOURCE]->(w:KubernetesWorkload)\n  RETURN count(DISTINCT w) AS gitops_synced_workloads",
	} {
		if !strings.Contains(postureK8sCoverageCypher, want) {
			t.Fatalf("k8s coverage cypher missing %q:\n%s", want, postureK8sCoverageCypher)
		}
	}
}
