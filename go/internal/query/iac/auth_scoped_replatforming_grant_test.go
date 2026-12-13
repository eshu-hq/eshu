// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// #5167 W4 two-tenant grant proof for the iac/replatforming AWS-scope-filtered
// route family: find_unmanaged_resources, get_iac_management_status,
// explain_iac_management_status, propose_terraform_import_plan,
// compose_replatforming_plan, get_replatforming_rollups, and
// find_unmanaged_resource_owners. All seven share one choke point --
// normalizeIaCManagementRequest -> bindIaCManagementFilterAccess ->
// ManagementStore.{List,Count}UnmanagedCloudResources (management.go)
// -- so a single fakeIaCManagementStore (management_test.go) whose
// List/Count faithfully mirror postgres.AWSCloudRuntimeDriftFindingStore's
// grant-intersection contract (aws_cloud_runtime_drift_findings.go) proves
// every route's binding.
//
// Both assertions below are mutation-sensitive by construction:
//   - Removing a handler's bindIaCManagementFilterAccess call leaves
//     filter.Scoped at its zero value (false), which fakeIaCManagementStore
//     treats as "unrestricted" (matching pre-#5167-W4 production behavior),
//     so the cross-tenant finding leaks into the response and the "response
//     never contains the other-tenant ARN" assertion fails.
//   - Removing bindIaCManagementFilterAccess also means an empty-grant caller
//     never sets filter.Scoped, so fakeIaCManagementStore's zero-rows-without-
//     touching-the-store guard never engages and dbTouched flips true,
//     failing the short-circuit assertion.
//
// A same-AWS-account, different-region/team scope pair is used for the two
// synthetic findings (rather than two different AWS accounts) because that is
// the harder case: an account_id-only filter cannot distinguish the two rows
// on its own, so the ONLY thing preventing the cross-tenant leak is the exact
// scope-id grant intersection under test.
const (
	iacGrantTestAccountID    = "111111111111"
	iacGrantTestGrantedScope = "aws:111111111111:us-east-1:lambda"
	iacGrantTestOtherScope   = "aws:111111111111:us-west-2:lambda"
	iacGrantTestGrantedARN   = "arn:aws:lambda:us-east-1:111111111111:function:tenant-a-fn"
	iacGrantTestOtherARN     = "arn:aws:lambda:us-west-2:111111111111:function:tenant-b-fn"
)

func iacGrantTestFindings() []ManagementFindingRow {
	return []ManagementFindingRow{
		{
			ID:               iacGrantTestGrantedARN,
			ARN:              iacGrantTestGrantedARN,
			ScopeID:          iacGrantTestGrantedScope,
			AccountID:        iacGrantTestAccountID,
			Region:           "us-east-1",
			FindingKind:      FindingKindUnmanagedCloudResource,
			ManagementStatus: ManagementStatusCloudOnly,
			ResourceType:     "lambda",
			ResourceID:       "tenant-a-fn",
		},
		{
			ID:               iacGrantTestOtherARN,
			ARN:              iacGrantTestOtherARN,
			ScopeID:          iacGrantTestOtherScope,
			AccountID:        iacGrantTestAccountID,
			Region:           "us-west-2",
			FindingKind:      FindingKindUnmanagedCloudResource,
			ManagementStatus: ManagementStatusCloudOnly,
			ResourceType:     "lambda",
			ResourceID:       "tenant-b-fn",
		},
	}
}

func iacGrantScopedAuthContext(allowedScopeIDs []string) auth.AuthContext {
	return auth.AuthContext{
		Mode:            auth.AuthModeScoped,
		TenantID:        "tenant-a",
		WorkspaceID:     "workspace-a",
		AllowedScopeIDs: allowedScopeIDs,
	}
}

type iacManagementFamilyRoute struct {
	name string
	path string
	body map[string]any
	// includesRawARN is true when the route's response body embeds each
	// finding's raw arn field, so the test can assert directly on the
	// tenant-a/tenant-b ARN strings. The rollup route only ever emits
	// aggregate counts (dimensions, source_state_totals) -- never a raw ARN --
	// by design, so its row-data proof instead checks total_findings_count.
	includesRawARN bool
}

