// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
)

const advisoryEvidenceResponseBudgetBytes = 256 * 1024

type stubEvidenceDetailStore struct {
	rows []advisory.EvidenceRow
}

func (s *stubEvidenceDetailStore) ListAdvisoryEvidence(
	_ context.Context,
	_ advisory.EvidenceFilter,
) ([]advisory.EvidenceRow, error) {
	return append([]advisory.EvidenceRow(nil), s.rows...), nil
}

func buildHeavyAdvisoryEvidenceRows(count int) []advisory.EvidenceRow {
	rows := make([]advisory.EvidenceRow, 0, count)
	for i := 0; i < count; i++ {
		cve := fmt.Sprintf("CVE-2026-%04d", 1000+i)
		ghsa := fmt.Sprintf("GHSA-aaaa-bbbb-%04d", i)
		osv := fmt.Sprintf("OSV-2026-%04d", 1000+i)

		sources := []advisory.SourceEvidence{
			{
				Source:        "ghsa",
				ID:            ghsa,
				CVEID:         cve,
				GHSAID:        ghsa,
				Aliases:       []string{cve, osv},
				PublishedAt:   "2026-05-01T00:00:00Z",
				ModifiedAt:    "2026-05-20T00:00:00Z",
				SeverityLabel: "CRITICAL",
				CVSSScore:     9.8,
				CVSSVector:    "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
				CVSSVectorV3:  "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
				CVSSVectorV4:  "CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:H/SI:H/SA:H",
				CVSSMetrics: map[string]any{
					"cvss_v31": []map[string]any{{"version": "3.1", "base_score": 9.8, "vector": "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"}},
					"cvss_v40": []map[string]any{{"version": "4.0", "base_score": 9.9, "vector": "CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:H/SI:H/SA:H"}},
				},
				Severity:      []map[string]string{{"type": "CVSS_V3", "score": "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"}},
				CWEs:          []string{"CWE-79", "CWE-89"},
				SourceFactIDs: []string{fmt.Sprintf("fact-ghsa-%d-1", i), fmt.Sprintf("fact-ghsa-%d-2", i)},
			},
			{
				Source:        "nvd",
				ID:            cve,
				CVEID:         cve,
				PublishedAt:   "2026-05-01T01:00:00Z",
				ModifiedAt:    "2026-05-22T00:00:00Z",
				SeverityLabel: "HIGH",
				CVSSScore:     8.8,
				CVSSVector:    "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:H",
				CVSSVectorV2:  "AV:N/AC:L/Au:S/C:P/I:P/A:P",
				CVSSVectorV3:  "CVSS:3.1/AV:N/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:H",
				CVSSMetrics: map[string]any{
					"cvss_v31": []map[string]any{{"version": "3.1", "base_score": 8.8, "exploitability_score": 2.8, "impact_score": 5.9}},
				},
				CWEs:          []string{"CWE-79"},
				SourceFactIDs: []string{fmt.Sprintf("fact-nvd-%d", i)},
			},
			{
				Source:        "osv",
				ID:            osv,
				CVEID:         cve,
				GHSAID:        ghsa,
				WithdrawnAt:   "2026-05-24T10:00:00Z",
				SeverityLabel: "CRITICAL",
				CVSSScore:     9.1,
				SourceFactIDs: []string{fmt.Sprintf("fact-osv-%d", i)},
			},
		}

		ecosystems := []string{"npm", "pypi", "go"}
		pkgs := make([]advisory.AffectedPackage, 0, 25)
		for p := 0; p < 25; p++ {
			eco := ecosystems[p%len(ecosystems)]
			versions := make([]string, 0, 25)
			for v := 0; v < 25; v++ {
				versions = append(versions, fmt.Sprintf("1.%d.%d", p, v))
			}
			pkgs = append(pkgs, advisory.AffectedPackage{
				Source:        "osv",
				ID:            osv,
				CVEID:         cve,
				GHSAID:        ghsa,
				Ecosystem:     eco,
				PackageID:     fmt.Sprintf("pkg:%s/heavy-lib-%02d", eco, p),
				PURL:          fmt.Sprintf("pkg:%s/heavy-lib-%02d@1.%d.0", eco, p, p),
				AffectedRange: fmt.Sprintf(">=1.%d.0,<1.%d.25", p, p),
				ParsedAffectedRange: map[string]any{
					"ecosystem":  eco,
					"introduced": fmt.Sprintf("1.%d.0", p),
					"fixed":      fmt.Sprintf("1.%d.25", p),
				},
				AffectedRanges: []map[string]any{
					{"type": "SEMVER", "events": []map[string]string{{"introduced": fmt.Sprintf("1.%d.0", p)}, {"fixed": fmt.Sprintf("1.%d.25", p)}}},
				},
				AffectedVersions: versions,
				FixedVersions:    []string{fmt.Sprintf("1.%d.25", p)},
				SourceFactID:     fmt.Sprintf("fact-pkg-%d-%02d", i, p),
			})
		}

		products := make([]advisory.AffectedProduct, 0, 30)
		for c := 0; c < 30; c++ {
			products = append(products, advisory.AffectedProduct{
				Source:                      "nvd",
				CVEID:                       cve,
				Criteria:                    fmt.Sprintf("cpe:2.3:a:vendor%02d:product%02d:*:*:*:*:*:*:*:*", i, c),
				MatchCriteriaID:             fmt.Sprintf("b5ec4c98-%04d-4000-9000-%012d", i, c),
				Vulnerable:                  c%2 == 0,
				VersionStartIncluding:       "1.0.0",
				VersionEndExcluding:         fmt.Sprintf("2.%d.0", c),
				SourceConfigurationOperator: "OR",
				SourceNodeOperator:          "AND",
				SourceFactID:                fmt.Sprintf("fact-cpe-%d-%02d", i, c),
			})
		}

		epss := []advisory.EPSSObservation{
			{Source: "first_epss", CVEID: cve, Probability: "0.42", Percentile: "0.85", ScoreDate: "2026-05-20", FactID: fmt.Sprintf("fact-epss-old-%d", i)},
			{Source: "first_epss", CVEID: cve, Probability: "0.71", Percentile: "0.98", ScoreDate: "2026-05-24", FactID: fmt.Sprintf("fact-epss-new-%d", i)},
		}

		kev := []advisory.KEVObservation{
			{
				Source:                     "cisa_kev",
				CVEID:                      cve,
				DateAdded:                  "2026-05-15",
				RequiredAction:             "Apply vendor patches per CISA BOD 22-01",
				DueDate:                    "2026-06-05",
				KnownRansomwareCampaignUse: "Known",
				CWEs:                       []string{"CWE-79"},
				FactID:                     fmt.Sprintf("fact-kev-%d", i),
			},
		}

		refs := make([]advisory.ReferenceEvidence, 0, 30)
		for r := 0; r < 30; r++ {
			refs = append(refs, advisory.ReferenceEvidence{
				Source:        "nvd",
				ID:            cve,
				CVEID:         cve,
				ReferenceType: "ADVISORY",
				URL:           fmt.Sprintf("https://advisories.example.org/cve/%s/reference-%02d", cve, r),
				FactID:        fmt.Sprintf("fact-ref-%d-%02d", i, r),
			})
		}

		factIDs := make([]string, 0, 40)
		for f := 0; f < 40; f++ {
			factIDs = append(factIDs, fmt.Sprintf("fact-%d-%03d", i, f))
		}

		rows = append(rows, advisory.EvidenceRow{
			Key:              cve,
			CanonicalID:      cve,
			CVEIDs:           []string{cve},
			GHSAIDs:          []string{ghsa},
			OSVIDs:           []string{osv},
			SourceIDs:        []string{"ghsa:" + ghsa, "nvd:" + cve, "osv:" + osv},
			Sources:          sources,
			AffectedPackages: pkgs,
			AffectedProducts: products,
			EPSS:             epss,
			KEV:              kev,
			References:       refs,
			SourceDisagreements: []advisory.SourceDisagreement{
				{
					Field: "severity",
					Values: []advisory.DisagreementValue{
						{Source: "ghsa", Value: "CRITICAL 9.8"},
						{Source: "nvd", Value: "HIGH 8.8"},
					},
				},
			},
			EvidenceFactIDs:  factIDs,
			LatestObservedAt: "2026-05-24T12:00:00Z",
			SourceFreshness:  "active",
			SourceConfidence: "reported",
		})
	}
	return rows
}

