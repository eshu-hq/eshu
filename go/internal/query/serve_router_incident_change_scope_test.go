// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

// TestCoreRouterIncidentContextScopedServiceIDDoesNotWidenChanges is the
// #11848 round-4 P1-A regression: the authorizer admits the incident through
// its own service's repository edge, so a scoped service_id naming another
// service must not read that service's change records. The incident's own
// service still yields its related changes, and unscoped callers keep the
// override.
func TestCoreRouterIncidentContextScopedServiceIDDoesNotWidenChanges(t *testing.T) {
	t.Parallel()

	repo := testutil.IncidentRuntimeRepositoryID
	for _, tc := range []struct {
		name        string
		scoped      bool
		serviceID   string
		wantForeign bool
		wantOwn     bool
	}{
		{name: "scoped other service", scoped: true, serviceID: testutil.IncidentOtherServiceID},
		{name: "scoped own service", scoped: true, serviceID: testutil.IncidentServiceID, wantOwn: true},
		{name: "scoped service omitted", scoped: true, wantOwn: true},
		{name: "unscoped other service", serviceID: testutil.IncidentOtherServiceID, wantForeign: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var ctx context.Context
			rawQuery := ""
			answers := testutil.IncidentRuntimeAnswers(1, testutil.IncidentRuntimeOptions{})
			if tc.scoped {
				ctx = scopedIncidentContext([]string{repo}, nil)
				rawQuery = scopedIncidentQuery
				answers = scopedIncidentAnswers(repo, testutil.IncidentRuntimeOptions{})
			}
			if tc.serviceID != "" {
				rawQuery = strings.TrimPrefix(rawQuery+"&service_id="+tc.serviceID, "&")
			}
			rec, _ := coreIncidentRoute(t, answers, ctx, rawQuery)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			for value, want := range map[string]bool{
				testutil.IncidentForeignChangeID:  tc.wantForeign,
				testutil.IncidentForeignChangeURL: tc.wantForeign,
				testutil.IncidentOwnChangeURL:     tc.wantOwn,
			} {
				if got := strings.Contains(body, value); got != want {
					t.Fatalf("body contains %q = %v, want %v; body = %s", value, got, want, body)
				}
			}
		})
	}
}
