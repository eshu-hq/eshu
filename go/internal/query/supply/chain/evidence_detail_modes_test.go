// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
)

func TestListAdvisoryEvidenceDetailHandlesUncappedAndEmpty(t *testing.T) {
	t.Parallel()

	t.Run("handles under 20 cap omits evidence_fact_ids omission and truncation flags", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{AdvisoryEvidence: &stubEvidenceDetailStore{
			rows: []advisory.EvidenceRow{
				{
					Key:              "CVE-2026-0001",
					CanonicalID:      "CVE-2026-0001",
					Sources:          []advisory.SourceEvidence{{Source: "nvd", ID: "CVE-2026-0001"}},
					AffectedPackages: []advisory.AffectedPackage{{Source: "osv", Ecosystem: "npm", PackageID: "pkg:npm/a"}},
					AffectedProducts: []advisory.AffectedProduct{{Source: "nvd", Criteria: "cpe:2.3:a:v:p:*", Vulnerable: false}},
					EPSS:             []advisory.EPSSObservation{{Source: "first_epss", Probability: "0.1", Percentile: "0.2", ScoreDate: "2026-05-01"}},
					KEV:              []advisory.KEVObservation{{Source: "cisa_kev", DateAdded: "2026-05-01"}},
					References:       []advisory.ReferenceEvidence{{Source: "nvd", URL: "https://example.org"}},
					EvidenceFactIDs:  []string{"f1", "f2"},
				},
			},
		}}
		mux := http.NewServeMux()
		handler.Mount(mux)

		status, _, env := performAdvisoryEvidenceEnvelopeRequest(
			t, mux, "/api/v0/supply-chain/advisories/evidence?cve_id=CVE-2026-0001&limit=10&detail=handles",
		)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200", status)
		}
		wantOmissions := []querycontract.TruthOmission{
			{Section: "advisories.sources", Detail: "handles", Total: 1},
			{Section: "advisories.affected_packages", Detail: "handles", Total: 1},
			{Section: "advisories.affected_products", Detail: "handles", Total: 1},
			{Section: "advisories.references", Detail: "handles", Total: 1},
		}
		if env.Truth == nil || !reflect.DeepEqual(env.Truth.Omissions, wantOmissions) {
			t.Fatalf("truth.omissions = %#v, want %#v", env.Truth, wantOmissions)
		}
		data, _ := env.Data.(map[string]any)
		row, _ := data["advisories"].([]any)[0].(map[string]any)
		for _, flag := range []string{
			"affected_packages_truncated",
			"affected_products_truncated",
			"references_truncated",
			"evidence_fact_ids_truncated",
		} {
			if _, present := row[flag]; present {
				t.Errorf("row unexpectedly carries %q when under cap", flag)
			}
		}
		if got := row["fixed_versions_available"]; got != false {
			t.Errorf("fixed_versions_available = %#v, want false", got)
		}
	})

	t.Run("summary row with zero nested slices keeps all 7 zero counts and omits drilldown", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{AdvisoryEvidence: &stubEvidenceDetailStore{
			rows: []advisory.EvidenceRow{{Key: "CVE-2026-0009", CanonicalID: "CVE-2026-0009"}},
		}}
		mux := http.NewServeMux()
		handler.Mount(mux)

		status, _, env := performAdvisoryEvidenceEnvelopeRequest(
			t, mux, "/api/v0/supply-chain/advisories/evidence?cve_id=CVE-2026-0009&limit=10&detail=summary",
		)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200", status)
		}
		data, _ := env.Data.(map[string]any)
		if _, present := data["detail_drilldown"]; present {
			t.Errorf("summary row with zero nested slices unexpectedly carried detail_drilldown")
		}
		if env.Truth == nil || len(env.Truth.Omissions) != 0 {
			t.Errorf("summary row with zero nested slices carried omissions: %#v", env.Truth)
		}
		row, _ := data["advisories"].([]any)[0].(map[string]any)
		for _, countKey := range []string{
			"source_count", "affected_package_count", "affected_product_count",
			"epss_count", "kev_count", "reference_count", "evidence_fact_count",
		} {
			if got, ok := row[countKey].(float64); !ok || got != 0 {
				t.Errorf("%s = %#v, want 0", countKey, row[countKey])
			}
		}
		for _, omittedRollup := range []string{"source_summaries", "epss_summary", "kev_summary", "affected_ecosystems"} {
			if _, present := row[omittedRollup]; present {
				t.Errorf("empty summary row unexpectedly carried %q", omittedRollup)
			}
		}
		if got := row["fixed_versions_available"]; got != false {
			t.Errorf("fixed_versions_available = %#v, want false", got)
		}
	})

	t.Run("empty page has no omissions and no detail_drilldown", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{AdvisoryEvidence: &stubEvidenceDetailStore{rows: nil}}
		mux := http.NewServeMux()
		handler.Mount(mux)

		for _, detail := range []string{"summary", "handles"} {
			status, _, env := performAdvisoryEvidenceEnvelopeRequest(
				t, mux, "/api/v0/supply-chain/advisories/evidence?cve_id=CVE-2026-0001&limit=10&detail="+detail,
			)
			if status != http.StatusOK {
				t.Fatalf("detail=%s status = %d, want 200", detail, status)
			}
			data, _ := env.Data.(map[string]any)
			if _, present := data["detail_drilldown"]; present {
				t.Errorf("detail=%s empty page carried detail_drilldown", detail)
			}
			if env.Truth == nil || len(env.Truth.Omissions) != 0 {
				t.Errorf("detail=%s empty page carried omissions: %#v", detail, env.Truth)
			}
			rows, ok := data["advisories"].([]any)
			if !ok || len(rows) != 0 {
				t.Errorf("detail=%s advisories = %#v, want []", detail, data["advisories"])
			}
		}
	})
}