func performAdvisoryEvidenceEnvelopeRequest(
	t *testing.T,
	mux *http.ServeMux,
	target string,
) (int, []byte, querycontract.ResponseEnvelope) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	raw := w.Body.Bytes()
	var env querycontract.ResponseEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v; body=%s", target, err, string(raw))
	}
	return w.Code, raw, env
}

func TestListAdvisoryEvidenceDetailSummaryFitsBudget(t *testing.T) {
	t.Parallel()

	handler := &Handler{AdvisoryEvidence: &stubEvidenceDetailStore{rows: buildHeavyAdvisoryEvidenceRows(10)}}
	mux := http.NewServeMux()
	handler.Mount(mux)

	statusFull, rawFull, envFull := performAdvisoryEvidenceEnvelopeRequest(
		t, mux, "/api/v0/supply-chain/advisories/evidence?cve_id=CVE-2026-1000&limit=10",
	)
	if statusFull != http.StatusOK {
		t.Fatalf("full status = %d, want 200", statusFull)
	}
	if len(rawFull) <= advisoryEvidenceResponseBudgetBytes {
		t.Fatalf("test fixture bug: full payload = %d bytes, want > %d bytes", len(rawFull), advisoryEvidenceResponseBudgetBytes)
	}
	fullData, _ := envFull.Data.(map[string]any)
	if got, want := fullData["detail"], "full"; got != want {
		t.Fatalf("full data.detail = %#v, want %q", got, want)
	}
	if _, has := fullData["detail_drilldown"]; has {
		t.Fatalf("full response must not carry detail_drilldown: %#v", fullData["detail_drilldown"])
	}
	if envFull.Truth == nil || len(envFull.Truth.Omissions) != 0 {
		t.Fatalf("full truth.omissions = %#v, want absent", envFull.Truth)
	}

	statusSummary, rawSummary, envSummary := performAdvisoryEvidenceEnvelopeRequest(
		t, mux, "/api/v0/supply-chain/advisories/evidence?cve_id=CVE-2026-1000&limit=10&detail=summary",
	)
	if statusSummary != http.StatusOK {
		t.Fatalf("summary status = %d, want 200", statusSummary)
	}
	if len(rawSummary) >= advisoryEvidenceResponseBudgetBytes {
		t.Fatalf("summary payload = %d bytes, want well under %d bytes", len(rawSummary), advisoryEvidenceResponseBudgetBytes)
	}
	summaryData, _ := envSummary.Data.(map[string]any)
	if got, want := summaryData["detail"], "summary"; got != want {
		t.Fatalf("summary data.detail = %#v, want %q", got, want)
	}
	wantDrilldown := map[string]any{
		"http": "GET /api/v0/supply-chain/advisories/evidence (detail=full)",
		"mcp":  "list_advisory_evidence (detail=handles or detail=full)",
	}
	if !reflect.DeepEqual(summaryData["detail_drilldown"], wantDrilldown) {
		t.Fatalf("summary detail_drilldown = %#v, want %#v", summaryData["detail_drilldown"], wantDrilldown)
	}

	wantSummaryOmissions := []querycontract.TruthOmission{
		{Section: "advisories.sources", Detail: "omitted", Total: 30},
		{Section: "advisories.affected_packages", Detail: "omitted", Total: 250},
		{Section: "advisories.affected_products", Detail: "omitted", Total: 300},
		{Section: "advisories.epss", Detail: "omitted", Total: 20},
		{Section: "advisories.kev", Detail: "omitted", Total: 10},
		{Section: "advisories.references", Detail: "omitted", Total: 300},
		{Section: "advisories.evidence_fact_ids", Detail: "omitted", Total: 400},
	}
	if envSummary.Truth == nil || !reflect.DeepEqual(envSummary.Truth.Omissions, wantSummaryOmissions) {
		t.Fatalf("summary truth.omissions = %#v, want %#v", envSummary.Truth, wantSummaryOmissions)
	}

	advisories, _ := summaryData["advisories"].([]any)
	if len(advisories) != 10 {
		t.Fatalf("len(summary advisories) = %d, want 10", len(advisories))
	}
	first, _ := advisories[0].(map[string]any)
	for _, omittedKey := range []string{
		"sources", "affected_packages", "affected_products",
		"epss", "kev", "references", "evidence_fact_ids",
	} {
		if _, present := first[omittedKey]; present {
			t.Errorf("summary row unexpectedly includes %q", omittedKey)
		}
	}
	for key, want := range map[string]float64{
		"source_count": 3, "affected_package_count": 25, "affected_product_count": 30,
		"epss_count": 2, "kev_count": 1, "reference_count": 30, "evidence_fact_count": 40,
	} {
		if got, ok := first[key].(float64); !ok || got != want {
			t.Errorf("summary row[%q] = %#v, want %v", key, first[key], want)
		}
	}
	if got, want := first["canonical_id"], "CVE-2026-1000"; got != want {
		t.Errorf("canonical_id = %#v, want %q", got, want)
	}
	if got, want := first["fixed_versions_available"], true; got != want {
		t.Errorf("fixed_versions_available = %#v, want %v", got, want)
	}
	if !reflect.DeepEqual(first["affected_ecosystems"], []any{"go", "npm", "pypi"}) {
		t.Errorf("affected_ecosystems = %#v, want [go npm pypi]", first["affected_ecosystems"])
	}
	wantEPSS := map[string]any{"source": "first_epss", "probability": "0.71", "percentile": "0.98", "score_date": "2026-05-24"}
	if !reflect.DeepEqual(first["epss_summary"], wantEPSS) {
		t.Errorf("epss_summary = %#v, want %#v", first["epss_summary"], wantEPSS)
	}
	wantKEV := map[string]any{
		"known_exploited": true, "date_added": "2026-05-15", "due_date": "2026-06-05",
		"required_action": "Apply vendor patches per CISA BOD 22-01", "known_ransomware_campaign_use": "Known",
	}
	if !reflect.DeepEqual(first["kev_summary"], wantKEV) {
		t.Errorf("kev_summary = %#v, want %#v", first["kev_summary"], wantKEV)
	}
	if got := len(first["source_summaries"].([]any)); got != 3 {
		t.Fatalf("len(source_summaries) = %d, want 3", got)
	}

	statusHandles, rawHandles, envHandles := performAdvisoryEvidenceEnvelopeRequest(
		t, mux, "/api/v0/supply-chain/advisories/evidence?cve_id=CVE-2026-1000&limit=10&detail=handles",
	)
	if statusHandles != http.StatusOK {
		t.Fatalf("handles status = %d, want 200", statusHandles)
	}
	handlesData, _ := envHandles.Data.(map[string]any)
	if got, want := handlesData["detail"], "handles"; got != want {
		t.Fatalf("handles data.detail = %#v, want %q", got, want)
	}
	if !reflect.DeepEqual(handlesData["detail_drilldown"], wantDrilldown) {
		t.Fatalf("handles detail_drilldown = %#v, want %#v", handlesData["detail_drilldown"], wantDrilldown)
	}
	wantHandlesOmissions := []querycontract.TruthOmission{
		{Section: "advisories.sources", Detail: "handles", Total: 30},
		{Section: "advisories.affected_packages", Detail: "handles", Total: 250},
		{Section: "advisories.affected_products", Detail: "handles", Total: 300},
		{Section: "advisories.references", Detail: "handles", Total: 300},
		{Section: "advisories.evidence_fact_ids", Detail: "handles", Total: 400},
	}
	if envHandles.Truth == nil || !reflect.DeepEqual(envHandles.Truth.Omissions, wantHandlesOmissions) {
		t.Fatalf("handles truth.omissions = %#v, want %#v", envHandles.Truth, wantHandlesOmissions)
	}

	firstHandle, _ := handlesData["advisories"].([]any)[0].(map[string]any)
	assertHandlesRowProjection(t, firstHandle)
	t.Logf("10 heavy advisories byte sizes: full=%d summary=%d handles=%d", len(rawFull), len(rawSummary), len(rawHandles))
}

