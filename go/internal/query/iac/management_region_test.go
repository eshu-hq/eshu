// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// managementRegionRoutes are the routes that share normalizeIaCManagementRequest
// and therefore the AWS drift store's region rule.
var managementRegionRoutes = []string{
	"/api/v0/iac/management-status",
	"/api/v0/iac/management-status/explain",
	"/api/v0/iac/unmanaged-resources",
}

func postManagementRegionRequest(t *testing.T, route string, body string) int {
	t.Helper()
	handler := &Handler{
		Profile:    querycontract.ProfileLocalAuthoritative,
		Management: fakeIaCManagementStore{},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, route, bytes.NewBufferString(body))
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w.Code
}

// TestManagementRoutesValidateRegionWhenSet pins #11850: the handler must
// reject a malformed region whether or not account_id is set, because the
// drift store rejects it for any filter and a store rejection answers 500.
func TestManagementRoutesValidateRegionWhenSet(t *testing.T) {
	t.Parallel()

	const arn = `"arn": "arn:aws:lambda:us-east-1:123456789012:function:x"`
	cases := []struct {
		name string
		body string
		want int
	}{
		{"malformed region with scope_id only", `{"scope_id": "aws:123456789012:us-east-1:lambda", "region": "US_EAST_1", ` + arn + `}`, http.StatusBadRequest},
		{"malformed region with account_id", `{"account_id": "123456789012", "region": "US_EAST_1", ` + arn + `}`, http.StatusBadRequest},
		{"valid region with scope_id only", `{"scope_id": "aws:123456789012:us-east-1:lambda", "region": "us-east-1", ` + arn + `}`, http.StatusOK},
		{"empty region with scope_id only", `{"scope_id": "aws:123456789012:us-east-1:lambda", ` + arn + `}`, http.StatusOK},
	}
	for _, route := range managementRegionRoutes {
		for _, tc := range cases {
			t.Run(route+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				if got := postManagementRegionRequest(t, route, tc.body); got != tc.want {
					t.Fatalf("status = %d, want %d", got, tc.want)
				}
			})
		}
	}
}

// TestManagementRegionRuleMatchesStore fails if the handler and the drift
// store ever disagree on which regions are valid: a divergence turns a store
// rejection into an HTTP 500.
func TestManagementRegionRuleMatchesStore(t *testing.T) {
	t.Parallel()

	for _, region := range []string{"us-east-1", "eu-west-2", "US_EAST_1", "us east", "us-east-1/", "ap-southeast-3", "-", "a%"} {
		_, err := normalizeIaCManagementRequest(managementRequest{
			ScopeID: "aws:123456789012:us-east-1:lambda",
			Region:  region,
		})
		if got, want := err == nil, postgres.ValidAWSCloudRuntimeDriftRegion(region); got != want {
			t.Errorf("region %q: handler accepts = %t, store accepts = %t", region, got, want)
		}
	}
}
