// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/security/progress"
	"github.com/eshu-hq/eshu/go/internal/security/remediation"
)

// bigRowsHandler writes a canonical success envelope whose data block carries
// rowCount synthetic rows, each padded to rowBytes, so the serialized response
// can be driven over a chosen byte budget deterministically.
func bigRowsHandler(t *testing.T, rowCount, rowBytes int) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rows := make([]any, 0, rowCount)
		for i := 0; i < rowCount; i++ {
			rows = append(rows, map[string]any{
				"id":   i,
				"blob": strings.Repeat("x", rowBytes),
			})
		}
		query.WriteSuccess(w, r, http.StatusOK, map[string]any{
			"source":  "content",
			"results": rows,
		}, query.BuildTruthEnvelope(
			query.ProfileLocalAuthoritative,
			"code_search.fuzzy_symbol",
			query.TruthBasisContentIndex,
			"resolved from content index fallback",
		))
	})
}

// dispatchWithBudget dispatches find_symbol, a tool that does not page, so the
// tests built on it keep exercising the over-budget error envelope. The paging
// tools (budgetPagedTools) answer an over-budget reply with a page instead and
// are covered by dispatch_budget_page_test.go.
func dispatchWithBudget(t *testing.T, handler http.Handler, budget int) (*dispatchResult, error) {
	t.Helper()
	return dispatchToolWithOptions(
		context.Background(),
		handler,
		"find_symbol",
		map[string]any{"symbol": "Handle", "limit": 5},
		"",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		dispatchOptions{responseByteBudget: budget},
	)
}

// singleEnvelopeMarshalBytes returns the size of a single JSON marshal of the
// handler's envelope, dispatched with the budget disabled so the payload is the
// untrimmed wire envelope. It lets a test assert that one copy fits under a
// budget, isolating the duplicate-copy accounting from raw payload size.
func singleEnvelopeMarshalBytes(t *testing.T, handler http.Handler) int {
	t.Helper()
	result, err := dispatchWithBudget(t, handler, 0)
	if err != nil {
		t.Fatalf("dispatchWithBudget(budget=0) error = %v, want nil", err)
	}
	if result.Envelope == nil {
		t.Fatal("expected a canonical envelope to size")
	}
	encoded, err := json.Marshal(result.Envelope)
	if err != nil {
		t.Fatalf("json.Marshal(envelope) error = %v, want nil", err)
	}
	return len(encoded)
}

func TestDispatchToolResponseOverBudgetReturnsBoundedEnvelope(t *testing.T) {
	t.Parallel()

	// 200 rows * ~256 bytes each easily exceeds a 4 KiB budget.
	handler := bigRowsHandler(t, 200, 256)
	result, err := dispatchWithBudget(t, handler, 4*1024)
	if err != nil {
		t.Fatalf("dispatchToolWithOptions() error = %v, want nil", err)
	}
	if result.Envelope == nil {
		t.Fatal("over-budget result must still be a canonical envelope, got nil")
	}
	if !result.IsError {
		t.Fatal("over-budget result IsError = false, want true")
	}
	if result.Envelope.Error == nil {
		t.Fatal("over-budget envelope must carry an error block")
	}
	if got, want := result.Envelope.Error.Code, errorCodeResponseOverBudget; got != want {
		t.Fatalf("error code = %q, want %q", got, want)
	}
	details := result.Envelope.Error.Details
	if details == nil {
		t.Fatal("over-budget error must carry details with budget accounting")
	}
	if _, ok := details["response_bytes"]; !ok {
		t.Fatalf("details missing response_bytes: %#v", details)
	}
	if _, ok := details["budget_bytes"]; !ok {
		t.Fatalf("details missing budget_bytes: %#v", details)
	}
	guidance, ok := details["guidance"].(string)
	if !ok || strings.TrimSpace(guidance) == "" {
		t.Fatalf("details must teach the agent how to narrow, got %#v", details["guidance"])
	}
	// The bounded over-budget envelope must itself be small.
	if size := estimateResponseBytes(result); size > 4*1024 {
		t.Fatalf("over-budget replacement envelope is %d bytes, must stay within budget", size)
	}
}

func TestDispatchToolResponseWithinBudgetPassesThrough(t *testing.T) {
	t.Parallel()

	handler := bigRowsHandler(t, 2, 16)
	result, err := dispatchWithBudget(t, handler, 1<<20)
	if err != nil {
		t.Fatalf("dispatchToolWithOptions() error = %v, want nil", err)
	}
	if result.Envelope == nil {
		t.Fatal("within-budget result envelope is nil")
	}
	if result.IsError {
		t.Fatalf("within-budget result IsError = true, want false; envelope = %#v", result.Envelope)
	}
	if result.Envelope.Error != nil {
		t.Fatalf("within-budget envelope must have no error block, got %#v", result.Envelope.Error)
	}
	if result.Envelope.Truth == nil || result.Envelope.Truth.Capability != "code_search.fuzzy_symbol" {
		t.Fatalf("within-budget truth = %#v, want code search truth preserved", result.Envelope.Truth)
	}
}