func assertHandlesRowProjection(t *testing.T, row map[string]any) {
	t.Helper()
	for _, pair := range []struct {
		listKey string
		flagKey string
	}{
		{"affected_packages", "affected_packages_truncated"},
		{"affected_products", "affected_products_truncated"},
		{"references", "references_truncated"},
		{"evidence_fact_ids", "evidence_fact_ids_truncated"},
	} {
		if got := len(row[pair.listKey].([]any)); got != 20 {
			t.Errorf("handles len(%s) = %d, want 20", pair.listKey, got)
		}
		if got := row[pair.flagKey]; got != true {
			t.Errorf("%s = %#v, want true", pair.flagKey, got)
		}
	}
	if got := len(row["epss"].([]any)); got != 2 {
		t.Errorf("handles len(epss) = %d, want full 2", got)
	}
	if got := len(row["kev"].([]any)); got != 1 {
		t.Errorf("handles len(kev) = %d, want full 1", got)
	}

	firstSrc, _ := row["sources"].([]any)[0].(map[string]any)
	if got := firstSrc["source_fact_id_count"]; got != float64(2) {
		t.Errorf("handles sources[0].source_fact_id_count = %#v, want 2", got)
	}
	for _, dropped := range []string{
		"aliases", "published_at", "modified_at", "cvss_vector",
		"cvss_v2", "cvss_v3", "cvss_v4", "cvss_metrics", "severity", "source_fact_ids",
	} {
		if _, present := firstSrc[dropped]; present {
			t.Errorf("handles sources[0] unexpectedly kept %q", dropped)
		}
	}
	firstPkg, _ := row["affected_packages"].([]any)[0].(map[string]any)
	for _, dropped := range []string{
		"cve_id", "ghsa_id", "affected_range", "parsed_affected_range",
		"affected_ranges", "affected_versions",
	} {
		if _, present := firstPkg[dropped]; present {
			t.Errorf("handles affected_packages[0] unexpectedly kept %q", dropped)
		}
	}
	firstProd, _ := row["affected_products"].([]any)[0].(map[string]any)
	if _, hasVuln := firstProd["vulnerable"]; !hasVuln {
		t.Errorf("handles affected_products[0] missing vulnerable")
	}
	for _, dropped := range []string{
		"cve_id", "version_start_including", "version_start_excluding",
		"version_end_including", "version_end_excluding",
		"source_configuration_operator", "source_configuration_negate",
		"source_node_operator", "source_node_negate",
	} {
		if _, present := firstProd[dropped]; present {
			t.Errorf("handles affected_products[0] unexpectedly kept %q", dropped)
		}
	}
	firstRef, _ := row["references"].([]any)[0].(map[string]any)
	for _, dropped := range []string{"advisory_id", "cve_id", "fact_id"} {
		if _, present := firstRef[dropped]; present {
			t.Errorf("handles references[0] unexpectedly kept %q", dropped)
		}
	}
}