// iacManagementFamilyRoutes lists the five bulk-page routes on the shared
// ManagementFilter choke point. get_iac_management_status and
// explain_iac_management_status are exact single-finding lookups with a
// different request shape and are covered separately below
// (TestIaCManagementStatusRoutesEnforceScopeGrant).
func iacManagementFamilyRoutes() []iacManagementFamilyRoute {
	return []iacManagementFamilyRoute{
		{
			name:           "find_unmanaged_resources",
			path:           "/api/v0/iac/unmanaged-resources",
			body:           map[string]any{"account_id": iacGrantTestAccountID},
			includesRawARN: true,
		},
		{
			name:           "propose_terraform_import_plan",
			path:           "/api/v0/iac/terraform-import-plan/candidates",
			body:           map[string]any{"account_id": iacGrantTestAccountID},
			includesRawARN: true,
		},
		{
			name:           "compose_replatforming_plan",
			path:           ReplatformingPlanRoute,
			body:           map[string]any{"account_id": iacGrantTestAccountID, "scope_kind": "account"},
			includesRawARN: true,
		},
		{
			name: "get_replatforming_rollups",
			path: "/api/v0/replatforming/rollups",
			body: map[string]any{"account_id": iacGrantTestAccountID},
		},
		{
			name:           "find_unmanaged_resource_owners",
			path:           "/api/v0/replatforming/ownership-packets",
			body:           map[string]any{"account_id": iacGrantTestAccountID},
			includesRawARN: true,
		},
	}
}

// iacManagementFamilyTotalFindingsCount extracts the response envelope's
// data.total_findings_count field, the one row-data signal every route in
// iacManagementFamilyRoutes() reports regardless of whether it also embeds
// raw ARNs.
func iacManagementFamilyTotalFindingsCount(t *testing.T, body []byte) int {
	t.Helper()
	var envelope querycontract.ResponseEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	data, ok := envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("envelope.Data = %#v, want map[string]any", envelope.Data)
	}
	count, ok := data["total_findings_count"].(float64)
	if !ok {
		t.Fatalf("data[total_findings_count] = %#v, want a number", data["total_findings_count"])
	}
	return int(count)
}

func newIaCManagementRouteRequest(t *testing.T, path string, body map[string]any, authCtx *auth.AuthContext) *http.Request {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("json.Marshal(body) error = %v, want nil", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	if authCtx != nil {
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), *authCtx))
	}
	return req
}

// TestIaCManagementFamilyRoutesFilterByScopeGrant proves axis (b): a caller
// granted only the tenant-a AWS scope never sees the tenant-b finding, even
// though both findings satisfy the request's account_id filter and both live
// in the same fakeIaCManagementStore.
func TestIaCManagementFamilyRoutesFilterByScopeGrant(t *testing.T) {
	t.Parallel()

	for _, route := range iacManagementFamilyRoutes() {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()

			store := fakeIaCManagementStore{rows: iacGrantTestFindings()}
			handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Management: store}
			mux := http.NewServeMux()
			handler.Mount(mux)

			authCtx := iacGrantScopedAuthContext([]string{iacGrantTestGrantedScope})
			req := newIaCManagementRouteRequest(t, route.path, route.body, &authCtx)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if got, want := rec.Code, http.StatusOK; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
			}
			if got, want := iacManagementFamilyTotalFindingsCount(t, rec.Body.Bytes()), 1; got != want {
				t.Fatalf("total_findings_count = %d, want %d (only the granted-scope finding): %s", got, want, rec.Body.String())
			}
			body := rec.Body.String()
			if route.includesRawARN && !strings.Contains(body, iacGrantTestGrantedARN) {
				t.Fatalf("response missing granted-scope ARN %q: %s", iacGrantTestGrantedARN, body)
			}
			if strings.Contains(body, iacGrantTestOtherARN) {
				t.Fatalf("response leaked out-of-grant ARN %q: %s", iacGrantTestOtherARN, body)
			}
			var env querycontract.ResponseEnvelope
			_ = json.Unmarshal(rec.Body.Bytes(), &env)
			pm, ok := env.Data.(map[string]any)["pagination"].(map[string]any)
			if !ok || pm["mode"] != "offset" || pm["total_count"].(float64) != 1 || pm["total_count_accuracy"] != "exact" {
				t.Fatalf("%s missing exact pagination metadata: %+v", route.name, pm)
			}
		})
	}
}