func TestDispatchToolZeroBudgetDisablesEnforcement(t *testing.T) {
	t.Parallel()

	handler := bigRowsHandler(t, 200, 256)
	result, err := dispatchWithBudget(t, handler, 0)
	if err != nil {
		t.Fatalf("dispatchToolWithOptions() error = %v, want nil", err)
	}
	if result.Envelope == nil {
		t.Fatal("disabled-budget result envelope is nil")
	}
	if result.IsError {
		t.Fatal("disabled-budget result must pass through unchanged (IsError=false)")
	}
}

func TestDispatchToolResponseDoubledWireUsesFullResource(t *testing.T) {
	t.Parallel()

	// handleMessage serializes an envelope-backed result onto the wire twice:
	// once as the embedded resource.Text block and again as StructuredContent.
	// A response whose single envelope marshal sits in the upper half of the
	// budget passes a naive single-marshal guard yet ships ~2x that on the wire. The
	// budget must account for the duplicate copy and retain the full resource.
	const budget = defaultToolResponseByteBudget // 64 KiB

	// 100 rows * 512 bytes marshals to ~53 KiB once: under the 64 KiB budget,
	// so a naive single-marshal guard would wave it through. The doubled wire
	// payload (resource.Text + structuredContent) lands near ~110 KiB, so the
	// structured copy must be omitted.
	handler := bigRowsHandler(t, 100, 512)

	result, err := dispatchWithBudget(t, handler, budget)
	if err != nil {
		t.Fatalf("dispatchToolWithOptions() error = %v, want nil", err)
	}
	// Guard the test's own premise: one marshal of this payload must sit under
	// the budget, so the fallback can only be caused by the duplicate copy.
	if single := singleEnvelopeMarshalBytes(t, handler); single >= budget {
		t.Fatalf("test payload single marshal = %d bytes, must stay under %d to prove the duplicate-copy guard", single, budget)
	}
	if result.Envelope == nil || result.Envelope.Error != nil || result.IsError {
		t.Fatalf("resource fallback lost the complete envelope: %#v", result)
	}
	if !result.ResourceOnly {
		t.Fatal("doubled wire payload did not select resource fallback")
	}
	if size := estimateResponseBytes(result); size > budget {
		t.Fatalf("resource-only response = %d bytes, want <= %d", size, budget)
	}
}

func TestLargeSecretInvestigationKeepsFullResourceWithinBudget(t *testing.T) {
	t.Parallel()

	// Ten findings with long redacted excerpts fit as one canonical envelope
	// but exceed the wire budget when sent twice.
	handler := bigRowsHandler(t, 10, 5500)
	request := &jsonrpcRequest{JSONRPC: "2.0", ID: float64(7), Method: "tools/call"}
	params, err := json.Marshal(map[string]any{
		"name":      "investigate_hardcoded_secrets",
		"arguments": map[string]any{"repo_id": "repository:largest"},
	})
	if err != nil {
		t.Fatalf("marshal tool arguments: %v", err)
	}
	request.Params = params
	server := NewServer(handler, slog.New(slog.NewTextHandler(io.Discard, nil)))
	response := server.handleMessage(context.Background(), request, "")
	if response == nil || response.Error != nil {
		t.Fatalf("handleMessage() = %#v, want successful tool result", response)
	}
	result, ok := response.Result.(mcpToolResult)
	if !ok {
		t.Fatalf("result type = %T, want mcpToolResult", response.Result)
	}
	if result.IsError {
		t.Fatalf("large single-copy result unexpectedly failed: %#v", result)
	}
	if result.StructuredContent != nil {
		t.Fatalf("oversized duplicate retained structuredContent: %T", result.StructuredContent)
	}
	if len(result.Content) != 2 || result.Content[1].Resource == nil {
		t.Fatalf("content = %#v, want summary and full envelope resource", result.Content)
	}
	var envelope query.ResponseEnvelope
	if err := json.Unmarshal([]byte(result.Content[1].Resource.Text), &envelope); err != nil {
		t.Fatalf("resource contains invalid envelope JSON: %v", err)
	}
	data, ok := envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("data type = %T, want map", envelope.Data)
	}
	rows, ok := data["results"].([]any)
	if !ok || len(rows) != 10 {
		t.Fatalf("resource rows = %d, want 10", len(rows))
	}
	for i, value := range rows {
		row, ok := value.(map[string]any)
		if !ok || row["id"] != float64(i) || row["blob"] != strings.Repeat("x", 5500) {
			t.Fatalf("resource row %d lost evidence: %#v", i, value)
		}
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	estimated := estimateResponseBytes(&dispatchResult{
		Value: &envelope, Envelope: &envelope,
		ToolName: "investigate_hardcoded_secrets", ResourceOnly: true,
	})
	if estimated != len(encoded) {
		t.Fatalf("result-object estimate = %d bytes, serialized result = %d", estimated, len(encoded))
	}
	wrapper, err := json.Marshal(response)
	if err != nil || len(wrapper) <= len(encoded) {
		t.Fatalf("JSON-RPC wrapper size = %d, result size = %d, err = %v", len(wrapper), len(encoded), err)
	}
	if len(encoded) > defaultToolResponseByteBudget {
		t.Fatalf("result wire size = %d, want <= %d", len(encoded), defaultToolResponseByteBudget)
	}
}

