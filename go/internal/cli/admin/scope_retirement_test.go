// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"slices"
	"strings"
	"testing"
)

type recordingAdminClient struct {
	method string
	path   string
	body   map[string]any
}

func (c *recordingAdminClient) Get(path string, result any) error {
	c.method = "GET"
	c.path = path
	if ptr, ok := result.(*any); ok {
		*ptr = map[string]any{"state": "complete"}
	}
	return nil
}

func (c *recordingAdminClient) Post(path string, body, result any) error {
	c.method = "POST"
	c.path = path
	c.body, _ = body.(map[string]any)
	if ptr, ok := result.(*any); ok {
		*ptr = map[string]any{"status": "accepted"}
	}
	return nil
}

func TestRetireScopesValidationAndPayload(t *testing.T) {
	t.Parallel()

	t.Run("missing scope", func(t *testing.T) {
		t.Parallel()
		if _, err := RetireScopes(&recordingAdminClient{}, ScopeRetireInput{DryRun: true}); err == nil {
			t.Fatal("expected error for empty scopes")
		}
	})

	t.Run("dry_run sends dry_run=true without confirm", func(t *testing.T) {
		t.Parallel()
		c := &recordingAdminClient{}
		if _, err := RetireScopes(c, ScopeRetireInput{
			ScopeIDs: []string{"oci-registry://ghcr.io/org/app"},
			DryRun:   true,
		}); err != nil {
			t.Fatalf("RetireScopes dry-run: %v", err)
		}
		if c.path != "/api/v0/admin/scope-retirements" || c.body["dry_run"] != true {
			t.Fatalf("unexpected request: path=%q body=%+v", c.path, c.body)
		}
		if _, hasConfirm := c.body["confirm_scope_ids"]; hasConfirm {
			t.Fatalf("dry-run should not send confirm_scope_ids: %+v", c.body)
		}
	})

	t.Run("execute requires confirm and reason", func(t *testing.T) {
		t.Parallel()
		if _, err := RetireScopes(&recordingAdminClient{}, ScopeRetireInput{
			ScopeIDs: []string{"s1"},
			Reason:   "orphan",
			DryRun:   false,
			Confirm:  false,
		}); err == nil || !strings.Contains(err.Error(), "--confirm") {
			t.Fatalf("err = %v, want --confirm error", err)
		}
		if _, err := RetireScopes(&recordingAdminClient{}, ScopeRetireInput{
			ScopeIDs: []string{"s1"},
			DryRun:   false,
			Confirm:  true,
		}); err == nil || !strings.Contains(err.Error(), "--reason") {
			t.Fatalf("err = %v, want --reason error", err)
		}
	})

	t.Run("execute sends confirm_scope_ids and generates idempotency key", func(t *testing.T) {
		t.Parallel()
		c := &recordingAdminClient{}
		if _, err := RetireScopes(c, ScopeRetireInput{
			ScopeIDs: []string{"s1", "s2"},
			Reason:   "orphan cleanup",
			DryRun:   false,
			Confirm:  true,
		}); err != nil {
			t.Fatalf("RetireScopes execute: %v", err)
		}
		confirm, _ := c.body["confirm_scope_ids"].([]string)
		if !slices.Equal(confirm, []string{"s1", "s2"}) {
			t.Fatalf("confirm_scope_ids = %v, want [s1 s2]", confirm)
		}
		key, _ := c.body["idempotency_key"].(string)
		if key == "" {
			t.Fatal("expected generated idempotency_key")
		}
	})
}

func TestScopeRetireStatus(t *testing.T) {
	t.Parallel()

	if _, err := ScopeRetireStatus(&recordingAdminClient{}, ""); err == nil {
		t.Fatal("expected error for empty id")
	}
	c := &recordingAdminClient{}
	if _, err := ScopeRetireStatus(c, "sr_123"); err != nil {
		t.Fatalf("ScopeRetireStatus: %v", err)
	}
	if c.method != "GET" || c.path != "/api/v0/admin/scope-retirements/sr_123" {
		t.Fatalf("got %s %s, want GET /api/v0/admin/scope-retirements/sr_123", c.method, c.path)
	}
}
