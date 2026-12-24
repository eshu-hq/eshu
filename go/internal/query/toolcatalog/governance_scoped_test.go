// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toolcatalog

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/status/queue"
	"github.com/eshu-hq/eshu/go/internal/status/semantic"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
)

// These tests are the toolcatalog port of the retired internal/mcp
// scoped-route governance parity suite. They drive RunReadOnlyTool (the
// Ask-engine seam) through query.AuthMiddlewareWithScopedTokens, exactly
// as the hosted governance proof gate names them.

type fakeScopedStatusReader struct {
	snapshot  statuspkg.RawSnapshot
	selection *statuspkg.SnapshotSelection
}

func (f fakeScopedStatusReader) ReadStatusSnapshot(context.Context, time.Time) (statuspkg.RawSnapshot, error) {
	return f.snapshot, nil
}

func (f fakeScopedStatusReader) ReadStatusSnapshotFiltered(
	_ context.Context,
	_ time.Time,
	selection statuspkg.SnapshotSelection,
) (statuspkg.RawSnapshot, error) {
	if f.selection != nil {
		*f.selection = selection
	}
	return f.snapshot, nil
}

type scopedTokenResolver struct {
	auth query.AuthContext
	ok   bool
}

func (r *scopedTokenResolver) ResolveScopedToken(context.Context, string) (query.AuthContext, bool, error) {
	return r.auth, r.ok, nil
}

func scopedHandler(mux *http.ServeMux) http.Handler {
	resolver := &scopedTokenResolver{
		auth: query.AuthContext{
			Mode:        query.AuthModeScoped,
			TenantID:    "tenant-a",
			WorkspaceID: "workspace-a",
		},
		ok: true,
	}
	return query.AuthMiddlewareWithScopedTokens("", resolver, mux)
}

