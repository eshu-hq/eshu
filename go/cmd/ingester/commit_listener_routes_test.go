// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// TestCommitListenerRoutesModeConfig proves the multi-instance contract
// parses on its own terms: listen address, routes path, and claim-plane
// URL are the whole env surface, with no single-instance companions.
func TestCommitListenerRoutesModeConfig(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"ESHU_COMMIT_LISTEN":          "127.0.0.1:8089",
		"ESHU_COMMIT_ROUTES_PATH":     "/etc/eshu/commit-routes.json",
		"ESHU_COMMIT_CLAIM_PLANE_URL": "http://claim-plane:8080",
	}
	cfg, err := commitListenerConfigFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("commitListenerConfigFromEnv(routes) error = %v, want nil", err)
	}
	if cfg == nil {
		t.Fatal("commitListenerConfigFromEnv(routes) = nil, want cfg")
	}
	if cfg.routesPath != "/etc/eshu/commit-routes.json" {
		t.Fatalf("routesPath = %q, want the configured path", cfg.routesPath)
	}
	if cfg.claimPlaneURL != "http://claim-plane:8080" {
		t.Fatalf("claimPlaneURL = %q, want the configured URL", cfg.claimPlaneURL)
	}
}

// TestCommitListenerRoutesModeRequiresClaimPlane proves routes mode
// still fences every route against the shared claim plane: no plane
// URL, no startup.
func TestCommitListenerRoutesModeRequiresClaimPlane(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"ESHU_COMMIT_LISTEN":      "127.0.0.1:8089",
		"ESHU_COMMIT_ROUTES_PATH": "/etc/eshu/commit-routes.json",
	}
	_, err := commitListenerConfigFromEnv(func(k string) string { return env[k] })
	if err == nil {
		t.Fatal("commitListenerConfigFromEnv(routes, no plane) error = nil, want fail-closed")
	}
	if !strings.Contains(err.Error(), "ESHU_COMMIT_CLAIM_PLANE_URL") {
		t.Fatalf("error = %q, want it to name ESHU_COMMIT_CLAIM_PLANE_URL", err.Error())
	}
}

// TestCommitListenerRoutesModeRefusesLegacyVars proves there is no
// ambiguous precedence between the two contracts: any legacy
// single-instance variable beside ESHU_COMMIT_ROUTES_PATH refuses
// startup instead of being silently ignored or winning.
func TestCommitListenerRoutesModeRefusesLegacyVars(t *testing.T) {
	t.Parallel()

	for _, legacy := range []string{
		"ESHU_COMMIT_MANIFEST_PATH",
		"ESHU_COMMIT_INSTANCE_ID",
		"ESHU_COMMIT_SOURCE_SYSTEM",
		"ESHU_COMMIT_SCOPE_KIND",
		"ESHU_COMMIT_GRANTS_PATH",
	} {
		t.Run(legacy, func(t *testing.T) {
			t.Parallel()
			env := map[string]string{
				"ESHU_COMMIT_LISTEN":          "127.0.0.1:8089",
				"ESHU_COMMIT_ROUTES_PATH":     "/etc/eshu/commit-routes.json",
				"ESHU_COMMIT_CLAIM_PLANE_URL": "http://claim-plane:8080",
				legacy:                        "legacy-value",
			}
			_, err := commitListenerConfigFromEnv(func(k string) string { return env[k] })
			if err == nil {
				t.Fatalf("commitListenerConfigFromEnv(routes + %s) error = nil, want fail-closed", legacy)
			}
			if !strings.Contains(err.Error(), legacy) {
				t.Fatalf("error = %q, want it to name %s", err.Error(), legacy)
			}
		})
	}
}

func writeCommitRoutesFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "commit-routes.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write routes file: %v", err)
	}
	return path
}

