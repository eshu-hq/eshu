// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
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

// emptyRegionRows is a db.Rows with no rows, so an accepted filter reads as an
// empty page instead of failing the store call.
type emptyRegionRows struct{}

func (emptyRegionRows) Next() bool        { return false }
func (emptyRegionRows) Scan(...any) error { return nil }
func (emptyRegionRows) Err() error        { return nil }
func (emptyRegionRows) Close() error      { return nil }

// regionParityQueryer records every statement the store sends so a test can
// tell a store-side rejection (no SQL) from an accepted filter (SQL issued).
type regionParityQueryer struct{ statements *int }

func (q regionParityQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	*q.statements++
	return emptyRegionRows{}, nil
}

// TestManagementRegionRuleMatchesStore fails if the handler and the real drift
// store ever disagree on which regions are valid: a divergence turns a store
// rejection into an HTTP 500. It drives the store's own filter validation
// through the production adapter, not the exported helper the handler calls,
// so a store-only rule the helper does not know about turns it red.
func TestManagementRegionRuleMatchesStore(t *testing.T) {
	t.Parallel()

	const scopeID = "aws:123456789012:us-east-1:lambda"
	regions := []string{"us-east-1", "eu-west-2", "ap-southeast-3", "us-gov-west-1-long-region-name", "", "US_EAST_1", "us east", "us-east-1/", "a%", "-"}
	for _, region := range regions {
		_, handlerErr := normalizeIaCManagementRequest(managementRequest{ScopeID: scopeID, Region: region})

		statements := 0
		store := NewPostgresIaCManagementStoreWithReadStore(regionParityQueryer{statements: &statements})
		filter := ManagementFilter{ScopeID: scopeID, Region: region, Limit: 1}
		_, listErr := store.ListUnmanagedCloudResources(context.Background(), filter)
		_, countErr := store.CountUnmanagedCloudResources(context.Background(), filter)

		if (listErr == nil) != (countErr == nil) {
			t.Errorf("region %q: store list error = %v, count error = %v, want both or neither", region, listErr, countErr)
		}
		if got, want := handlerErr == nil, listErr == nil; got != want {
			t.Errorf("region %q: handler accepts = %t (err=%v), store accepts = %t (err=%v)", region, got, handlerErr, want, listErr)
		}
		if listErr != nil && statements != 0 {
			t.Errorf("region %q: store rejected the filter but %d SQL statement(s) ran", region, statements)
		}
		if listErr == nil && statements != 2 {
			t.Errorf("region %q: store accepted the filter but %d SQL statement(s) ran, want 2", region, statements)
		}
	}
}
