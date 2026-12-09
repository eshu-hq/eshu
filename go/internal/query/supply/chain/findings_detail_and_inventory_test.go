// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

type stubImpactAggregateStore struct {
	lastDimension impact.InventoryDimension
	rows          []impact.InventoryRow
}

func (s *stubImpactAggregateStore) CountSupplyChainImpactFindings(_ context.Context, _ impact.AggregateFilter) (impact.AggregateCount, error) {
	return impact.AggregateCount{}, nil
}

func (s *stubImpactAggregateStore) SupplyChainImpactInventory(
	_ context.Context,
	_ impact.AggregateFilter,
	dim impact.InventoryDimension,
	_ int,
	_ int,
) (impact.AggregateInventoryPage, error) {
	s.lastDimension = dim
	return impact.AggregateInventoryPage{
		Rows:      s.rows,
		Freshness: impact.AggregateFreshness{State: "fresh"},
	}, nil
}

type stubImpactFindingStore struct {
	rows []impact.FindingRow
}

func (s *stubImpactFindingStore) ListSupplyChainImpactFindings(_ context.Context, _ impact.FindingFilter) ([]impact.FindingRow, error) {
	return s.rows, nil
}

type stubRepoNameContentStore struct {
	querycontract.ContentStore
	entries []querycontract.RepositoryCatalogEntry
	err     error
}

func (s *stubRepoNameContentStore) MatchRepositoriesByIDs(_ context.Context, _ []string) ([]querycontract.RepositoryCatalogEntry, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.entries, nil
}

func TestSupplyChainImpactInventoryCVEAndPackageDimensions(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		groupBy string
		wantDim impact.InventoryDimension
		value   string
	}{
		{"cve_id", impact.InventoryByCVE, "CVE-2024-3094"},
		{"package_id", impact.InventoryByPackage, "pkg:npm/xz-utils"},
	} {
		agg := &stubImpactAggregateStore{
			rows: []impact.InventoryRow{
				{Dimension: tc.wantDim, Value: tc.value, Count: 4},
			},
		}
		h := &Handler{
			ImpactAggregates: agg,
			Profile:          querycontract.ProfileProduction,
		}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/inventory?group_by="+tc.groupBy, nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("group_by=%s status = %d, want 200; body=%s", tc.groupBy, rec.Code, rec.Body.String())
		}
		if agg.lastDimension != tc.wantDim {
			t.Fatalf("store dimension = %q, want %q", agg.lastDimension, tc.wantDim)
		}
		var env struct {
			Data struct {
				GroupBy string                `json:"group_by"`
				Buckets []impact.InventoryRow `json:"buckets"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.GroupBy != tc.groupBy || len(env.Data.Buckets) != 1 || env.Data.Buckets[0].Value != tc.value {
			t.Fatalf("inventory response = %+v", env.Data)
		}
	}
}

func TestSupplyChainImpactFindingsDetailModesAndRepoNameHydration(t *testing.T) {
	t.Parallel()

	h := &Handler{
		ImpactFindings: &stubImpactFindingStore{
			rows: []impact.FindingRow{
				{
					FindingID:       "finding-1",
					CVEID:           "CVE-2024-3094",
					RepositoryID:    "repo-1",
					PackageID:       "pkg:npm/xz-utils",
					PackageName:     "xz-utils",
					Ecosystem:       "npm",
					ObservedVersion: "5.6.0",
					FixedVersion:    "5.6.2",
					Status:          "affected_exact",
					PriorityBucket:  "critical",
					PriorityScore:   95,
					EvidencePath:    []string{"hop1", "hop2"},
					EvidenceFactIDs: []string{"fact-1", "fact-2"},
				},
			},
		},
		Content: &stubRepoNameContentStore{
			entries: []querycontract.RepositoryCatalogEntry{
				{ID: "repo-1", Name: "payments", RepoSlug: "acme/payments"},
			},
		},
		Profile: querycontract.ProfileProduction,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	// Invalid detail returns 400.
	badReq := httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings?cve_id=CVE-2024-3094&limit=10&detail=invalid", nil)
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid detail status = %d, want 400", badRec.Code)
	}

	// detail=handles projects compact rows with hydrated repository_name and truth.omissions.
	req := httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings?cve_id=CVE-2024-3094&limit=10&detail=handles", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail=handles status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Detail   string           `json:"detail"`
			Findings []map[string]any `json:"findings"`
		} `json:"data"`
		Truth querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.Data.Detail != "handles" || len(env.Data.Findings) != 1 {
		t.Fatalf("data = %+v", env.Data)
	}
	if env.Data.Findings[0]["repository_name"] != "acme/payments" {
		t.Fatalf("repository_name = %v, want acme/payments", env.Data.Findings[0]["repository_name"])
	}
	if _, hasEvidence := env.Data.Findings[0]["evidence_fact_ids"]; hasEvidence {
		t.Fatalf("detail=handles should omit evidence_fact_ids")
	}
	if len(env.Truth.Omissions) == 0 {
		t.Fatalf("expected truth.omissions on detail=handles")
	}
}

func TestSupplyChainImpactFindingsRepoNameHydrationErrorAndEmptyGrantDetail(t *testing.T) {
	t.Parallel()

	t.Run("content_store_error_records_repository_name_omission", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			ImpactFindings: &stubImpactFindingStore{
				rows: []impact.FindingRow{
					{
						FindingID:    "finding-err-1",
						CVEID:        "CVE-2024-3094",
						RepositoryID: "repo-1",
						Status:       "affected_exact",
					},
				},
			},
			Content: &stubRepoNameContentStore{err: errors.New("content db timeout")},
			Profile: querycontract.ProfileProduction,
		}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings?cve_id=CVE-2024-3094&limit=10&detail=full", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Truth querycontract.TruthEnvelope `json:"truth"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		foundOmission := false
		for _, om := range env.Truth.Omissions {
			if om.Section == "findings.repository_name" {
				foundOmission = true
				break
			}
		}
		if !foundOmission {
			t.Fatalf("expected truth.omissions entry for findings.repository_name, got %+v", env.Truth.Omissions)
		}
	})

	t.Run("scoped_empty_grant_includes_detail_mode", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			Profile: querycontract.ProfileProduction,
		}
		mux := http.NewServeMux()
		h.Mount(mux)

		emptyCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
			Mode: auth.AuthModeScoped,
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings?cve_id=CVE-2024-3094&limit=10&detail=handles", nil).WithContext(emptyCtx)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data struct {
				Detail string `json:"detail"`
				Count  int    `json:"count"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.Detail != "handles" || env.Data.Count != 0 {
			t.Fatalf("empty-grant data = %+v, want detail=handles count=0", env.Data)
		}
	})
}