func TestListAdvisoryEvidenceDetailValidation(t *testing.T) {
	t.Parallel()

	handler := &Handler{AdvisoryEvidence: &stubEvidenceDetailStore{
		rows: []advisory.EvidenceRow{{Key: "CVE-2026-0001", CanonicalID: "CVE-2026-0001"}},
	}}
	mux := http.NewServeMux()
	handler.Mount(mux)

	for _, bad := range []string{"invalid", "SUMMARY", "Full", "Handles", "brief"} {
		bad := bad
		t.Run("rejects_"+bad, func(t *testing.T) {
			t.Parallel()
			status, _, env := performAdvisoryEvidenceEnvelopeRequest(
				t, mux, "/api/v0/supply-chain/advisories/evidence?cve_id=CVE-2026-0001&limit=10&detail="+bad,
			)
			if status != http.StatusBadRequest {
				t.Fatalf("detail=%q status = %d, want 400", bad, status)
			}
			if env.Error == nil {
				t.Fatalf("detail=%q error envelope is nil", bad)
			}
			if got, want := env.Error.Code, querycontract.ErrorCodeInvalidArgument; got != want {
				t.Errorf("error.code = %q, want %q", got, want)
			}
			if got, want := env.Error.Message, "detail must be one of: summary, handles, full"; got != want {
				t.Errorf("error.message = %q, want %q", got, want)
			}
			if got, want := env.Error.Capability, advisory.EvidenceCapability; got != want {
				t.Errorf("error.capability = %q, want %q", got, want)
			}
		})
	}

	t.Run("plain HTTP 400 returns fixed detail error message", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/advisories/evidence?cve_id=CVE-2026-0001&limit=10&detail=bogus", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", w.Code)
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got, want := body["detail"], "detail must be one of: summary, handles, full"; got != want {
			t.Fatalf("body.detail = %#v, want %q", got, want)
		}
	})

	t.Run("accepts trimmed lowercase summary", func(t *testing.T) {
		t.Parallel()
		status, _, env := performAdvisoryEvidenceEnvelopeRequest(
			t, mux, "/api/v0/supply-chain/advisories/evidence?cve_id=CVE-2026-0001&limit=10&detail=%20summary%20",
		)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200", status)
		}
		data, _ := env.Data.(map[string]any)
		if got, want := data["detail"], "summary"; got != want {
			t.Fatalf("data.detail = %#v, want %q", got, want)
		}
	})
}
