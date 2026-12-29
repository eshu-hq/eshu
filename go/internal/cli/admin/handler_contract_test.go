// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin_test

import (
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/cli/admin"
	"github.com/eshu-hq/eshu/go/internal/runtime/apicontract/openapispec"
)

type bodyCall struct {
	name string
	path string
	call func(c admin.Client) error
}

func bodyCalls() []bodyCall {
	return []bodyCall{
		{
			name: "ListWorkItems", path: "/api/v0/admin/work-items/query",
			call: func(c admin.Client) error {
				_, err := admin.ListWorkItems(c, admin.ListWorkItemsInput{
					Status: "failed", ScopeID: "scope-1", Stage: "projector", FailureClass: "timeout", Limit: 7,
				})
				return err
			},
		},
		{
			name: "ListDecisions", path: "/api/v0/admin/decisions/query",
			call: func(c admin.Client) error {
				_, err := admin.ListDecisions(c, admin.ListDecisionsInput{RepositoryID: "repo-1", SourceRunID: "run-1", Limit: 9})
				return err
			},
		},
		{
			name: "Replay", path: "/api/v0/admin/replay",
			call: func(c admin.Client) error {
				_, err := admin.Replay(c, admin.ReplayInput{
					WorkItemID: "w-1", ScopeID: "scope-1", Stage: "reducer", FailureClass: "timeout",
					Reason: "dependency restored", IdempotencyKey: "key-1", Force: true, Limit: 5,
				})
				return err
			},
		},
		{
			name: "DeadLetter", path: "/api/v0/admin/dead-letter",
			call: func(c admin.Client) error {
				_, err := admin.DeadLetter(c, admin.DeadLetterInput{
					WorkItemID: "w-1", ScopeID: "scope-1", Stage: "projector", FailureClass: "timeout",
					Note: "poison input", Limit: 3,
				})
				return err
			},
		},
		{
			name: "Skip", path: "/api/v0/admin/skip",
			call: func(c admin.Client) error {
				_, err := admin.Skip(c, admin.SkipInput{RepositoryID: "repo-1", Note: "not needed"})
				return err
			},
		},
		{
			name: "Backfill", path: "/api/v0/admin/backfill",
			call: func(c admin.Client) error {
				_, err := admin.Backfill(c, admin.BackfillInput{ScopeID: "scope-1", GenerationID: "gen-1", Note: "recover"})
				return err
			},
		},
		{
			name: "ListReplayEvents", path: "/api/v0/admin/replay-events/query",
			call: func(c admin.Client) error {
				_, err := admin.ListReplayEvents(c, 11)
				return err
			},
		},
		{
			name: "Reindex", path: "/api/v0/admin/reindex",
			call: func(c admin.Client) error {
				_, err := admin.Reindex(c, admin.ReindexInput{Ingester: "repository", Scope: "workspace", Force: true})
				return err
			},
		},
		{
			name: "Reindex repository scope", path: "/api/v0/admin/reindex",
			call: func(c admin.Client) error {
				_, err := admin.Reindex(c, admin.ReindexInput{
					Ingester: "repository", Scope: "repository", Force: true, Repositories: []string{"payments"},
				})
				return err
			},
		},
		{
			name: "Retire", path: "/api/v0/admin/repository-retirements",
			call: func(c admin.Client) error {
				_, err := admin.Retire(c, admin.RetireInput{Repositories: []string{"payments"}, Reason: "decommissioned", IdempotencyKey: "k"})
				return err
			},
		},
		{
			name: "AcknowledgeCollectorFailure", path: "/api/v0/admin/collector-failures/acknowledge",
			call: func(c admin.Client) error {
				_, err := admin.AcknowledgeCollectorFailure(c, admin.AcknowledgeCollectorFailureInput{
					CollectorKind: "security_alert", InstanceID: "alerts", ScopeID: "org:x", Reason: "expected", IdempotencyKey: "k",
				})
				return err
			},
		},
		{
			name: "ListCollectorFailures", path: "/api/v0/admin/collector-failures/query",
			call: func(c admin.Client) error {
				_, err := admin.ListCollectorFailures(c, admin.ListCollectorFailuresInput{
					CollectorKind: "security_alert", InstanceID: "alerts", Limit: 25, Cursor: "scope-c",
				})
				return err
			},
		},
		{
			name: "PauseNVDBaseline", path: "/api/v0/admin/nvd-baseline/pause",
			call: func(c admin.Client) error {
				_, err := admin.PauseNVDBaseline(c, admin.NVDBaselineControlInput{
					BaselineRunID: "run-1", Reason: "soak pause", Actor: "oncall-alice",
				})
				return err
			},
		},
		{
			name: "ResumeNVDBaseline", path: "/api/v0/admin/nvd-baseline/resume",
			call: func(c admin.Client) error {
				_, err := admin.ResumeNVDBaseline(c, admin.NVDBaselineControlInput{
					BaselineRunID: "run-1", Reason: "recovered", Actor: "oncall-bob",
				})
				return err
			},
		},
	}
}

// TestCLIAdminBodiesMatchOpenAPIContract pins every CLI admin request body key
// against the OpenAPI request schema so a misnamed CLI field fails loudly.
func TestCLIAdminBodiesMatchOpenAPIContract(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(openapispec.Spec()), &spec); err != nil {
		t.Fatalf("decode OpenAPISpec: %v", err)
	}

	for _, tc := range bodyCalls() {
		t.Run("spec_keys/"+tc.name, func(t *testing.T) {
			t.Parallel()
			rec := &capturingClient{}
			if err := tc.call(rec); err != nil {
				t.Fatalf("call error = %v", err)
			}
			if rec.path != tc.path {
				t.Fatalf("path = %q, want %q", rec.path, tc.path)
			}
			props := requestSchemaProperties(t, spec, tc.path)
			var unknown []string
			for key := range rec.body {
				if _, ok := props[key]; !ok {
					unknown = append(unknown, key)
				}
			}
			if len(unknown) > 0 {
				t.Fatalf("body keys %v are not request properties of %s in the OpenAPI spec", unknown, tc.path)
			}
		})
	}
}

func requestSchemaProperties(t *testing.T, spec map[string]any, path string) map[string]any {
	t.Helper()
	node := spec
	for _, key := range []string{"paths", path, "post", "requestBody", "content", "application/json", "schema"} {
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("OpenAPI spec has no %q while resolving the request schema of %s", key, path)
		}
		node = next
	}
	props, ok := node["properties"].(map[string]any)
	if !ok {
		t.Fatalf("request schema of %s has no properties", path)
	}
	return props
}

type capturingClient struct {
	path string
	body map[string]any
}

func (c *capturingClient) Get(string, any) error { return nil }

func (c *capturingClient) Post(path string, body, _ any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	c.path = path
	c.body = map[string]any{}
	return json.Unmarshal(raw, &c.body)
}