func TestPlainJSONResponseKeepsEscapedPayloadInResource(t *testing.T) {
	t.Parallel()

	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []any{map[string]any{"body": strings.Repeat("\"", 12000)}},
		})
	})
	result, err := dispatchWithBudget(t, handler, defaultToolResponseByteBudget)
	if err != nil || result == nil || result.IsError || !result.ResourceOnly {
		t.Fatalf("plain JSON fallback = (%+v, %v), want complete resource", result, err)
	}
	rendered := renderToolResult("find_code", result)
	if rendered.StructuredContent != nil || len(rendered.Content) != 2 || rendered.Content[1].Resource == nil {
		t.Fatalf("rendered plain result = %#v, want only summary and resource", rendered)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(rendered.Content[1].Resource.Text), &payload); err != nil {
		t.Fatalf("plain resource JSON: %v", err)
	}
	rows, ok := payload["results"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("plain resource results = %#v, want one row", payload["results"])
	}
	encoded, err := json.Marshal(rendered)
	if err != nil || len(encoded) != estimateResponseBytes(result) || len(encoded) > defaultToolResponseByteBudget {
		t.Fatalf("plain wire size = %d, estimated = %d, err = %v", len(encoded), estimateResponseBytes(result), err)
	}
}

func TestDefaultDispatchAppliesResponseBudget(t *testing.T) {
	t.Parallel()

	// dispatchTool (no explicit options) must apply the default byte budget so
	// every MCP tool response is hub-throttled, not just option-driven tests.
	// Build a response large enough to exceed the default budget.
	rowBytes := 512
	rowCount := (defaultToolResponseByteBudget / rowBytes) + 64
	handler := bigRowsHandler(t, rowCount, rowBytes)
	result, err := dispatchTool(
		context.Background(),
		handler,
		"find_symbol",
		map[string]any{"symbol": "Handle", "limit": 5},
		"",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err != nil {
		t.Fatalf("dispatchTool() error = %v, want nil", err)
	}
	if result.Envelope == nil || result.Envelope.Error == nil {
		t.Fatalf("default dispatch must enforce the response budget, got %#v", result)
	}
	if got, want := result.Envelope.Error.Code, errorCodeResponseOverBudget; got != want {
		t.Fatalf("default dispatch error code = %q, want %q", got, want)
	}
}

type stubProgressEvaluator struct {
	report remediation.ProgressReport
}

func (s stubProgressEvaluator) Evaluate(_ context.Context, _ remediation.ProgressRequest) (remediation.ProgressReport, error) {
	return s.report, nil
}

func TestRemediationProgressDispatchWithinMCPDualBudgetPreservesPrimarySlices(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	deltas := make([]remediation.FindingDelta, 30)
	for i := range deltas {
		deltas[i] = remediation.FindingDelta{
			Identity: remediation.FindingIdentity{
				Provider: "aws", SourceService: "inspector2", AccountID: "123456789012",
				Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
				ResourceID: fmt.Sprintf("i-delta-%04d", i), CVEID: fmt.Sprintf("CVE-2026-%04d", i),
				PackageName: "openssl", FindingKey: fmt.Sprintf("fk-%04d", i),
			},
			Classification: remediation.DeltaPatchedOnActive, Severity: "CRITICAL",
			ScanStatus: "ACTIVE", Reason: "verified_patched_on_active_resource",
		}
	}
	verdicts := make([]remediation.TicketVerification, 25)
	for i := range verdicts {
		verdicts[i] = remediation.TicketVerification{
			WorkItemKey: fmt.Sprintf("SEC-%04d", i), ProjectKey: "SEC",
			Title: fmt.Sprintf("Remediate CVE-%04d", i), Status: "In Progress",
			Verdict: remediation.VerdictInProgressActive, VerdictReason: "active remediation",
		}
	}
	unticketed := make([]remediation.UnticketedExposure, 25)
	for i := range unticketed {
		unticketed[i] = remediation.UnticketedExposure{
			AccountID: "123456789012", Region: "us-east-1", ResourceType: "AWS_EC2_INSTANCE",
			ResourceID: fmt.Sprintf("i-open-%04d", i), CriticalCount: 2, HighCount: 4,
			Verdict: remediation.VerdictUnassigned, Reason: "no assigned ticket",
		}
	}
	// 2,500 ScanLapseWarnings (> 500 KiB raw) would starve primary sections and
	// trip mcp_response_over_budget when budgeted on raw HTTP bytes.
	warnings := make([]remediation.ScanLapseWarning, 2500)
	for i := range warnings {
		warnings[i] = remediation.ScanLapseWarning{
			AccountID: "123456789012", Region: "us-east-1",
			ResourceID: fmt.Sprintf("i-lapsed-%05d", i),
			Scope:      "aws/inspector2/us-east-1/AWS_EC2_INSTANCE",
			ScanStatus: "INACTIVE", Reason: "scan_status_inactive",
			LastScannedAt: &now, AffectedFindingsCount: 2,
		}
	}

	mux := http.NewServeMux()
	(&progress.Handler{
		Service: stubProgressEvaluator{report: remediation.ProgressReport{
			Deltas:              deltas,
			ScanLapseWarnings:   warnings,
			TicketVerdicts:      verdicts,
			UnticketedExposures: unticketed,
			Truth: remediation.TruthMetadata{
				BaselineAvailable: true, CurrentMode: "live",
				WorkItemsEvaluated: true, ScanLapseDetected: true, EvaluatedAt: now,
			},
		}},
		Profile: querycontract.ProfileProduction,
	}).Mount(mux)

	params, err := json.Marshal(map[string]any{
		"name":      "get_security_remediation_progress",
		"arguments": map[string]any{},
	})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	// The handler sizes its warning trim to routeSizedResponseByteBudget.
	server := NewServer(mux, slog.New(slog.NewTextHandler(io.Discard, nil)),
		WithResponseByteBudget(routeSizedResponseByteBudget))
	resp := server.handleMessage(context.Background(), &jsonrpcRequest{
		JSONRPC: "2.0", ID: float64(42), Method: "tools/call", Params: params,
	}, "")
	if resp == nil || resp.Error != nil {
		t.Fatalf("handleMessage() = %#v, want successful tool result", resp)
	}
	toolRes, ok := resp.Result.(mcpToolResult)
	if !ok {
		t.Fatalf("result type = %T, want mcpToolResult", resp.Result)
	}
	if toolRes.IsError {
		t.Fatalf("get_security_remediation_progress tripped MCP error (expected within budget): %#v", toolRes)
	}
	encoded, err := json.Marshal(toolRes)
	if err != nil {
		t.Fatalf("marshal mcpToolResult: %v", err)
	}
	if len(encoded) > routeSizedResponseByteBudget {
		t.Fatalf("rendered mcpToolResult = %d bytes, want <= %d", len(encoded), routeSizedResponseByteBudget)
	}
	if len(toolRes.Content) < 2 || toolRes.Content[1].Resource == nil {
		t.Fatalf("expected embedded envelope resource in dual result, got %#v", toolRes.Content)
	}
	var env struct {
		Data  progress.Response            `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal([]byte(toolRes.Content[1].Resource.Text), &env); err != nil {
		t.Fatalf("unmarshal resource envelope: %v", err)
	}
	if len(env.Data.Deltas) != len(deltas) {
		t.Fatalf("deltas starved: got %d, want %d", len(env.Data.Deltas), len(deltas))
	}
	if len(env.Data.TicketVerdicts) != len(verdicts) {
		t.Fatalf("ticket_verdicts starved: got %d, want %d", len(env.Data.TicketVerdicts), len(verdicts))
	}
	if len(env.Data.UnticketedExposures) != len(unticketed) {
		t.Fatalf("unticketed_exposures starved: got %d, want %d", len(env.Data.UnticketedExposures), len(unticketed))
	}
	if len(env.Data.ScanLapseWarnings) >= len(warnings) {
		t.Fatalf("scan_lapse_warnings not trimmed: got %d, orig %d", len(env.Data.ScanLapseWarnings), len(warnings))
	}
	if !env.Data.ScanLapseWarningsTruncated || env.Data.TotalScanLapseWarnings != len(warnings) {
		t.Fatalf("warning truncation metadata = (trunc=%v total=%d), want (true, %d)",
			env.Data.ScanLapseWarningsTruncated, env.Data.TotalScanLapseWarnings, len(warnings))
	}
	if !env.Data.Truncated || env.Truth == nil || !env.Truth.Truncated {
		t.Fatalf("expected explicit truncation flags, got data.truncated=%v truth=%+v", env.Data.Truncated, env.Truth)
	}
}
