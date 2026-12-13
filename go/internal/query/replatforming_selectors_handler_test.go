// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

type fakeReplatformingSelectorStore struct {
	page              ReplatformingSelectorPage
	requested         int
	requestedScopeIDs []string
	selectorCalls     int
	selectorErr       error
}

func (f *fakeReplatformingSelectorStore) ListUnmanagedCloudResources(context.Context, IaCManagementFilter) ([]IaCManagementFindingRow, error) {
	return nil, nil
}

func (f *fakeReplatformingSelectorStore) CountUnmanagedCloudResources(context.Context, IaCManagementFilter) (int, error) {
	return 0, nil
}

func (f *fakeReplatformingSelectorStore) ListReplatformingSelectors(
	_ context.Context,
	limit int,
	allowedScopeIDs []string,
) (ReplatformingSelectorPage, error) {
	f.requested = limit
	f.requestedScopeIDs = append([]string(nil), allowedScopeIDs...)
	f.selectorCalls++
	return f.page, f.selectorErr
}

func TestReplatformingSelectorsHandlerListsBoundedAuthorizedChoices(t *testing.T) {
	t.Parallel()

	store := &fakeReplatformingSelectorStore{page: ReplatformingSelectorPage{
		Scopes: []ReplatformingSelectorScope{
			{ScopeID: "aws:123456789012:us-east-1:lambda", AccountID: "123456789012", Region: "us-east-1", Service: "lambda", FindingCount: 3},
			{ScopeID: "aws:123456789012:us-west-2:s3", AccountID: "123456789012", Region: "us-west-2", Service: "s3", FindingCount: 0},
		},
		Truncated: true,
	}}
	handler := &IaCHandler{Management: store, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/replatforming/selectors?limit=2", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	recorder := httptest.NewRecorder()

	mux.ServeHTTP(recorder, req)

	if got, want := recorder.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, recorder.Body.String())
	}
	if got, want := store.requested, 2; got != want {
		t.Fatalf("selector limit = %d, want %d", got, want)
	}
	var envelope ResponseEnvelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	if envelope.Truth == nil || envelope.Truth.Capability != replatformingSelectorInventoryCapability {
		t.Fatalf("truth = %#v, want selector-inventory capability", envelope.Truth)
	}
	data := envelope.Data.(map[string]any)
	if got, want := int(data["count"].(float64)), 2; got != want {
		t.Fatalf("count = %d, want %d", got, want)
	}
	if got, want := data["truncated"], true; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}
	if got, want := data["readiness"].(map[string]any)["state"], "ready"; got != want {
		t.Fatalf("readiness.state = %#v, want %#v", got, want)
	}
	scopes := data["scopes"].([]any)
	first := scopes[0].(map[string]any)
	if got, want := first["label"], "lambda in us-east-1 (account ...9012)"; got != want {
		t.Fatalf("first scope label = %#v, want %#v", got, want)
	}
	second := scopes[1].(map[string]any)
	if got, want := second["finding_count"], float64(0); got != want {
		t.Fatalf("second finding_count = %#v, want authoritative zero", got)
	}
	if got, want := data["supported_scope_kinds"], []any{"account", "region", "service"}; !equalJSONValues(got, want) {
		t.Fatalf("supported_scope_kinds = %#v, want %#v", got, want)
	}
	if got, want := data["finding_kinds"], []any{
		"ambiguous_cloud_resource",
		"orphaned_cloud_resource",
		"unmanaged_cloud_resource",
		"unknown_cloud_resource",
	}; !equalJSONValues(got, want) {
		t.Fatalf("finding_kinds = %#v, want %#v", got, want)
	}
}