// runScopedTool dispatches one tool through the scoped handler and fails
// the test unless the call succeeds without an error envelope.
func runScopedTool(
	t *testing.T,
	handler http.Handler,
	tool string,
	args map[string]any,
) (*querycontract.ResponseEnvelope, any) {
	t.Helper()
	env, value, isErr, err := RunReadOnlyTool(
		context.Background(), handler, tool, args,
		"Bearer scoped-token", slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err != nil {
		t.Fatalf("RunReadOnlyTool(%s) error = %v, want nil", tool, err)
	}
	if isErr {
		t.Fatalf("RunReadOnlyTool(%s) isErr = true, want false; envelope = %#v", tool, env)
	}
	return env, value
}

// scopedPayloadJSON mirrors the retired dispatchResult.Value contract: the
// envelope itself when the route answered with one, else the decoded value.
func scopedPayloadJSON(t *testing.T, env *querycontract.ResponseEnvelope, value any) string {
	t.Helper()
	payload := value
	if env != nil {
		payload = env
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal(payload) error = %v, want nil", err)
	}
	return string(raw)
}

func assertScopedRedacted(t *testing.T, label, raw string, forbidden ...string) {
	t.Helper()
	for _, value := range forbidden {
		if value == "" {
			continue
		}
		if strings.Contains(raw, value) {
			t.Fatalf("%s dispatch leaked %q: %s", label, value, raw)
		}
	}
}

func TestHostedGovernanceRuntimeToolRoutesToStatus(t *testing.T) {
	t.Parallel()
	route, err := Resolve("get_hosted_governance_status", map[string]any{})
	if err != nil {
		t.Fatalf("Resolve() error = %v, want nil", err)
	}
	if route.Method != http.MethodGet || route.Path != "/api/v0/status/governance" {
		t.Fatalf("Resolve() = %s %s, want GET /api/v0/status/governance", route.Method, route.Path)
	}
}

func TestDispatchToolGovernanceStatusAllowsScopedRoute(t *testing.T) {
	t.Parallel()
	statusHandler := &query.StatusHandler{
		StatusReader: fakeScopedStatusReader{snapshot: statuspkg.RawSnapshot{
			AsOf: time.Date(2026, 6, 10, 4, 5, 0, 0, time.UTC),
		}},
		Profile: query.ProfileProduction,
		Governance: query.GovernanceStatusConfig{
			Mode:          "hosted_multi_tenant",
			State:         "enforcing",
			AuthMode:      "scoped_token",
			TenantMode:    "multi_tenant",
			WorkspaceMode: "multi_workspace",
			EgressMode:    "restricted",
		},
	}
	mux := http.NewServeMux()
	statusHandler.Mount(mux)

	env, _ := runScopedTool(t, scopedHandler(mux), "get_hosted_governance_status", map[string]any{})
	if env == nil {
		t.Fatal("envelope is nil, want governance status envelope")
	}
	if env.Truth == nil || env.Truth.Capability != "hosted_governance.status" {
		t.Fatalf("truth = %#v, want governance status truth", env.Truth)
	}
}

func TestDispatchToolSemanticExtractionStatusAllowsScopedRoute(t *testing.T) {
	t.Parallel()
	statusHandler := &query.StatusHandler{
		StatusReader: fakeScopedStatusReader{snapshot: statuspkg.RawSnapshot{
			AsOf: time.Date(2026, 6, 10, 4, 35, 0, 0, time.UTC),
			SemanticExtraction: semantic.ExtractionStatus{
				State:              semantic.ExtractionAvailable,
				ProviderConfigured: true,
			},
		}},
		Profile: query.ProfileProduction,
	}
	mux := http.NewServeMux()
	statusHandler.Mount(mux)

	env, _ := runScopedTool(t, scopedHandler(mux), "get_semantic_capability_status", map[string]any{})
	if env == nil {
		t.Fatal("envelope is nil, want semantic extraction status envelope")
	}
	if env.Truth == nil || env.Truth.Capability != "semantic_extraction.status" {
		t.Fatalf("truth = %#v, want semantic extraction status truth", env.Truth)
	}
}

type hostedReadinessGraph struct{ repositoryCount int }

func (g hostedReadinessGraph) Run(context.Context, string, map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func (g hostedReadinessGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return map[string]any{"count": g.repositoryCount}, nil
}

func TestDispatchToolHostedReadinessAllowsScopedRoute(t *testing.T) {
	t.Parallel()
	const (
		privateInstanceID  = "collector-private-tenant"
		privateDisplayName = "private tenant collector"
		privateConflictKey = "repo://private/repository"
	)
	now := time.Date(2026, 6, 10, 6, 20, 0, 0, time.UTC)
	statusHandler := &query.StatusHandler{
		Neo4j: hostedReadinessGraph{repositoryCount: 2},
		StatusReader: fakeScopedStatusReader{snapshot: statuspkg.RawSnapshot{
			AsOf:          now,
			ScopeActivity: statuspkg.ScopeActivitySnapshot{Active: 1},
			Coordinator: &statuspkg.CoordinatorSnapshot{
				CollectorInstances: []collector.InstanceSummary{{
					InstanceID:     privateInstanceID,
					CollectorKind:  "aws",
					Mode:           "continuous",
					DisplayName:    privateDisplayName,
					Enabled:        true,
					ClaimsEnabled:  true,
					LastObservedAt: now,
					UpdatedAt:      now,
				}},
				CompletenessCounts: []shared.NamedCount{{Name: "completed", Count: 1}},
			},
			QueueBlockages: []queue.Blockage{{
				Stage: "collector", Domain: "hosted_collection",
				ConflictKey: privateConflictKey, Blocked: 1,
			}},
		}},
		Profile: query.ProfileProduction,
	}
	mux := http.NewServeMux()
	statusHandler.Mount(mux)

	env, value := runScopedTool(t, scopedHandler(mux), "get_hosted_readiness", map[string]any{})
	assertScopedRedacted(t, "hosted readiness", scopedPayloadJSON(t, env, value),
		"collector_instances", "instance_id", "display_name", "conflict_key",
		"tenant-a", "workspace-a", privateInstanceID, privateDisplayName, privateConflictKey)
}
