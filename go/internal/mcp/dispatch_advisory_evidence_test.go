// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
)

type stubAdvisoryEvidenceStore struct {
	rows []advisory.EvidenceRow
}

func (s stubAdvisoryEvidenceStore) ListAdvisoryEvidence(_ context.Context, _ advisory.EvidenceFilter) ([]advisory.EvidenceRow, error) {
	return append([]advisory.EvidenceRow(nil), s.rows...), nil
}

func TestResolveRouteMapsAdvisoryEvidenceToBoundedQuery(t *testing.T) {
	t.Parallel()

	route, err := resolveRoute("list_advisory_evidence", map[string]any{
		"advisory_id":        "GHSA-aaaa-bbbb-cccc",
		"package_id":         "pkg:npm/example",
		"repository_id":      "repo://example/api",
		"service_id":         "service:payments-api",
		"source":             "osv",
		"workload_id":        "workload:payments-api",
		"after_advisory_key": "CVE-2026-0001",
		"limit":              float64(25),
	})
	if err != nil {
		t.Fatalf("resolveRoute() error = %v, want nil", err)
	}
	if got, want := route.Method, "GET"; got != want {
		t.Fatalf("route.Method = %q, want %q", got, want)
	}
	if got, want := route.Path, "/api/v0/supply-chain/advisories/evidence"; got != want {
		t.Fatalf("route.Path = %q, want %q", got, want)
	}
	if got, want := route.Query["advisory_id"], "GHSA-aaaa-bbbb-cccc"; got != want {
		t.Fatalf("route.Query[advisory_id] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["package_id"], "pkg:npm/example"; got != want {
		t.Fatalf("route.Query[package_id] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["repository_id"], "repo://example/api"; got != want {
		t.Fatalf("route.Query[repository_id] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["service_id"], "service:payments-api"; got != want {
		t.Fatalf("route.Query[service_id] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["workload_id"], "workload:payments-api"; got != want {
		t.Fatalf("route.Query[workload_id] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["source"], "osv"; got != want {
		t.Fatalf("route.Query[source] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["after_advisory_key"], "CVE-2026-0001"; got != want {
		t.Fatalf("route.Query[after_advisory_key] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["limit"], "25"; got != want {
		t.Fatalf("route.Query[limit] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["detail"], "summary"; got != want {
		t.Fatalf("route.Query[detail] = %#v, want %#v", got, want)
	}
}

func TestResolveRouteAdvisoryEvidenceDefaultsAndDetailForwarding(t *testing.T) {
	t.Parallel()

	def, err := resolveRoute("list_advisory_evidence", map[string]any{"cve_id": "CVE-2026-0001"})
	if err != nil {
		t.Fatalf("resolveRoute(default) error = %v", err)
	}
	if got, want := def.Query["detail"], "summary"; got != want {
		t.Errorf("default detail = %q, want %q", got, want)
	}
	if got, want := def.Query["limit"], "10"; got != want {
		t.Errorf("default limit = %q, want %q", got, want)
	}

	for _, detail := range []string{"summary", "handles", "full", "invalid"} {
		got, err := resolveRoute("list_advisory_evidence", map[string]any{
			"cve_id": "CVE-2026-0001",
			"detail": detail,
		})
		if err != nil {
			t.Fatalf("resolveRoute(detail=%q) error = %v", detail, err)
		}
		if got.Query["detail"] != detail {
			t.Errorf("forwarded detail = %q, want %q", got.Query["detail"], detail)
		}
	}
}

func TestAdvisoryEvidenceToolSchemaAdvertisesRepositoryScope(t *testing.T) {
	t.Parallel()

	var tool ToolDefinition
	for _, candidate := range supplyChainTools() {
		if candidate.Name == "list_advisory_evidence" {
			tool = candidate
			break
		}
	}
	if tool.Name == "" {
		t.Fatal("list_advisory_evidence tool missing")
	}
	inputSchema, ok := tool.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("InputSchema type = %T, want map[string]any", tool.InputSchema)
	}
	properties, ok := inputSchema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties type = %T, want map[string]any", inputSchema["properties"])
	}
	for _, property := range []string{"repository_id", "service_id", "workload_id"} {
		property := property
		schema, ok := properties[property].(map[string]any)
		if !ok {
			t.Fatalf("%s schema = %T, want map[string]any", property, properties[property])
		}
		if got, want := schema["type"], "string"; got != want {
			t.Fatalf("%s.type = %#v, want %#v", property, got, want)
		}
		description, _ := schema["description"].(string)
		if !containsAll(description, "impact", "finding") {
			t.Fatalf("%s.description = %q, want impact-finding semantics", property, description)
		}
	}

	detailSchema, ok := properties["detail"].(map[string]any)
	if !ok {
		t.Fatalf("detail schema = %T, want map[string]any", properties["detail"])
	}
	if got, want := detailSchema["default"], "summary"; got != want {
		t.Fatalf("detail.default = %#v, want %q", got, want)
	}
	limitSchema, ok := properties["limit"].(map[string]any)
	if !ok {
		t.Fatalf("limit schema = %T, want map[string]any", properties["limit"])
	}
	if got, want := limitSchema["default"], 10; got != want {
		t.Fatalf("limit.default = %#v, want %d", got, want)
	}
}

func TestDispatchToolAdvisoryEvidenceDetailDefaultsAndValidation(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	h := &query.SupplyChainHandler{
		AdvisoryEvidence: stubAdvisoryEvidenceStore{
			rows: []advisory.EvidenceRow{
				{
					Key:             "CVE-2026-0001",
					CanonicalID:     "CVE-2026-0001",
					Sources:         []advisory.SourceEvidence{{Source: "nvd", ID: "CVE-2026-0001", SeverityLabel: "HIGH", CVSSScore: 8.8}},
					EvidenceFactIDs: []string{"fact-1"},
				},
			},
		},
	}
	h.Mount(mux)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	res, err := dispatchTool(context.Background(), mux, "list_advisory_evidence", map[string]any{"cve_id": "CVE-2026-0001"}, "", logger)
	if err != nil {
		t.Fatalf("dispatchTool(default) error = %v", err)
	}
	if res.IsError {
		t.Fatalf("dispatchTool(default) IsError = true: %#v", res.Envelope)
	}
	data, _ := res.Envelope.Data.(map[string]any)
	if got, want := data["detail"], "summary"; got != want {
		t.Errorf("default detail = %#v, want %q", got, want)
	}
	if got, want := data["limit"], float64(10); got != want {
		t.Errorf("default limit = %#v, want %v", got, want)
	}
	if res.Envelope.Truth == nil || len(res.Envelope.Truth.Omissions) == 0 {
		t.Errorf("default summary call missing truth.omissions: %#v", res.Envelope.Truth)
	}

	for _, badDetail := range []string{"invalid", "SUMMARY"} {
		badRes, err := dispatchTool(context.Background(), mux, "list_advisory_evidence", map[string]any{
			"cve_id": "CVE-2026-0001",
			"detail": badDetail,
		}, "", logger)
		if err != nil {
			t.Fatalf("dispatchTool(detail=%q) error = %v", badDetail, err)
		}
		if !badRes.IsError {
			t.Fatalf("dispatchTool(detail=%q) IsError = false, want true", badDetail)
		}
		if badRes.Envelope == nil || badRes.Envelope.Error == nil {
			t.Fatalf("dispatchTool(detail=%q) error envelope missing: %#v", badDetail, badRes.Envelope)
		}
		if got, want := badRes.Envelope.Error.Code, querycontract.ErrorCodeInvalidArgument; got != want {
			t.Errorf("detail=%q error.code = %q, want %q", badDetail, got, want)
		}
		if got, want := badRes.Envelope.Error.Message, advisory.EvidenceDetailInvalidMessage; got != want {
			t.Errorf("detail=%q error.message = %q, want %q", badDetail, got, want)
		}
	}
}