func TestReplatformingSelectorsHandlerDistinguishesMissingCollectorEvidence(t *testing.T) {
	t.Parallel()

	store := &fakeReplatformingSelectorStore{}
	handler := &IaCHandler{Management: store, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/replatforming/selectors", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	recorder := httptest.NewRecorder()

	mux.ServeHTTP(recorder, req)

	var envelope ResponseEnvelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	readiness := envelope.Data.(map[string]any)["readiness"].(map[string]any)
	if got, want := readiness["state"], "collector_evidence_absent"; got != want {
		t.Fatalf("readiness.state = %#v, want %#v", got, want)
	}
	if got := readiness["next_action"]; got == "" {
		t.Fatal("readiness.next_action is empty, want useful collector action")
	}
}

func TestReplatformingSelectorsHandlerPassesScopedAWSGrantsToStore(t *testing.T) {
	t.Parallel()

	store := &fakeReplatformingSelectorStore{}
	handler := &IaCHandler{Management: store, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/replatforming/selectors", nil)
	req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
		Mode:                 AuthModeScoped,
		AllowedScopeIDs:      []string{"git-repository-scope:example", "aws:123456789012:us-east-1:lambda", "aws:invalid", "aws:210987654321:us-west-2:s3"},
		AllowedRepositoryIDs: []string{"repository:r_example"},
	}))
	recorder := httptest.NewRecorder()

	mux.ServeHTTP(recorder, req)

	if got, want := recorder.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, recorder.Body.String())
	}
	if got, want := store.requestedScopeIDs, []string{
		"aws:123456789012:us-east-1:lambda",
		"aws:210987654321:us-west-2:s3",
	}; !slices.Equal(got, want) {
		t.Fatalf("allowed scope ids = %#v, want %#v", got, want)
	}
}

func TestReplatformingSelectorsHandlerRejectsScopedNonAWSGrantsWithoutStoreRead(t *testing.T) {
	t.Parallel()

	store := &fakeReplatformingSelectorStore{}
	handler := &IaCHandler{Management: store, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/replatforming/selectors", nil)
	req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
		Mode:            AuthModeScoped,
		AllowedScopeIDs: []string{"git-repository-scope:example", "aws:not-a-collector-scope"},
	}))
	req.Header.Set("Accept", EnvelopeMIMEType)
	recorder := httptest.NewRecorder()

	mux.ServeHTTP(recorder, req)

	if got, want := recorder.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, recorder.Body.String())
	}
	if got := store.selectorCalls; got != 0 {
		t.Fatalf("selector store calls = %d, want 0 for non-AWS scope grants", got)
	}
	var envelope ResponseEnvelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	data := envelope.Data.(map[string]any)
	if got, want := data["readiness"].(map[string]any)["state"], "no_authorized_scopes"; got != want {
		t.Fatalf("readiness.state = %#v, want %#v", got, want)
	}
}

func TestReplatformingSelectorLabelHandlesMissingAccountID(t *testing.T) {
	t.Parallel()

	got := replatformingSelectorLabel(ReplatformingSelectorScope{
		Region:  "us-east-1",
		Service: "lambda",
	})
	if want := "lambda in us-east-1 (account unknown)"; got != want {
		t.Fatalf("replatformingSelectorLabel() = %q, want %q", got, want)
	}
}

func TestReplatformingSelectorLabelHandles3PartRegionalScopes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		scope ReplatformingSelectorScope
		want  string
	}{
		{
			name: "3part_known_account",
			scope: ReplatformingSelectorScope{
				ScopeID:   "aws:123456789012:us-east-1",
				AccountID: "123456789012",
				Region:    "us-east-1",
				Service:   "",
			},
			want: "us-east-1 (account ...9012)",
		},
		{
			name: "3part_unknown_account",
			scope: ReplatformingSelectorScope{
				ScopeID:   "aws:123456789012:us-east-1",
				AccountID: "",
				Region:    "us-east-1",
				Service:   "",
			},
			want: "us-east-1 (account unknown)",
		},
		{
			name: "4part_known_account",
			scope: ReplatformingSelectorScope{
				ScopeID:   "aws:123456789012:us-east-1:lambda",
				AccountID: "123456789012",
				Region:    "us-east-1",
				Service:   "lambda",
			},
			want: "lambda in us-east-1 (account ...9012)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := replatformingSelectorLabel(tc.scope)
			if got != tc.want {
				t.Fatalf("replatformingSelectorLabel(%+v) = %q, want %q", tc.scope, got, tc.want)
			}
			if strings.Contains(strings.ToLower(got), "all services") {
				t.Fatalf("replatformingSelectorLabel(%+v) = %q, must not claim all services", tc.scope, got)
			}
		})
	}
}

