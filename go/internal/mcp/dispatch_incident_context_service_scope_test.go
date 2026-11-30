// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestDispatchToolIncidentContextScopedServiceIDDoesNotWidenChanges is the
// #11848 round-4 P1-A regression through the MCP tool: get_incident_context
// forwards service_id to the same route, so a scoped token naming another
// service must not receive that service's change records.
func TestDispatchToolIncidentContextScopedServiceIDDoesNotWidenChanges(t *testing.T) {
	t.Parallel()

	repo := testutil.IncidentRuntimeRepositoryID
	answers := append([]testutil.RoutedQueryAnswer{{
		QueryContains: "SELECT DISTINCT correlation.payload->>'repository_id'",
		Columns:       []string{"repository_id"},
		Rows:          [][]driver.Value{{repo}},
	}}, testutil.IncidentRuntimeAnswers(1, testutil.IncidentRuntimeOptions{})...)
	database, _ := testutil.OpenRoutedQueryTestDB(t, answers)
	mux := http.NewServeMux()
	(&query.IncidentHandler{
		Context:    query.NewPostgresIncidentContextStoreWithReadStore(pgstatus.NewSQLReadStore(database)),
		Authorizer: query.NewPostgresIncidentRepositoryAuthorizer(database),
		Profile:    query.ProfileProduction,
	}).Mount(mux)
	resolver := &mcpScopedTokenResolver{
		auth: query.AuthContext{
			Mode:                 query.AuthModeScoped,
			TenantID:             "tenant-a",
			WorkspaceID:          "workspace-a",
			AllowedRepositoryIDs: []string{repo},
		},
		ok: true,
	}

	result, err := dispatchTool(
		context.Background(),
		query.AuthMiddlewareWithScopedTokens("", resolver, mux),
		"get_incident_context",
		map[string]any{
			"provider":             "pagerduty",
			"provider_incident_id": testutil.IncidentRuntimeProviderIncidentID,
			"scope_id":             testutil.IncidentAnchorScopeID,
			"service_id":           testutil.IncidentOtherServiceID,
			"limit":                float64(10),
		},
		"Bearer scoped-token",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err != nil {
		t.Fatalf("dispatchTool() error = %v, want nil", err)
	}
	if result.IsError {
		t.Fatalf("dispatchTool() IsError = true; envelope = %#v", result.Envelope)
	}
	body, err := json.Marshal(result.Envelope)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	for _, leaked := range []string{testutil.IncidentForeignChangeID, testutil.IncidentForeignChangeURL} {
		if strings.Contains(string(body), leaked) {
			t.Fatalf("envelope leaks %q: %s", leaked, body)
		}
	}
	if !strings.Contains(string(body), testutil.IncidentRuntimeProviderIncidentID) {
		t.Fatalf("envelope missing the incident: %s", body)
	}
}
