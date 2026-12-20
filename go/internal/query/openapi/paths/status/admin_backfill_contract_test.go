// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestAdminBackfillOpenAPIContract pins the OpenAPI lockstep for #11778:
// POST /api/v0/admin/backfill declares 404 NotFound for unknown scope_id or
// generation_id selectors, documents its refusal audit events and atomic
// keyed-backfill rollback in the route description, and documents the atomic
// rollback vs post-commit finalize behavior in the shared Idempotency-Key
// header parameter description.
func TestAdminBackfillOpenAPIContract(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSpace(AdminQueries)
	trimmed = strings.TrimSuffix(trimmed, ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("AdminQueries fragment is not valid JSON: %v", err)
	}

	route, ok := doc["/api/v0/admin/backfill"].(map[string]any)
	if !ok {
		t.Fatalf("AdminQueries missing /api/v0/admin/backfill")
	}
	post, ok := route["post"].(map[string]any)
	if !ok {
		t.Fatalf("/api/v0/admin/backfill missing post")
	}

	responses, ok := post["responses"].(map[string]any)
	if !ok {
		t.Fatalf("/api/v0/admin/backfill post missing responses")
	}
	notFound, ok := responses["404"].(map[string]any)
	if !ok {
		t.Fatalf("/api/v0/admin/backfill post missing 404 response")
	}
	if gotRef, _ := notFound["$ref"].(string); gotRef != "#/components/responses/NotFound" {
		t.Fatalf("/api/v0/admin/backfill 404 $ref = %q, want %q", gotRef, "#/components/responses/NotFound")
	}

	routeDesc, _ := post["description"].(string)
	for _, want := range []string{
		"404",
		"backfill_refused_unknown_scope",
		"backfill_refused_unknown_generation",
		"transaction",
	} {
		if !strings.Contains(routeDesc, want) {
			t.Errorf("/api/v0/admin/backfill description missing %q", want)
		}
	}

	params, ok := post["parameters"].([]any)
	if !ok || len(params) == 0 {
		t.Fatalf("/api/v0/admin/backfill missing parameters")
	}
	var idemDesc string
	for _, rawParam := range params {
		param, ok := rawParam.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := param["name"].(string); name == "Idempotency-Key" {
			idemDesc, _ = param["description"].(string)
			break
		}
	}
	if idemDesc == "" {
		t.Fatalf("/api/v0/admin/backfill missing Idempotency-Key parameter description")
	}
	for _, want := range []string{
		"Keyed backfill",
		"404",
		"rolls the claim back",
		"in progress",
	} {
		if !strings.Contains(idemDesc, want) {
			t.Errorf("Idempotency-Key parameter description missing %q", want)
		}
	}
}

// TestAdminReplayOpenAPIContractCoversReducerReplayBaseline pins the #11184
// OpenAPI description lockstep: both /api/v0/admin/work-items/query and
// /api/v0/admin/replay describe replay_attempt_baseline for both projector and
// reducer rows.
func TestAdminReplayOpenAPIContractCoversReducerReplayBaseline(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSuffix(strings.TrimSpace(AdminQueries), ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("AdminQueries fragment is not valid JSON: %v", err)
	}

	workItems := doc["/api/v0/admin/work-items/query"].(map[string]any)["post"].(map[string]any)["responses"].(map[string]any)["200"].(map[string]any)
	workDesc, _ := workItems["description"].(string)
	if !strings.Contains(workDesc, "projector or reducer row") || !strings.Contains(workDesc, "#11184") {
		t.Fatalf("/api/v0/admin/work-items/query 200 description missing projector/reducer #11184 wording: %q", workDesc)
	}

	replayDesc, _ := doc["/api/v0/admin/replay"].(map[string]any)["post"].(map[string]any)["description"].(string)
	for _, want := range []string{"projector or reducer row", "#11184", "attempt_count - replay_attempt_baseline"} {
		if !strings.Contains(replayDesc, want) {
			t.Errorf("/api/v0/admin/replay description missing %q", want)
		}
	}
}
