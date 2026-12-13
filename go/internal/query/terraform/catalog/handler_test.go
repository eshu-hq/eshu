// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fakeStore struct {
	providerPage      terraformcatalog.ProviderPage
	providerExcluded  terraformcatalog.ExcludedSummary
	modulePage        terraformcatalog.ModulePage
	moduleExcluded    terraformcatalog.ExcludedSummary
	consumerCounts    map[string]int
	consumerCountsErr error
	edges             []terraformcatalog.ModuleRelationshipEdge
	err               error
	providerCalls     int
	moduleCalls       int
	lastProvFilter    terraformcatalog.ProviderFilter
	lastModFilter     terraformcatalog.ModuleFilter
}

func (f *fakeStore) ListProviders(_ context.Context, filter terraformcatalog.ProviderFilter) (terraformcatalog.ProviderPage, error) {
	f.providerCalls++
	f.lastProvFilter = filter
	return f.providerPage, f.err
}

func (f *fakeStore) CountExcludedProviders(_ context.Context, _ terraformcatalog.ProviderFilter) (terraformcatalog.ExcludedSummary, error) {
	return f.providerExcluded, f.err
}

func (f *fakeStore) ListModules(_ context.Context, filter terraformcatalog.ModuleFilter) (terraformcatalog.ModulePage, error) {
	f.moduleCalls++
	f.lastModFilter = filter
	return f.modulePage, f.err
}

func (f *fakeStore) CountExcludedModules(_ context.Context, _ terraformcatalog.ModuleFilter) (terraformcatalog.ExcludedSummary, error) {
	return f.moduleExcluded, f.err
}

func (f *fakeStore) ListModuleConsumerCounts(_ context.Context, _ []string, _ terraformcatalog.ModuleFilter) (map[string]int, error) {
	if f.consumerCountsErr != nil {
		return nil, f.consumerCountsErr
	}
	return f.consumerCounts, f.err
}

func (f *fakeStore) ListActiveUsesModuleRelationships(_ context.Context, _ []string) ([]terraformcatalog.ModuleRelationshipEdge, error) {
	return f.edges, f.err
}

func newTestMux(store Store, profile querycontract.QueryProfile) *http.ServeMux {
	mux := http.NewServeMux()
	h := &Handler{Store: store, Profile: profile}
	h.Mount(mux)
	return mux
}

func scopedRequest(method, target string, repoIDs, scopeIDs []string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	ctx := auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: repoIDs,
		AllowedScopeIDs:      scopeIDs,
	})
	return req.WithContext(ctx)
}