func TestReplatformingSelectorsHandlerPassesScoped3PartAnd4PartAWSGrantsToStore(t *testing.T) {
	t.Parallel()

	store := &fakeReplatformingSelectorStore{}
	handler := &IaCHandler{Management: store, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/replatforming/selectors", nil)
	req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
		Mode: AuthModeScoped,
		AllowedScopeIDs: []string{
			"git-repository-scope:example",
			"aws:123456789012:us-east-1",
			"aws:123456789012:us-east-1:",
			"aws:123456789012:us-east-1:lambda",
			"aws:123456789012:",
			"aws:123456789012:us-east-1:lambda:extra",
			"aws:invalid",
		},
	}))
	recorder := httptest.NewRecorder()

	mux.ServeHTTP(recorder, req)

	if got, want := recorder.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, recorder.Body.String())
	}
	if got, want := store.requestedScopeIDs, []string{
		"aws:123456789012:us-east-1",
		"aws:123456789012:us-east-1:lambda",
	}; !slices.Equal(got, want) {
		t.Fatalf("allowed scope ids = %#v, want %#v", got, want)
	}
}

func TestReplatformingSelectorsHandlerRejectsTrailingColonScopedGrantWithoutStoreRead(t *testing.T) {
	t.Parallel()

	store := &fakeReplatformingSelectorStore{}
	handler := &IaCHandler{Management: store, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/replatforming/selectors", nil)
	req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
		Mode:            AuthModeScoped,
		AllowedScopeIDs: []string{"aws:123456789012:us-east-1:"},
	}))
	req.Header.Set("Accept", EnvelopeMIMEType)
	recorder := httptest.NewRecorder()

	mux.ServeHTTP(recorder, req)

	if got, want := recorder.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, recorder.Body.String())
	}
	if got := store.selectorCalls; got != 0 {
		t.Fatalf("selector store calls = %d, want 0 for malformed trailing-colon scope grant", got)
	}
	var envelope ResponseEnvelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	data := envelope.Data.(map[string]any)
	if got, want := data["readiness"].(map[string]any)["state"], "no_authorized_scopes"; got != want {
		t.Fatalf("readiness.state = %#v, want %#v", got, want)
	}
}

func TestReplatformingSelectorsHandlerRenders3PartRegionalScopeLabel(t *testing.T) {
	t.Parallel()

	store := &fakeReplatformingSelectorStore{page: ReplatformingSelectorPage{
		Scopes: []ReplatformingSelectorScope{
			{ScopeID: "aws:123456789012:us-east-1", AccountID: "123456789012", Region: "us-east-1", Service: "", FindingCount: 2},
			{ScopeID: "aws:123456789012:us-east-1:ec2", AccountID: "123456789012", Region: "us-east-1", Service: "ec2", FindingCount: 1},
		},
	}}
	handler := &IaCHandler{Management: store, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/replatforming/selectors", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	recorder := httptest.NewRecorder()

	mux.ServeHTTP(recorder, req)

	if got, want := recorder.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, recorder.Body.String())
	}
	var envelope ResponseEnvelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	scopes := envelope.Data.(map[string]any)["scopes"].([]any)
	if got, want := scopes[0].(map[string]any)["label"], "us-east-1 (account ...9012)"; got != want {
		t.Fatalf("3-part scope label = %#v, want %#v", got, want)
	}
	if got, want := scopes[1].(map[string]any)["label"], "ec2 in us-east-1 (account ...9012)"; got != want {
		t.Fatalf("4-part scope label = %#v, want %#v", got, want)
	}
}

func TestReplatformingSelectorsHandlerReturnsEmptyWithoutStoreForScopedRepositoryOnlyGrant(t *testing.T) {
	t.Parallel()

	store := &fakeReplatformingSelectorStore{}
	handler := &IaCHandler{Management: store, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/replatforming/selectors", nil)
	req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
		Mode:                 AuthModeScoped,
		AllowedRepositoryIDs: []string{"repository:r_example"},
	}))
	req.Header.Set("Accept", EnvelopeMIMEType)
	recorder := httptest.NewRecorder()

	mux.ServeHTTP(recorder, req)

	if got, want := recorder.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, recorder.Body.String())
	}
	if got := store.selectorCalls; got != 0 {
		t.Fatalf("selector store calls = %d, want 0 for unprovable AWS scope grants", got)
	}
	var envelope ResponseEnvelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	data := envelope.Data.(map[string]any)
	if got, want := int(data["count"].(float64)), 0; got != want {
		t.Fatalf("count = %d, want %d", got, want)
	}
	if got, want := data["readiness"].(map[string]any)["state"], "no_authorized_scopes"; got != want {
		t.Fatalf("readiness.state = %#v, want %#v", got, want)
	}
}

func equalJSONValues(got, want any) bool {
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	return string(gotJSON) == string(wantJSON)
}