// TestLoadCommitRoutes proves the routes file contract: a strict JSON
// array of complete, unique route entries, and nothing else, loads.
// Every malformed shape fails closed before a handler exists.
func TestLoadCommitRoutes(t *testing.T) {
	t.Parallel()

	t.Run("valid", func(t *testing.T) {
		t.Parallel()
		path := writeCommitRoutesFile(t, `[
			{"instance_id":"alpha-instance","manifest_path":"/m/alpha.yaml","source_system":"git","scope_kind":"repository"},
			{"instance_id":"beta-instance","manifest_path":"/m/beta.yaml","grants_path":"/m/beta-grants.json","source_system":"aws","scope_kind":"account"}
		]`)
		routes, err := loadCommitRoutes(path)
		if err != nil {
			t.Fatalf("loadCommitRoutes() error = %v, want nil", err)
		}
		if len(routes) != 2 {
			t.Fatalf("routes = %d, want 2", len(routes))
		}
		if routes[0].InstanceID != "alpha-instance" || routes[1].GrantsPath != "/m/beta-grants.json" {
			t.Fatalf("routes = %+v, want the file's entries", routes)
		}
	})

	failures := map[string]string{
		"invalid JSON":        `[{"instance_id":`,
		"unknown field":       `[{"instance_id":"a","manifest_path":"/m.yaml","source_system":"git","scope_kind":"repository","surprise":1}]`,
		"empty array":         `[]`,
		"duplicate instance":  `[{"instance_id":"a","manifest_path":"/m.yaml","source_system":"git","scope_kind":"repository"},{"instance_id":"a","manifest_path":"/n.yaml","source_system":"aws","scope_kind":"account"}]`,
		"missing instance":    `[{"manifest_path":"/m.yaml","source_system":"git","scope_kind":"repository"}]`,
		"missing manifest":    `[{"instance_id":"a","source_system":"git","scope_kind":"repository"}]`,
		"missing source":      `[{"instance_id":"a","manifest_path":"/m.yaml","scope_kind":"repository"}]`,
		"missing scope kind":  `[{"instance_id":"a","manifest_path":"/m.yaml","source_system":"git"}]`,
		"blank instance":      `[{"instance_id":"  ","manifest_path":"/m.yaml","source_system":"git","scope_kind":"repository"}]`,
		"trailing data":       `[{"instance_id":"a","manifest_path":"/m.yaml","source_system":"git","scope_kind":"repository"}] {}`,
		"object not an array": `{"routes":[{"instance_id":"a","manifest_path":"/m.yaml","source_system":"git","scope_kind":"repository"}]}`,
	}
	for name, content := range failures {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := loadCommitRoutes(writeCommitRoutesFile(t, content)); err == nil {
				t.Fatalf("loadCommitRoutes(%s) error = nil, want fail-closed", name)
			}
		})
	}

	t.Run("unreadable file", func(t *testing.T) {
		t.Parallel()
		if _, err := loadCommitRoutes(filepath.Join(t.TempDir(), "absent.json")); err == nil {
			t.Fatal("loadCommitRoutes(absent) error = nil, want fail-closed")
		}
	})
}

// TestCommitListenerRoutesMuxEndToEnd drives the multi-instance mux the
// routes mode serves: a commit echoing the second configured instance
// commits through the shared fence, and an echo naming an unconfigured
// instance is refused 403 with zero commits.
func TestCommitListenerRoutesMuxEndToEnd(t *testing.T) {
	t.Parallel()

	now := commitListenerObservedAt()
	var heartbeats atomic.Int64
	plane := commitListenerStubPlane(t, &heartbeats)
	committer := &commitListenerStubCommitter{}
	mux, err := newCommitListenerRoutesMux(
		workflow.NewClaimPlaneClient(plane.URL, plane.Client()),
		committer,
		[]commitRouteBundle{
			{instanceID: "scorecard-instance", manifest: commitListenerManifest(), sourceSystem: "git", scopeKind: scope.KindRepository},
			{instanceID: "second-instance", manifest: commitListenerManifest(), sourceSystem: "git", scopeKind: scope.KindRepository},
		},
	)
	if err != nil {
		t.Fatalf("newCommitListenerRoutesMux() error = %v, want nil", err)
	}
	listener := httptest.NewServer(mux)
	defer listener.Close()

	result := commitListenerResult(now)
	result.Claim.InstanceID = "second-instance"
	rawResult, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	client := workflow.NewClaimPlaneClient(listener.URL, listener.Client())
	if err := client.CommitClaimFacts(
		context.Background(),
		commitListenerClaim(now),
		"commit-routes-key-1",
		rawResult,
	); err != nil {
		t.Fatalf("CommitClaimFacts(second-instance) error = %v, want nil", err)
	}
	if committer.calls != 1 {
		t.Fatalf("committer calls = %d, want 1", committer.calls)
	}
	if heartbeats.Load() != 1 {
		t.Fatalf("fence probes = %d, want 1", heartbeats.Load())
	}

	// An unconfigured instance never reaches admission: raw POST so the
	// 403 shape is asserted on the wire, not through client mapping.
	result.Claim.InstanceID = "rogue-instance"
	rawResult, err = json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal rogue result: %v", err)
	}
	mutation := commitListenerClaim(now)
	wire := workflowv1.CommitClaimFactsRequest{
		ClaimMutation: workflowv1.ClaimMutation{
			WorkItemID: mutation.WorkItemID, ClaimID: mutation.ClaimID,
			FencingToken: mutation.FencingToken, OwnerID: mutation.OwnerID,
			ObservedAt: mutation.ObservedAt, LeaseDuration: mutation.LeaseDuration,
		},
		IdempotencyKey: "commit-routes-key-2",
		ResultJSON:     rawResult,
		ScopeID:        mutation.ScopeID, SourceRunID: mutation.SourceRunID,
		GenerationID: mutation.GenerationID,
	}
	rawWire, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal wire: %v", err)
	}
	req, err := http.NewRequestWithContext(
		context.Background(), http.MethodPost,
		listener.URL+"/workflow.v1/CommitClaimFacts", bytes.NewReader(rawWire),
	)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set(workflowv1.VersionHeader, "1")
	req.Header.Set("Content-Type", "application/json")
	resp, err := listener.Client().Do(req)
	if err != nil {
		t.Fatalf("POST rogue instance: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("rogue status = %d, want 403", resp.StatusCode)
	}
	if committer.calls != 1 || heartbeats.Load() != 1 {
		t.Fatalf("after rogue: commits/probes = %d/%d, want still 1/1", committer.calls, heartbeats.Load())
	}
}