// TestIaCManagementFamilyRoutesEmptyGrantShortCircuits proves axis (a): a
// scoped caller with no granted AWS collector scope gets a bounded empty
// result AND fakeIaCManagementStore never touches its backing rows (the same
// no-query-on-empty-grant guarantee
// postgres.AWSCloudRuntimeDriftFindingStore.{List,Count}ActiveFindings
// implement) -- not "query then filter to empty."
func TestIaCManagementFamilyRoutesEmptyGrantShortCircuits(t *testing.T) {
	t.Parallel()

	for _, route := range iacManagementFamilyRoutes() {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()

			var dbTouched bool
			store := fakeIaCManagementStore{rows: iacGrantTestFindings(), dbTouched: &dbTouched}
			handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Management: store}
			mux := http.NewServeMux()
			handler.Mount(mux)

			authCtx := iacGrantScopedAuthContext(nil)
			req := newIaCManagementRouteRequest(t, route.path, route.body, &authCtx)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if got, want := rec.Code, http.StatusOK; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
			}
			if dbTouched {
				t.Fatal("dbTouched = true, want false -- an empty scoped grant must skip the store read entirely, not query then filter to empty")
			}
			body := rec.Body.String()
			if strings.Contains(body, iacGrantTestGrantedARN) || strings.Contains(body, iacGrantTestOtherARN) {
				t.Fatalf("response leaked a finding for an empty-grant caller: %s", body)
			}
		})
	}
}

// TestIaCManagementStatusRoutesEnforceScopeGrant covers get_iac_management_status
// and explain_iac_management_status: exact single-ARN lookups where the sharper
// attack is a caller who already knows the out-of-grant resource's ARN and
// requests it directly. Both routes must return "no finding" for a granted
// account_id + an out-of-grant ARN, and the real finding only for the granted
// ARN.
func TestIaCManagementStatusRoutesEnforceScopeGrant(t *testing.T) {
	t.Parallel()

	for _, path := range []string{
		"/api/v0/iac/management-status",
		"/api/v0/iac/management-status/explain",
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			t.Run("out_of_grant_arn_returns_no_finding", func(t *testing.T) {
				t.Parallel()
				store := fakeIaCManagementStore{rows: iacGrantTestFindings()}
				handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Management: store}
				mux := http.NewServeMux()
				handler.Mount(mux)

				authCtx := iacGrantScopedAuthContext([]string{iacGrantTestGrantedScope})
				body := map[string]any{"account_id": iacGrantTestAccountID, "arn": iacGrantTestOtherARN}
				req := newIaCManagementRouteRequest(t, path, body, &authCtx)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)

				if got, want := rec.Code, http.StatusOK; got != want {
					t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
				}
				// The response's top-level "arn" field intentionally echoes the
				// caller's own request.ARN regardless of grant outcome (the
				// caller already knows the ARN they asked for), so the leak
				// signal is "finding" (must be nil) and total_findings_count
				// (must be 0, not 1 -- 1 would mean the store matched the
				// out-of-grant row and only the response projection hid it).
				var envelope querycontract.ResponseEnvelope
				if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
					t.Fatalf("json.Unmarshal() error = %v, want nil", err)
				}
				data := envelope.Data.(map[string]any)
				if data["finding"] != nil {
					t.Fatalf("finding = %#v, want nil for an out-of-grant ARN", data["finding"])
				}
				if got, want := data["total_findings_count"], float64(0); got != want {
					t.Fatalf("total_findings_count = %#v, want %#v -- the out-of-grant row must never match the store read", got, want)
				}
			})

			t.Run("in_grant_arn_returns_finding", func(t *testing.T) {
				t.Parallel()
				store := fakeIaCManagementStore{rows: iacGrantTestFindings()}
				handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Management: store}
				mux := http.NewServeMux()
				handler.Mount(mux)

				authCtx := iacGrantScopedAuthContext([]string{iacGrantTestGrantedScope})
				body := map[string]any{"account_id": iacGrantTestAccountID, "arn": iacGrantTestGrantedARN}
				req := newIaCManagementRouteRequest(t, path, body, &authCtx)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)

				if got, want := rec.Code, http.StatusOK; got != want {
					t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
				}
				if !strings.Contains(rec.Body.String(), iacGrantTestGrantedARN) {
					t.Fatalf("response missing granted finding: %s", rec.Body.String())
				}
			})

			t.Run("empty_grant_short_circuits", func(t *testing.T) {
				t.Parallel()
				var dbTouched bool
				store := fakeIaCManagementStore{rows: iacGrantTestFindings(), dbTouched: &dbTouched}
				handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Management: store}
				mux := http.NewServeMux()
				handler.Mount(mux)

				authCtx := iacGrantScopedAuthContext(nil)
				body := map[string]any{"account_id": iacGrantTestAccountID, "arn": iacGrantTestGrantedARN}
				req := newIaCManagementRouteRequest(t, path, body, &authCtx)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)

				if got, want := rec.Code, http.StatusOK; got != want {
					t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
				}
				if dbTouched {
					t.Fatal("dbTouched = true, want false for an empty scoped grant")
				}
			})
		})
	}
}

