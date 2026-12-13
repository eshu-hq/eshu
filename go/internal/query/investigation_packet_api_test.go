// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

func TestInvestigationPacketAPISupplyChainMatchesSharedBuilder(t *testing.T) {
	t.Parallel()

	row := exactManifestAndImageExplanationRow()
	filter := packet.ExplanationFilter{FindingID: row.Finding.FindingID}
	readinessSnapshot := packet.ReadinessSnapshot{
		EvidenceSources: []packet.EvidenceFamily{
			{Family: packet.EvidenceFamilyVulnerabilityAdvisory, FactCount: 1, Freshness: packet.FreshnessLabelFresh},
			{Family: packet.EvidenceFamilyPackageConsumption, FactCount: 1, Freshness: packet.FreshnessLabelFresh},
		},
	}
	readiness := packet.BuildReadiness(
		impact.FindingReadinessScope(row.Finding, filter),
		[]packet.FindingResult{packet.FindingResult(row.Finding)},
		false,
		readinessSnapshot,
	)
	truth := BuildTruthEnvelope(
		ProfileProduction,
		supplyChainImpactExplanationCapability,
		TruthBasisSemanticFacts,
		"resolved from one reducer-owned impact finding and its bounded evidence fact ids; reachability and deployment anchors are reported only when evidence exists",
	)
	expected, err := packet.BuildSupplyChainImpactPacket(
		impact.BuildExplanation(filter, row, readiness),
		truth,
		nil,
	)
	if err != nil {
		t.Fatalf("packet.BuildSupplyChainImpactPacket() error = %v", err)
	}
	expected.Pagination = &packet.PacketPagination{Mode: "offset", Returned: len(expected.SourceFacts), Limit: 200, TotalCount: len(expected.SourceFacts), TotalCountAccuracy: "exact", TotalPages: 1, CurrentPage: 1}

	handler := &SupplyChainHandler{
		ImpactExplanations: &recordingSupplyChainImpactExplanationStore{row: row},
		Readiness:          &recordingSupplyChainImpactReadinessStore{snapshot: readinessSnapshot},
		PacketResponder:    NewSupplyChainImpactPacketResponder(),
		Profile:            ProfileProduction,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	got := requestPacket(t, mux, http.MethodGet,
		"/api/v0/investigations/supply-chain/impact/packet?finding_id=finding-1", nil)
	assertPacketJSONEqual(t, got, expected)
}

func TestInvestigationPacketAPISupplyChainScopedRequiresRepositoryBeforeStoreRead(t *testing.T) {
	t.Parallel()

	store := &failingSupplyChainImpactExplanationStore{}
	handler := &SupplyChainHandler{
		ImpactExplanations: store,
		PacketResponder:    NewSupplyChainImpactPacketResponder(),
		Profile:            ProfileProduction,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v0/investigations/supply-chain/impact/packet?finding_id=finding-1", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
		Mode:                 AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo://team/api"},
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	if store.called {
		t.Fatal("impact explanation store was called without a repository-scoped subject")
	}
	var envelope struct {
		Data packet.InvestigationEvidencePacket `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v; body = %s", err, rec.Body.String())
	}
	if got, want := envelope.Data.Refusal, packet.PacketRefusalScopeNotFound; got != want {
		t.Fatalf("refusal = %q, want %q", got, want)
	}
}

func TestInvestigationPacketAPISupplyChainScopedRejectsOutOfGrantRepositoryBeforeStoreRead(t *testing.T) {
	t.Parallel()

	store := &failingSupplyChainImpactExplanationStore{}
	handler := &SupplyChainHandler{
		ImpactExplanations: store,
		PacketResponder:    NewSupplyChainImpactPacketResponder(),
		Profile:            ProfileProduction,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v0/investigations/supply-chain/impact/packet?finding_id=finding-1&repository_id=repo://team/other", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
		Mode:                 AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo://team/api"},
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if got, want := rec.Code, http.StatusNotFound; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	if store.called {
		t.Fatal("impact explanation store was called for an out-of-grant repository selector")
	}
}

func TestInvestigationPacketAPIDeployableUnitMatchesSharedBuilder(t *testing.T) {
	t.Parallel()

	decisions := []AdmissionDecisionReadRow{
		admissionDecisionReadRow("decision-1", "admitted"),
		admissionDecisionReadRow("decision-2", "ambiguous"),
	}
	store := &recordingAdmissionDecisionReadStore{rows: decisions}
	truth := BuildTruthEnvelope(
		ProfileProduction,
		admissionDecisionCapability,
		TruthBasisSemanticFacts,
		"resolved from reducer-owned correlation admission decision read model",
	)
	subject := map[string]string{
		"scope_id":      "git-repository-scope:team/api",
		"generation_id": "generation-1",
		"repository_id": "repo://team/api",
	}
	expected, err := packet.BuildDeployableUnitPacket(
		[]packet.AdmissionDecisionResult{
			admissionDecisionResult(decisions[0]),
			admissionDecisionResult(decisions[1]),
		},
		subject,
		truth,
		nil,
	)
	if err != nil {
		t.Fatalf("packet.BuildDeployableUnitPacket() error = %v", err)
	}
	expected.Pagination = &packet.PacketPagination{
		Mode:               "offset",
		Returned:           len(decisions),
		Limit:              200,
		TotalCount:         len(decisions),
		TotalCountAccuracy: "exact",
		TotalPages:         1,
		CurrentPage:        1,
		HasMore:            false,
	}

	handler := &EvidenceHandler{
		AdmissionDecisions: store,
		Profile:            ProfileProduction,
		PacketResponder:    NewDeployableUnitPacketResponder(),
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	got := requestPacket(t, mux, http.MethodGet,
		"/api/v0/investigations/deployable-unit/packet?scope_id=git-repository-scope:team/api&generation_id=generation-1&repository_id=repo://team/api", nil)
	assertPacketJSONEqual(t, got, expected)
	if got, want := store.lastFilter.Domain, "deployable_unit_correlation"; got != want {
		t.Fatalf("filter.Domain = %q, want %q", got, want)
	}
}

type failingSupplyChainImpactExplanationStore struct {
	called bool
}

func (s *failingSupplyChainImpactExplanationStore) ExplainSupplyChainImpact(
	context.Context,
	packet.ExplanationFilter,
) (impact.ExplanationRow, error) {
	s.called = true
	return impact.ExplanationRow{}, errors.New("broad supply-chain impact explanation read")
}

func TestInvestigationPacketAPIDriftMatchesSharedBuilder(t *testing.T) {
	t.Parallel()

	rows := multiCloudRuntimeDriftFixtureRows()
	views := cloudRuntimeDriftFindingViews(rows)
	truth := BuildTruthEnvelope(
		ProfileProduction,
		cloudRuntimeDriftReadbackCapability,
		TruthBasisSemanticFacts,
		"resolved from active reducer-materialized provider-neutral runtime drift findings (reducer_multi_cloud_runtime_drift_finding)",
	)
	subject := map[string]string{
		"scope_id":           "aws-account-1",
		"provider":           "aws",
		"cloud_resource_uid": "aws:ec2:us-east-1:instance/i-123",
	}
	expected, err := packet.BuildDriftPacket(views, subject, truth, nil)
	if err != nil {
		t.Fatalf("packet.BuildDriftPacket() error = %v", err)
	}
	expected.Pagination = &packet.PacketPagination{
		Mode:               "offset",
		Returned:           len(rows),
		Limit:              200,
		TotalCount:         len(rows),
		TotalCountAccuracy: "exact",
		TotalPages:         1,
		CurrentPage:        1,
		HasMore:            false,
	}

	handler := &CloudRuntimeDriftHandler{
		Store: fakeMultiCloudRuntimeDriftStore{rows: rows},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	got := requestPacket(t, mux, http.MethodGet,
		"/api/v0/investigations/drift/packet?scope_id=aws-account-1&provider=aws&cloud_resource_uid=aws:ec2:us-east-1:instance/i-123", nil)
	assertPacketJSONEqual(t, got, expected)
}

func requestPacket(t *testing.T, handler http.Handler, method, target string, body []byte) packet.InvestigationEvidencePacket {
	t.Helper()

	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	req.Header.Set("Accept", EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}

	var envelope struct {
		Data  json.RawMessage `json:"data"`
		Truth *TruthEnvelope  `json:"truth"`
		Error *ErrorEnvelope  `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v; body = %s", err, rec.Body.String())
	}
	if envelope.Error != nil {
		t.Fatalf("envelope error = %#v", envelope.Error)
	}
	if envelope.Truth == nil {
		t.Fatal("envelope truth = nil, want packet truth")
	}
	var packet packet.InvestigationEvidencePacket
	if err := json.Unmarshal(envelope.Data, &packet); err != nil {
		t.Fatalf("decode packet: %v; data = %s", err, string(envelope.Data))
	}
	return packet
}

func assertPacketJSONEqual(t *testing.T, got, want packet.InvestigationEvidencePacket) {
	t.Helper()

	gotJSON, err := packet.RenderInvestigationPacket(got, packet.InvestigationPacketFormatJSON)
	if err != nil {
		t.Fatalf("render got packet: %v", err)
	}
	wantJSON, err := packet.RenderInvestigationPacket(want, packet.InvestigationPacketFormatJSON)
	if err != nil {
		t.Fatalf("render want packet: %v", err)
	}
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("packet JSON mismatch\ngot:  %s\nwant: %s", gotJSON, wantJSON)
	}
}

type pagedDriftPacketTestStore struct {
	rows []MultiCloudRuntimeDriftFindingRow
}

func (s pagedDriftPacketTestStore) ListActiveMultiCloudRuntimeDriftFindings(
	_ context.Context,
	filter MultiCloudRuntimeDriftFilter,
) ([]MultiCloudRuntimeDriftFindingRow, error) {
	if filter.Offset >= len(s.rows) {
		return nil, nil
	}
	end := filter.Offset + filter.Limit
	if end > len(s.rows) {
		end = len(s.rows)
	}
	return s.rows[filter.Offset:end], nil
}

func (s pagedDriftPacketTestStore) CountActiveMultiCloudRuntimeDriftFindings(
	_ context.Context,
	_ MultiCloudRuntimeDriftFilter,
) (int, error) {
	return 0, errors.New("drift packet must admit through ListActiveMultiCloudRuntimeDriftFindings only")
}

func TestInvestigationPacketAPIDriftPagination(t *testing.T) {
	t.Parallel()

	handler := &CloudRuntimeDriftHandler{
		Store: pagedDriftPacketTestStore{rows: multiCloudRuntimeDriftFixtureRows()},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	for _, bad := range []string{
		"/api/v0/investigations/drift/packet?scope_id=aws-account-1&limit=0",
		"/api/v0/investigations/drift/packet?scope_id=aws-account-1&limit=501",
		"/api/v0/investigations/drift/packet?scope_id=aws-account-1&offset=-1",
		"/api/v0/investigations/drift/packet?scope_id=aws-account-1&offset=10001",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400; body=%s", bad, rec.Code, rec.Body.String())
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v0/investigations/drift/packet?scope_id=aws-account-1&limit=1&offset=0", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	data := env.Data.(map[string]any)
	if data["count"] != float64(1) || data["limit"] != float64(1) || data["offset"] != float64(0) || data["truncated"] != true || data["next_offset"] != float64(1) {
		t.Fatalf("unexpected drift packet pagination fields: %#v", data)
	}
	pm, ok := data["pagination"].(map[string]any)
	if !ok || pm["mode"] != "offset" || pm["total_count"] != float64(2) || pm["total_count_accuracy"] != "lower_bound" || pm["has_more"] != true {
		t.Fatalf("pagination = %#v", data["pagination"])
	}

	reqLast := httptest.NewRequest(http.MethodGet, "/api/v0/investigations/drift/packet?scope_id=aws-account-1&limit=1&offset=1", nil)
	reqLast.Header.Set("Accept", EnvelopeMIMEType)
	recLast := httptest.NewRecorder()
	mux.ServeHTTP(recLast, reqLast)
	if recLast.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200; body=%s", recLast.Code, recLast.Body.String())
	}
	var envLast ResponseEnvelope
	if err := json.Unmarshal(recLast.Body.Bytes(), &envLast); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	dataLast := envLast.Data.(map[string]any)
	pmLast, ok := dataLast["pagination"].(map[string]any)
	if !ok || pmLast["mode"] != "offset" || pmLast["total_count"] != float64(2) || pmLast["total_count_accuracy"] != "exact" || pmLast["has_more"] != false {
		t.Fatalf("terminal pagination = %#v", dataLast["pagination"])
	}
}

func TestInvestigationPacketAPIDriftPaginationWalksAllFindingsWithoutSkips(t *testing.T) {
	t.Parallel()

	makeRows := func(n int) []MultiCloudRuntimeDriftFindingRow {
		rows := make([]MultiCloudRuntimeDriftFindingRow, 0, n)
		for i := 0; i < n; i++ {
			rows = append(rows, MultiCloudRuntimeDriftFindingRow{
				FactID:           fmt.Sprintf("fact-%03d", i),
				ScopeID:          "aws-account-1",
				GenerationID:     "gen-1",
				SourceSystem:     "aws",
				Provider:         "aws",
				CloudResourceUID: fmt.Sprintf("aws:ec2:us-east-1:instance/i-%03d", i),
				FindingKind:      "unmanaged_cloud_resource",
				ManagementStatus: "unmanaged",
				Confidence:       1.0,
			})
		}
		return rows
	}

	cases := []struct {
		name      string
		total     int
		baseQuery string
	}{
		{
			name:      "default_limit_over_200_findings",
			total:     250,
			baseQuery: "scope_id=aws-account-1",
		},
		{
			name:      "explicit_limit_500_over_200_findings",
			total:     250,
			baseQuery: "scope_id=aws-account-1&limit=500",
		},
		{
			name:      "max_source_facts_below_requested_limit",
			total:     100,
			baseQuery: "scope_id=aws-account-1&limit=100&max_source_facts=40",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			handler := &CloudRuntimeDriftHandler{
				Store: pagedDriftPacketTestStore{rows: makeRows(tc.total)},
			}
			mux := http.NewServeMux()
			handler.Mount(mux)

			var (
				seenFacts     []string
				seenDecisions []string
				offset        int
				pages         int
			)
			for {
				pages++
				if pages > 20 {
					t.Fatalf("exceeded expected page budget at offset=%d", offset)
				}
				target := fmt.Sprintf("/api/v0/investigations/drift/packet?%s&offset=%d", tc.baseQuery, offset)
				req := httptest.NewRequest(http.MethodGet, target, nil)
				req.Header.Set("Accept", EnvelopeMIMEType)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("status=%d, want 200; body=%s", rec.Code, rec.Body.String())
				}

				var env struct {
					Data struct {
						packet.InvestigationEvidencePacket
						Count      int            `json:"count"`
						Limit      int            `json:"limit"`
						Offset     int            `json:"offset"`
						Truncated  bool           `json:"truncated"`
						NextOffset *int           `json:"next_offset"`
						Pagination map[string]any `json:"pagination"`
					} `json:"data"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
					t.Fatalf("unmarshal: %v", err)
				}
				if len(env.Data.SourceFacts) != env.Data.Count {
					t.Fatalf("len(source_facts)=%d != count=%d on page %d", len(env.Data.SourceFacts), env.Data.Count, pages)
				}
				if len(env.Data.ReducerDecisions) != env.Data.Count {
					t.Fatalf("len(reducer_decisions)=%d != count=%d on page %d", len(env.Data.ReducerDecisions), env.Data.Count, pages)
				}
				for _, sf := range env.Data.SourceFacts {
					seenFacts = append(seenFacts, sf.FactID)
				}
				for _, rd := range env.Data.ReducerDecisions {
					seenDecisions = append(seenDecisions, rd.Subject)
				}
				if !env.Data.Truncated {
					if env.Data.NextOffset != nil {
						t.Fatalf("terminal page should omit next_offset, got %d", *env.Data.NextOffset)
					}
					if env.Data.Pagination["next_args"] != nil {
						t.Fatalf("terminal page should omit pagination.next_args, got %#v", env.Data.Pagination["next_args"])
					}
					break
				}
				if env.Data.NextOffset == nil {
					t.Fatalf("truncated page %d missing next_offset", pages)
				}
				nextArgs, ok := env.Data.Pagination["next_args"].(map[string]any)
				if !ok || int(nextArgs["offset"].(float64)) != *env.Data.NextOffset {
					t.Fatalf("pagination.next_args=%#v, want offset=%d", env.Data.Pagination["next_args"], *env.Data.NextOffset)
				}
				offset = *env.Data.NextOffset
			}

			if len(seenFacts) != tc.total {
				t.Fatalf("collected %d source_facts across %d pages, want %d", len(seenFacts), pages, tc.total)
			}
			for i := 0; i < tc.total; i++ {
				wantFact := fmt.Sprintf("fact-%03d", i)
				if seenFacts[i] != wantFact {
					t.Fatalf("source_fact[%d] = %q, want %q", i, seenFacts[i], wantFact)
				}
				wantSubject := fmt.Sprintf("aws:ec2:us-east-1:instance/i-%03d", i)
				if seenDecisions[i] != wantSubject {
					t.Fatalf("reducer_decision[%d] = %q, want %q", i, seenDecisions[i], wantSubject)
				}
			}
		})
	}
}