func encodeNoEscapeJSON(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatalf("json encode: %v", err)
	}
	return bytes.TrimSpace(buf.Bytes())
}

func TestListAdvisoryEvidenceDetailFullMatchesEvidenceRow(t *testing.T) {
	t.Parallel()

	row := buildHeavyAdvisoryEvidenceRows(1)[0]
	handler := &Handler{AdvisoryEvidence: &stubEvidenceDetailStore{rows: []advisory.EvidenceRow{row}}}
	mux := http.NewServeMux()
	handler.Mount(mux)

	wantBytes := encodeNoEscapeJSON(t, row)
	for _, target := range []string{
		"/api/v0/supply-chain/advisories/evidence?cve_id=CVE-2026-1000&limit=1",
		"/api/v0/supply-chain/advisories/evidence?cve_id=CVE-2026-1000&limit=1&detail=full",
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", target, w.Code)
		}
		var body struct {
			Detail     string            `json:"detail"`
			Advisories []json.RawMessage `json:"advisories"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: unmarshal: %v", target, err)
		}
		if body.Detail != "full" {
			t.Fatalf("%s: detail = %q, want full", target, body.Detail)
		}
		if len(body.Advisories) != 1 {
			t.Fatalf("%s: len(advisories) = %d, want 1", target, len(body.Advisories))
		}
		if !bytes.Equal(body.Advisories[0], wantBytes) {
			t.Fatalf("%s: full row JSON differs from advisory.EvidenceRow", target)
		}
		var asMap map[string]any
		if err := json.Unmarshal(body.Advisories[0], &asMap); err != nil {
			t.Fatalf("%s: unmarshal row map: %v", target, err)
		}
		for _, forbidden := range []string{
			"source_count", "affected_package_count", "affected_product_count",
			"epss_count", "kev_count", "reference_count", "evidence_fact_count",
			"source_summaries", "epss_summary", "kev_summary",
			"affected_ecosystems", "fixed_versions_available",
		} {
			if _, present := asMap[forbidden]; present {
				t.Errorf("%s: detail=full unexpectedly added %q", target, forbidden)
			}
		}
	}
}