// TestIaCManagementFamilyRoutesUnscopedCallerUnaffected proves an all-scopes
// caller (no auth.AuthContext, matching a shared-key/admin token) sees every
// finding regardless of AWS scope -- the #5167 W4 change must not narrow
// existing shared-key behavior.
func TestIaCManagementFamilyRoutesUnscopedCallerUnaffected(t *testing.T) {
	t.Parallel()

	for _, route := range iacManagementFamilyRoutes() {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()

			store := fakeIaCManagementStore{rows: iacGrantTestFindings()}
			handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Management: store}
			mux := http.NewServeMux()
			handler.Mount(mux)

			req := newIaCManagementRouteRequest(t, route.path, route.body, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if got, want := rec.Code, http.StatusOK; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
			}
			if got, want := iacManagementFamilyTotalFindingsCount(t, rec.Body.Bytes()), 2; got != want {
				t.Fatalf("total_findings_count = %d, want %d (both findings, unscoped caller): %s", got, want, rec.Body.String())
			}
			body := rec.Body.String()
			if route.includesRawARN && (!strings.Contains(body, iacGrantTestGrantedARN) || !strings.Contains(body, iacGrantTestOtherARN)) {
				t.Fatalf("unscoped caller must see every finding, got: %s", body)
			}
		})
	}
}

func TestBindIaCManagementFilterAccessAccepts3PartAndRejectsTrailingColon(t *testing.T) {
	t.Parallel()

	ctx := auth.ContextWithAuthContext(context.Background(), iacGrantScopedAuthContext([]string{
		"git-repository-scope:example",
		"aws:111111111111:us-east-1",
		"aws:111111111111:us-east-1:",
		"aws:111111111111:us-east-1:ec2",
		"aws:111111111111",
		"aws:111111111111:us-east-1:ec2:extra",
	}))
	filter := bindIaCManagementFilterAccess(ctx, ManagementFilter{AccountID: iacGrantTestAccountID})
	if !filter.Scoped {
		t.Fatal("filter.Scoped = false, want true")
	}
	want := []string{
		"aws:111111111111:us-east-1",
		"aws:111111111111:us-east-1:ec2",
	}
	if !slices.Equal(filter.AllowedScopeIDs, want) {
		t.Fatalf("filter.AllowedScopeIDs = %#v, want %#v", filter.AllowedScopeIDs, want)
	}
}