type pagedFakeReplatformingSelectorStore struct {
	fakeReplatformingSelectorStore
	requestedOffset int
}

func (f *pagedFakeReplatformingSelectorStore) ListReplatformingSelectorsPage(
	ctx context.Context,
	limit int,
	offset int,
	allowedScopeIDs []string,
) (ReplatformingSelectorPage, error) {
	f.requestedOffset = offset
	return f.ListReplatformingSelectors(ctx, limit, allowedScopeIDs)
}

func TestReplatformingSelectorsHandlerSupportsOffsetAndPaginationMetadata(t *testing.T) {
	t.Parallel()

	store := &pagedFakeReplatformingSelectorStore{
		fakeReplatformingSelectorStore: fakeReplatformingSelectorStore{
			page: ReplatformingSelectorPage{
				Scopes: []ReplatformingSelectorScope{
					{ScopeID: "aws:123456789012:us-east-1:lambda", AccountID: "123456789012", Region: "us-east-1", Service: "lambda", FindingCount: 3},
					{ScopeID: "aws:123456789012:us-west-2:s3", AccountID: "123456789012", Region: "us-west-2", Service: "s3", FindingCount: 1},
				},
				Truncated: true,
			},
		},
	}
	handler := &IaCHandler{Management: store, Profile: ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/replatforming/selectors?limit=2&offset=2", nil)
	req.Header.Set("Accept", EnvelopeMIMEType)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, req)

	if got, want := recorder.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, recorder.Body.String())
	}
	if got, want := store.requested, 2; got != want {
		t.Fatalf("selector limit = %d, want %d", got, want)
	}
	if got, want := store.requestedOffset, 2; got != want {
		t.Fatalf("selector offset = %d, want %d", got, want)
	}
	var envelope ResponseEnvelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	data := envelope.Data.(map[string]any)
	if got, want := int(data["offset"].(float64)), 2; got != want {
		t.Fatalf("offset = %d, want %d", got, want)
	}
	if got, want := int(data["next_offset"].(float64)), 4; got != want {
		t.Fatalf("next_offset = %d, want %d", got, want)
	}
	pageMeta, ok := data["pagination"].(map[string]any)
	if !ok {
		t.Fatalf("pagination = %#v, want object", data["pagination"])
	}
	if got, want := pageMeta["mode"], "offset"; got != want {
		t.Fatalf("pagination.mode = %#v, want %#v", got, want)
	}
	if got, want := pageMeta["has_more"], true; got != want {
		t.Fatalf("pagination.has_more = %#v, want %#v", got, want)
	}

	for _, bad := range []string{"-1", "10001", "abc"} {
		badReq := httptest.NewRequest(http.MethodGet, "/api/v0/replatforming/selectors?offset="+bad, nil)
		badRec := httptest.NewRecorder()
		mux.ServeHTTP(badRec, badReq)
		if got, want := badRec.Code, http.StatusBadRequest; got != want {
			t.Fatalf("offset=%s status = %d, want %d; body = %s", bad, got, want, badRec.Body.String())
		}
	}

	capReq := httptest.NewRequest(http.MethodGet, "/api/v0/replatforming/selectors?limit=2&offset=9999", nil)
	capReq.Header.Set("Accept", EnvelopeMIMEType)
	capRec := httptest.NewRecorder()
	mux.ServeHTTP(capRec, capReq)
	if got, want := capRec.Code, http.StatusOK; got != want {
		t.Fatalf("cap offset status = %d, want %d; body = %s", got, want, capRec.Body.String())
	}
	var capEnv ResponseEnvelope
	if err := json.Unmarshal(capRec.Body.Bytes(), &capEnv); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	capData := capEnv.Data.(map[string]any)
	if capData["truncated"] != true {
		t.Fatalf("expected truncated=true near offset cap: %#v", capData)
	}
	if _, hasNext := capData["next_offset"]; hasNext {
		t.Fatalf("expected next_offset withheld past offset cap, got %#v", capData["next_offset"])
	}
	capMeta := capData["pagination"].(map[string]any)
	if capMeta["has_more"] != true {
		t.Fatalf("expected pagination.has_more=true near offset cap: %#v", capMeta)
	}
	if _, hasNextArgs := capMeta["next_args"]; hasNextArgs {
		t.Fatalf("expected pagination.next_args withheld past offset cap, got %#v", capMeta["next_args"])
	}
}