func TestListProvidersNormalizesSourceAndReturnsExcluded(t *testing.T) {
	t.Parallel()

	maj, minV, pat := 5, 4, 0
	store := &fakeStore{
		providerPage: terraformcatalog.ProviderPage{
			Rows: []terraformcatalog.ProviderDeclarationRow{{
				ScopeID:        "git:repo-a",
				GenerationID:   "gen-1",
				RepoID:         "repo-a",
				RelativePath:   ".terraform.lock.hcl",
				LineNumber:     1,
				ProviderName:   "aws",
				ProviderSource: "registry.terraform.io/hashicorp/aws",
				SourceKind:     terraformcatalog.ProviderSourceKindLockfile,
				RawVersion:     "5.4.0",
				SpecKind:       terraformcatalog.SpecKindExact,
				VersionMajor:   &maj,
				VersionMinor:   &minV,
				VersionPatch:   &pat,
			}},
			Truncated:  true,
			NextCursor: &terraformcatalog.ProviderCursor{ProviderSource: "registry.terraform.io/hashicorp/aws", RepoID: "repo-a"},
		},
		providerExcluded: terraformcatalog.ExcludedSummary{
			Total:      2,
			BySpecKind: map[string]int{"range": 1, "unresolved": 1},
		},
	}

	mux := newTestMux(store, querycontract.ProfileProduction)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v0/terraform/providers?provider_source=hashicorp/aws&version_below=5.10&limit=1", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if store.lastProvFilter.ProviderSource != "registry.terraform.io/hashicorp/aws" {
		t.Fatalf("normalized provider_source = %q, want registry.terraform.io/hashicorp/aws", store.lastProvFilter.ProviderSource)
	}
	if len(store.lastProvFilter.VersionBounds) != 2 || store.lastProvFilter.VersionBounds[0] != 5 || store.lastProvFilter.VersionBounds[1] != 10 {
		t.Fatalf("version bounds = %v, want [5 10]", store.lastProvFilter.VersionBounds)
	}

	var envelope struct {
		Data struct {
			Providers  []terraformcatalog.ProviderDeclarationRow `json:"providers"`
			Count      int                                       `json:"count"`
			Truncated  bool                                      `json:"truncated"`
			NextCursor string                                    `json:"next_cursor"`
			Excluded   terraformcatalog.ExcludedSummary          `json:"excluded_from_comparison"`
			Reasons    []string                                  `json:"partial_reasons"`
			Pagination struct {
				Mode               string         `json:"mode"`
				Returned           int            `json:"returned"`
				Limit              int            `json:"limit"`
				TotalCountAccuracy string         `json:"total_count_accuracy"`
				HasMore            bool           `json:"has_more"`
				NextArgs           map[string]any `json:"next_args"`
			} `json:"pagination"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if envelope.Data.Count != 1 || !envelope.Data.Truncated || envelope.Data.NextCursor == "" {
		t.Fatalf("unexpected page metadata: %+v", envelope.Data)
	}
	if envelope.Data.Pagination.Mode != "cursor" || !envelope.Data.Pagination.HasMore || envelope.Data.Pagination.TotalCountAccuracy != "lower_bound" {
		t.Fatalf("unexpected canonical pagination: %+v", envelope.Data.Pagination)
	}
	if got, _ := envelope.Data.Pagination.NextArgs["cursor"].(string); got != envelope.Data.NextCursor {
		t.Fatalf("pagination.next_args = %+v, want cursor=%q", envelope.Data.Pagination.NextArgs, envelope.Data.NextCursor)
	}
	if envelope.Data.Excluded.Total != 2 || len(envelope.Data.Reasons) != 2 {
		t.Fatalf("excluded = %+v reasons = %v", envelope.Data.Excluded, envelope.Data.Reasons)
	}
}

func TestListProvidersEmptyGrantSkipsBackendWithNoBackendRead(t *testing.T) {
	t.Parallel()

	store := &fakeStore{}
	mux := newTestMux(store, querycontract.ProfileProduction)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, scopedRequest(http.MethodGet, "/api/v0/terraform/providers", nil, nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if store.providerCalls != 0 {
		t.Fatalf("store.ListProviders called %d times, want 0 for empty grant", store.providerCalls)
	}
	var env map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	truth := env["truth"].(map[string]any)
	if truth["basis"] != string(querycontract.TruthBasisNoBackendRead) {
		t.Fatalf("truth.basis = %v, want %q", truth["basis"], querycontract.TruthBasisNoBackendRead)
	}
	pm := env["data"].(map[string]any)["pagination"].(map[string]any)
	if pm["mode"] != "cursor" || pm["total_count"].(float64) != 0 || pm["total_count_accuracy"] != "exact" || pm["has_more"] != false {
		t.Fatalf("empty grant pagination = %+v", pm)
	}
}

func TestListModulesResolvesAndRedactsInternalRepoIDUnderScopedGrant(t *testing.T) {
	t.Parallel()

	details, _ := json.Marshal(map[string]any{
		"evidence_preview": []map[string]any{
			{
				"kind": "terraform_module_source",
				"details": map[string]any{
					"module_name": "net",
					"source_ref":  "git::https://github.com/acme/tf-net.git?ref=v1.2.0",
					"file_path":   "main.tf",
				},
			},
		},
	})
	store := &fakeStore{
		modulePage: terraformcatalog.ModulePage{
			Rows: []terraformcatalog.ModuleDeclarationRow{{
				ScopeID:          "git:repo-consumer",
				GenerationID:     "gen-1",
				RepoID:           "repo-consumer",
				RelativePath:     "main.tf",
				LineNumber:       10,
				ModuleName:       "net",
				Source:           "git::https://github.com/acme/tf-net.git?ref=v1.2.0",
				NormalizedSource: "github.com/acme/tf-net",
				SourceKind:       terraformcatalog.ModuleSourceKindGit,
				RawVersion:       "v1.2.0",
				SpecKind:         terraformcatalog.SpecKindExact,
			}},
		},
		consumerCounts: map[string]int{"github.com/acme/tf-net": 3},
		edges: []terraformcatalog.ModuleRelationshipEdge{{
			SourceRepoID: "repo-consumer",
			TargetRepoID: "repo-internal-net",
			DetailsJSON:  details,
		}},
	}
	mux := newTestMux(store, querycontract.ProfileProduction)

	// Unscoped / granted both consumer & target: resolved_repo_id is populated.
	recGranted := httptest.NewRecorder()
	mux.ServeHTTP(recGranted, scopedRequest(http.MethodGet, "/api/v0/terraform/modules", []string{"repo-consumer", "repo-internal-net"}, nil))
	if recGranted.Code != http.StatusOK {
		t.Fatalf("granted status = %d, want 200", recGranted.Code)
	}
	var grantedResp struct {
		Data struct {
			Modules []terraformcatalog.ModuleDeclarationRow `json:"modules"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recGranted.Body.Bytes(), &grantedResp); err != nil {
		t.Fatalf("unmarshal granted: %v", err)
	}
	if got := grantedResp.Data.Modules[0].ResolvedRepoID; got != "repo-internal-net" {
		t.Fatalf("granted resolved_repo_id = %q, want repo-internal-net", got)
	}
	if got := grantedResp.Data.Modules[0].ConsumerCount; got != 3 {
		t.Fatalf("granted consumer_count = %d, want 3", got)
	}

	// Scoped to ONLY repo-consumer (NOT repo-internal-net): resolved_repo_id MUST be redacted!
	recRedacted := httptest.NewRecorder()
	mux.ServeHTTP(recRedacted, scopedRequest(http.MethodGet, "/api/v0/terraform/modules", []string{"repo-consumer"}, nil))
	if recRedacted.Code != http.StatusOK {
		t.Fatalf("redacted status = %d, want 200", recRedacted.Code)
	}
	var redactedResp struct {
		Data struct {
			Modules []terraformcatalog.ModuleDeclarationRow `json:"modules"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recRedacted.Body.Bytes(), &redactedResp); err != nil {
		t.Fatalf("unmarshal redacted: %v", err)
	}
	if got := redactedResp.Data.Modules[0].ResolvedRepoID; got != "" {
		t.Fatalf("redacted resolved_repo_id = %q, want empty string for ungranted target repo", got)
	}
}

func TestListModulesGroupBySourceAndSourceVersionPopulatesAndRedactsResolvedRepoID(t *testing.T) {
	t.Parallel()

	details, _ := json.Marshal(map[string]any{
		"evidence_preview": []map[string]any{
			{
				"kind": "terraform_module_source",
				"details": map[string]any{
					"module_name": "net",
					"source_ref":  "git::https://github.com/acme/tf-net.git?ref=v1.2.0",
					"file_path":   "main.tf",
				},
			},
		},
	})
	maj, minV, pat := 1, 2, 0
	for _, groupBy := range []string{terraformcatalog.GroupBySource, terraformcatalog.GroupBySourceVersion} {
		t.Run("group_by="+groupBy, func(t *testing.T) {
			t.Parallel()

			store := &fakeStore{
				modulePage: terraformcatalog.ModulePage{
					Groups: []terraformcatalog.ModuleGroupRow{{
						NormalizedSource: "github.com/acme/tf-net",
						SourceKind:       terraformcatalog.ModuleSourceKindGit,
						RawVersion:       "v1.2.0",
						SpecKind:         terraformcatalog.SpecKindExact,
						VersionMajor:     &maj,
						VersionMinor:     &minV,
						VersionPatch:     &pat,
						DeclarationCount: 2,
						ConsumerCount:    1,
						ConsumerRepoIDs:  []string{"repo-consumer"},
					}},
				},
				edges: []terraformcatalog.ModuleRelationshipEdge{{
					SourceRepoID: "repo-consumer",
					TargetRepoID: "repo-internal-net",
					DetailsJSON:  details,
				}},
			}
			mux := newTestMux(store, querycontract.ProfileProduction)

			// Granted both consumer and target: resolved_repo_id populates and wire shape stays clean.
			recGranted := httptest.NewRecorder()
			mux.ServeHTTP(recGranted, scopedRequest(
				http.MethodGet,
				"/api/v0/terraform/modules?group_by="+groupBy,
				[]string{"repo-consumer", "repo-internal-net"},
				nil,
			))
			if recGranted.Code != http.StatusOK {
				t.Fatalf("granted status = %d, want 200; body=%s", recGranted.Code, recGranted.Body.String())
			}
			var grantedResp struct {
				Data struct {
					Groups []map[string]any `json:"groups"`
				} `json:"data"`
			}
			if err := json.Unmarshal(recGranted.Body.Bytes(), &grantedResp); err != nil {
				t.Fatalf("unmarshal granted: %v", err)
			}
			if len(grantedResp.Data.Groups) != 1 {
				t.Fatalf("granted groups count = %d, want 1", len(grantedResp.Data.Groups))
			}
			if got := grantedResp.Data.Groups[0]["resolved_repo_id"]; got != "repo-internal-net" {
				t.Fatalf("granted group_by=%s resolved_repo_id = %v, want repo-internal-net", groupBy, got)
			}
			if _, leaked := grantedResp.Data.Groups[0]["ConsumerRepoIDs"]; leaked {
				t.Fatalf("internal ConsumerRepoIDs leaked into JSON response: %+v", grantedResp.Data.Groups[0])
			}
			if _, leaked := grantedResp.Data.Groups[0]["consumer_repo_ids"]; leaked {
				t.Fatalf("internal consumer_repo_ids leaked into JSON response: %+v", grantedResp.Data.Groups[0])
			}

			// Scoped to ONLY repo-consumer (NOT repo-internal-net): resolved_repo_id MUST be redacted!
			recRedacted := httptest.NewRecorder()
			mux.ServeHTTP(recRedacted, scopedRequest(
				http.MethodGet,
				"/api/v0/terraform/modules?group_by="+groupBy,
				[]string{"repo-consumer"},
				nil,
			))
			if recRedacted.Code != http.StatusOK {
				t.Fatalf("redacted status = %d, want 200; body=%s", recRedacted.Code, recRedacted.Body.String())
			}
			var redactedResp struct {
				Data struct {
					Groups []terraformcatalog.ModuleGroupRow `json:"groups"`
				} `json:"data"`
			}
			if err := json.Unmarshal(recRedacted.Body.Bytes(), &redactedResp); err != nil {
				t.Fatalf("unmarshal redacted: %v", err)
			}
			if len(redactedResp.Data.Groups) != 1 {
				t.Fatalf("redacted groups count = %d, want 1", len(redactedResp.Data.Groups))
			}
			if got := redactedResp.Data.Groups[0].ResolvedRepoID; got != "" {
				t.Fatalf("redacted group_by=%s resolved_repo_id = %q, want empty string for ungranted target repo", groupBy, got)
			}
		})
	}
}

func TestCursorBindsAndValidatesGroupBy(t *testing.T) {
	t.Parallel()

	provCur, err := encodeProviderCursor(&terraformcatalog.ProviderCursor{
		ProviderSource: "registry.terraform.io/hashicorp/aws",
	}, terraformcatalog.GroupByProviderSource)
	if err != nil {
		t.Fatalf("encodeProviderCursor: %v", err)
	}
	modCur, err := encodeModuleCursor(&terraformcatalog.ModuleCursor{
		NormalizedSource: "github.com/acme/tf-net",
		SourceKind:       terraformcatalog.ModuleSourceKindGit,
	}, terraformcatalog.GroupBySource)
	if err != nil {
		t.Fatalf("encodeModuleCursor: %v", err)
	}

	store := &fakeStore{}
	mux := newTestMux(store, querycontract.ProfileProduction)

	// Mismatched group_by must be rejected with 400.
	for _, path := range []string{
		"/api/v0/terraform/providers?group_by=none&cursor=" + provCur,
		"/api/v0/terraform/providers?group_by=repo&cursor=" + provCur,
		"/api/v0/terraform/modules?group_by=none&cursor=" + modCur,
		"/api/v0/terraform/modules?group_by=repo&cursor=" + modCur,
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("mismatched cursor %s status = %d, want 400; body=%s", path, rec.Code, rec.Body.String())
		}
	}

	// Matching group_by succeeds and forwards decoded cursor to store.
	recProv := httptest.NewRecorder()
	mux.ServeHTTP(recProv, httptest.NewRequest(http.MethodGet, "/api/v0/terraform/providers?group_by=provider_source&cursor="+provCur, nil))
	if recProv.Code != http.StatusOK {
		t.Fatalf("matching provider cursor status = %d, want 200; body=%s", recProv.Code, recProv.Body.String())
	}
	if store.lastProvFilter.Cursor == nil || store.lastProvFilter.Cursor.GroupBy != terraformcatalog.GroupByProviderSource {
		t.Fatalf("decoded provider cursor = %+v, want GroupBy=%q", store.lastProvFilter.Cursor, terraformcatalog.GroupByProviderSource)
	}

	recMod := httptest.NewRecorder()
	mux.ServeHTTP(recMod, httptest.NewRequest(http.MethodGet, "/api/v0/terraform/modules?group_by=source&cursor="+modCur, nil))
	if recMod.Code != http.StatusOK {
		t.Fatalf("matching module cursor status = %d, want 200; body=%s", recMod.Code, recMod.Body.String())
	}
	if store.lastModFilter.Cursor == nil || store.lastModFilter.Cursor.GroupBy != terraformcatalog.GroupBySource {
		t.Fatalf("decoded module cursor = %+v, want GroupBy=%q", store.lastModFilter.Cursor, terraformcatalog.GroupBySource)
	}
}

func TestValidationProfileAndBackendErrors(t *testing.T) {
	t.Parallel()

	// 400: mutually exclusive version_below and major_below
	mux := newTestMux(&fakeStore{}, querycontract.ProfileProduction)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/terraform/providers?version_below=5.0&major_below=5", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mutually exclusive status = %d, want 400", rec.Code)
	}

	// 400: major_below overflow beyond int32 / maxVersionDigits
	for _, bad := range []string{"999999999999", "2147483648", "-1", "5.5", "abc"} {
		recBad := httptest.NewRecorder()
		mux.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, "/api/v0/terraform/providers?major_below="+bad, nil))
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("major_below=%q status = %d, want 400", bad, recBad.Code)
		}
	}

	// 400: empty cursor ({} -> e30) rejected on both endpoints
	for _, path := range []string{
		"/api/v0/terraform/providers?cursor=e30",
		"/api/v0/terraform/modules?cursor=e30",
	} {
		recCur := httptest.NewRecorder()
		mux.ServeHTTP(recCur, httptest.NewRequest(http.MethodGet, path, nil))
		if recCur.Code != http.StatusBadRequest {
			t.Fatalf("empty cursor %s status = %d, want 400", path, recCur.Code)
		}
	}

	// 501: local_lightweight unsupported
	muxLight := newTestMux(&fakeStore{}, querycontract.ProfileLocalLightweight)
	recLight := httptest.NewRecorder()
	muxLight.ServeHTTP(recLight, httptest.NewRequest(http.MethodGet, "/api/v0/terraform/modules", nil))
	if recLight.Code != http.StatusNotImplemented {
		t.Fatalf("local_lightweight status = %d, want 501", recLight.Code)
	}

	// 503: nil store
	muxNil := newTestMux(nil, querycontract.ProfileProduction)
	recNil := httptest.NewRecorder()
	muxNil.ServeHTTP(recNil, httptest.NewRequest(http.MethodGet, "/api/v0/terraform/providers", nil))
	if recNil.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil store status = %d, want 503", recNil.Code)
	}

	// 500: store error uses fixed message
	muxErr := newTestMux(&fakeStore{err: errors.New("secret db details")}, querycontract.ProfileProduction)
	recErr := httptest.NewRecorder()
	muxErr.ServeHTTP(recErr, httptest.NewRequest(http.MethodGet, "/api/v0/terraform/providers", nil))
	if recErr.Code != http.StatusInternalServerError {
		t.Fatalf("store error status = %d, want 500", recErr.Code)
	}
}

func collectQueryDurationMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]string {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	outcomesByOp := map[string]string{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_terraform_catalog_query_duration_seconds" {
				continue
			}
			hist := m.Data.(metricdata.Histogram[float64])
			for _, pt := range hist.DataPoints {
				op, _ := pt.Attributes.Value("operation")
				outcome, _ := pt.Attributes.Value("outcome")
				outcomesByOp[op.AsString()] = outcome.AsString()
			}
		}
	}
	return outcomesByOp
}

func TestListModulesConsumerCountRecordsTelemetryAndDegradedReason(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name              string
		consumerCounts    map[string]int
		consumerCountsErr error
		wantOutcome       string
		wantDegraded      bool
	}{
		{
			name:              "error sets degraded reason and records error telemetry",
			consumerCountsErr: errors.New("consumer count query timed out"),
			wantOutcome:       "error",
			wantDegraded:      true,
		},
		{
			name:           "success records ok telemetry without degraded reason",
			consumerCounts: map[string]int{"github.com/acme/tf-net": 2},
			wantOutcome:    "ok",
			wantDegraded:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
			inst, err := telemetry.NewInstruments(provider.Meter("test"))
			if err != nil {
				t.Fatalf("NewInstruments: %v", err)
			}

			store := &fakeStore{
				modulePage: terraformcatalog.ModulePage{
					Rows: []terraformcatalog.ModuleDeclarationRow{{
						ScopeID:          "git:repo-consumer",
						GenerationID:     "gen-1",
						RepoID:           "repo-consumer",
						RelativePath:     "main.tf",
						LineNumber:       10,
						ModuleName:       "net",
						Source:           "git::https://github.com/acme/tf-net.git?ref=v1.2.0",
						NormalizedSource: "github.com/acme/tf-net",
						SourceKind:       terraformcatalog.ModuleSourceKindGit,
						RawVersion:       "v1.2.0",
						SpecKind:         terraformcatalog.SpecKindExact,
					}},
				},
				consumerCounts:    tc.consumerCounts,
				consumerCountsErr: tc.consumerCountsErr,
			}
			mux := http.NewServeMux()
			(&Handler{Store: store, Profile: querycontract.ProfileProduction, Instruments: inst}).Mount(mux)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v0/terraform/modules", nil)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}

			var env struct {
				Data struct {
					Reasons []string `json:"partial_reasons"`
				} `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			hasDegraded := slices.Contains(env.Data.Reasons, "terraform_module_consumer_counts_unavailable")
			if hasDegraded != tc.wantDegraded {
				t.Fatalf("partial_reasons = %v, has consumer_counts_unavailable=%v, want %v", env.Data.Reasons, hasDegraded, tc.wantDegraded)
			}

			outcomesByOp := collectQueryDurationMetrics(t, reader)
			if got := outcomesByOp["module_consumer_counts"]; got != tc.wantOutcome {
				t.Fatalf("operation module_consumer_counts outcome = %q, want %q (all=%v)", got, tc.wantOutcome, outcomesByOp)
			}
			if got := outcomesByOp["module_relationships"]; got != "ok" {
				t.Fatalf("operation module_relationships outcome = %q, want ok (all=%v)", got, outcomesByOp)
			}
		})
	}
}