func TestIaCManagementRoutesAccept3PartRegionalScopeGrantAndRejectTrailingColon(t *testing.T) {
	t.Parallel()

	const (
		granted3PartScope = "aws:111111111111:us-east-1"
		other3PartScope   = "aws:111111111111:us-west-2"
		trailingColon     = "aws:111111111111:us-east-1:"
	)
	findings := []ManagementFindingRow{
		{
			ID:               iacGrantTestGrantedARN,
			ARN:              iacGrantTestGrantedARN,
			ScopeID:          granted3PartScope,
			AccountID:        iacGrantTestAccountID,
			Region:           "us-east-1",
			FindingKind:      FindingKindUnmanagedCloudResource,
			ManagementStatus: ManagementStatusCloudOnly,
			ResourceType:     "lambda",
			ResourceID:       "tenant-a-fn",
		},
		{
			ID:               iacGrantTestOtherARN,
			ARN:              iacGrantTestOtherARN,
			ScopeID:          other3PartScope,
			AccountID:        iacGrantTestAccountID,
			Region:           "us-west-2",
			FindingKind:      FindingKindUnmanagedCloudResource,
			ManagementStatus: ManagementStatusCloudOnly,
			ResourceType:     "lambda",
			ResourceID:       "tenant-b-fn",
		},
	}

	for _, route := range iacManagementFamilyRoutes() {
		t.Run(route.name+"_3part_granted", func(t *testing.T) {
			t.Parallel()
			store := fakeIaCManagementStore{rows: findings}
			handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Management: store}
			mux := http.NewServeMux()
			handler.Mount(mux)

			authCtx := iacGrantScopedAuthContext([]string{granted3PartScope})
			req := newIaCManagementRouteRequest(t, route.path, route.body, &authCtx)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if got, want := rec.Code, http.StatusOK; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
			}
			if got, want := iacManagementFamilyTotalFindingsCount(t, rec.Body.Bytes()), 1; got != want {
				t.Fatalf("total_findings_count = %d, want %d: %s", got, want, rec.Body.String())
			}
			body := rec.Body.String()
			if route.includesRawARN && !strings.Contains(body, iacGrantTestGrantedARN) {
				t.Fatalf("response missing granted 3-part scope ARN %q: %s", iacGrantTestGrantedARN, body)
			}
			if strings.Contains(body, iacGrantTestOtherARN) {
				t.Fatalf("response leaked out-of-grant 3-part scope ARN %q: %s", iacGrantTestOtherARN, body)
			}
		})

		t.Run(route.name+"_trailing_colon_rejected", func(t *testing.T) {
			t.Parallel()
			var dbTouched bool
			store := fakeIaCManagementStore{rows: findings, dbTouched: &dbTouched}
			handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Management: store}
			mux := http.NewServeMux()
			handler.Mount(mux)

			authCtx := iacGrantScopedAuthContext([]string{trailingColon})
			req := newIaCManagementRouteRequest(t, route.path, route.body, &authCtx)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if got, want := rec.Code, http.StatusOK; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
			}
			if dbTouched {
				t.Fatal("dbTouched = true, want false for malformed trailing-colon grant")
			}
		})
	}

	for _, path := range []string{
		"/api/v0/iac/management-status",
		"/api/v0/iac/management-status/explain",
	} {
		t.Run(path+"_3part_granted", func(t *testing.T) {
			t.Parallel()
			store := fakeIaCManagementStore{rows: findings}
			handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Management: store}
			mux := http.NewServeMux()
			handler.Mount(mux)

			authCtx := iacGrantScopedAuthContext([]string{granted3PartScope})
			body := map[string]any{"account_id": iacGrantTestAccountID, "arn": iacGrantTestGrantedARN}
			req := newIaCManagementRouteRequest(t, path, body, &authCtx)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if got, want := rec.Code, http.StatusOK; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
			}
			var envelope querycontract.ResponseEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
				t.Fatalf("json.Unmarshal() error = %v, want nil", err)
			}
			data := envelope.Data.(map[string]any)
			if data["finding"] == nil {
				t.Fatalf("finding = nil, want granted 3-part scope finding: %s", rec.Body.String())
			}
			if got, want := data["total_findings_count"], float64(1); got != want {
				t.Fatalf("total_findings_count = %#v, want %#v: %s", got, want, rec.Body.String())
			}
		})

		t.Run(path+"_trailing_colon_rejected", func(t *testing.T) {
			t.Parallel()
			var dbTouched bool
			store := fakeIaCManagementStore{rows: findings, dbTouched: &dbTouched}
			handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative, Management: store}
			mux := http.NewServeMux()
			handler.Mount(mux)

			authCtx := iacGrantScopedAuthContext([]string{trailingColon})
			body := map[string]any{"account_id": iacGrantTestAccountID, "arn": iacGrantTestGrantedARN}
			req := newIaCManagementRouteRequest(t, path, body, &authCtx)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if got, want := rec.Code, http.StatusOK; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
			}
			if dbTouched {
				t.Fatal("dbTouched = true, want false for malformed trailing-colon grant")
			}
		})
	}
}
