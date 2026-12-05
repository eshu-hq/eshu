// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

const (
	askTestAPIKey        = "coreserve-ask-test-key"
	askTestCredEnv       = "CORESERVE_ASK_TEST_PROVIDER_KEY"
	askTestCredValue     = "stub-ask-provider-key"
	askTestCitationRef   = "citation:coreserve-ask-test"
	askTestRawSummary    = "Raw packet summary for demo entrypoint."
	askTestNarratedProse = "Narrated proof: the demo service exposes one verified entrypoint."
)

// TestBuildAskDefaultOff proves BuildAsk fails closed when Ask is disabled
// (empty or nil Getenv, or enabled without a provider profile): AdapterReady
// is false, POST /api/v0/ask returns 503 unavailable, trailing slash returns
// 404, non-POST returns 405, and foreign paths return 404.
func TestBuildAskDefaultOff(t *testing.T) {
	cases := []struct {
		name   string
		getenv func(string) string
	}{
		{name: "empty_env", getenv: func(string) string { return "" }},
		{name: "nil_getenv", getenv: nil},
		{
			name: "enabled_without_profile",
			getenv: func(k string) string {
				if k == "ESHU_ASK_ENABLED" {
					return "true"
				}
				return ""
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := coreserve.BuildAsk(coreserve.AskDeps{
				Getenv:           tc.getenv,
				InProcessHandler: http.NewServeMux(),
				Logger:           slog.Default(),
			})
			if res.AdapterReady() {
				t.Fatalf("AdapterReady() = true; want false")
			}
			if res.Handler == nil {
				t.Fatalf("Handler = nil; want non-nil mounted mux")
			}
			if res.NarrationPosture() == nil {
				t.Fatalf("NarrationPosture() = nil; want non-nil posture func")
			}

			// POST /api/v0/ask -> 503 unavailable
			req := httptest.NewRequest(http.MethodPost, "/api/v0/ask", strings.NewReader(`{"question":"hello"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			res.Handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("POST /api/v0/ask = %d; want 503; body=%s", rec.Code, rec.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode 503 body: %v (raw=%s)", err, rec.Body.String())
			}
			if body["state"] != "unavailable" {
				t.Fatalf("503 state = %q; want %q", body["state"], "unavailable")
			}

			// Trailing slash POST /api/v0/ask/ -> exact-path 404
			slashReq := httptest.NewRequest(http.MethodPost, "/api/v0/ask/", strings.NewReader(`{"question":"hello"}`))
			slashRec := httptest.NewRecorder()
			res.Handler.ServeHTTP(slashRec, slashReq)
			if slashRec.Code != http.StatusNotFound {
				t.Fatalf("POST /api/v0/ask/ = %d; want 404", slashRec.Code)
			}

			// Wrong method GET /api/v0/ask -> 405
			getReq := httptest.NewRequest(http.MethodGet, "/api/v0/ask", nil)
			getRec := httptest.NewRecorder()
			res.Handler.ServeHTTP(getRec, getReq)
			if getRec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("GET /api/v0/ask = %d; want 405", getRec.Code)
			}

			// Foreign route -> 404
			foreignReq := httptest.NewRequest(http.MethodPost, "/api/v0/code/search", nil)
			foreignRec := httptest.NewRecorder()
			res.Handler.ServeHTTP(foreignRec, foreignReq)
			if foreignRec.Code != http.StatusNotFound {
				t.Fatalf("POST /api/v0/code/search = %d; want 404", foreignRec.Code)
			}
		})
	}
}

// TestBuildAskZeroResultSafe proves a zero AskResult reports not-ready and nil
// posture without panicking.
func TestBuildAskZeroResultSafe(t *testing.T) {
	var zero coreserve.AskResult
	if zero.AdapterReady() {
		t.Fatalf("zero AskResult.AdapterReady() = true; want false")
	}
	if zero.NarrationPosture() != nil {
		t.Fatalf("zero AskResult.NarrationPosture() != nil; want nil")
	}
}

// TestBuildAskNarrationPostureAssignableToCoreServeDeps proves at compile time
// and runtime that AskResult.NarrationPosture() assigns directly to
// CoreServeDeps.NarrationPosture without importing any internal package.
func TestBuildAskNarrationPostureAssignableToCoreServeDeps(t *testing.T) {
	res := coreserve.BuildAsk(coreserve.AskDeps{})
	deps := coreserve.CoreServeDeps{
		GraphVerify:      func(context.Context) error { return nil },
		NarrationPosture: res.NarrationPosture(),
	}
	mux, err := coreserve.NewCoreServeMux(deps)
	if err != nil {
		t.Fatalf("NewCoreServeMux: %v", err)
	}
	status := queryNarrationStatus(t, mux, "")
	if status["provider_configured"] != false {
		t.Fatalf("provider_configured = %v; want false", status["provider_configured"])
	}
	if state, _ := status["state"].(string); strings.EqualFold(state, "available") {
		t.Fatalf("state = %q; want non-available when Ask is disabled", state)
	}
}

// TestBuildAskConfiguredAndNarrates proves BuildAsk wires the provider adapter,
// builds the narration posture from AdapterReady, installs it via SetPosture
// internally so narration runs when ESHU_ASK_ENABLED=true and
// ESHU_ASK_NARRATION_ENABLED=true, and exposes a posture directly consumable
// by CoreServeDeps.NarrationPosture.
func TestBuildAskConfiguredAndNarrates(t *testing.T) {
	stub := newAskTestStubProvider(t, askTestNarratedProse)
	inProcess, sawInnerAuth := newAskTestInProcessHandler(askTestRawSummary)

	res := coreserve.BuildAsk(coreserve.AskDeps{
		Getenv:           askTestEnv(stub.srv.URL, true),
		InProcessHandler: inProcess,
		APIKey:           askTestAPIKey,
		Logger:           slog.Default(),
	})
	if !res.AdapterReady() {
		t.Fatalf("AdapterReady() = false; want true when provider profile and credentials are configured")
	}

	// Verify CoreServeDeps.NarrationPosture reports available/ready.
	statusMux, err := coreserve.NewCoreServeMux(coreserve.CoreServeDeps{
		GraphVerify:      func(context.Context) error { return nil },
		APIKey:           askTestAPIKey,
		NarrationPosture: res.NarrationPosture(),
	})
	if err != nil {
		t.Fatalf("NewCoreServeMux: %v", err)
	}
	status := queryNarrationStatus(t, statusMux, askTestAPIKey)
	if status["provider_configured"] != true {
		t.Fatalf("provider_configured = %v; want true (body=%v)", status["provider_configured"], status)
	}
	if state, _ := status["state"].(string); !strings.EqualFold(state, "available") {
		t.Fatalf("narration status state = %q; want available (body=%v)", state, status)
	}

	// Drive POST /api/v0/ask with a caller bearer distinct from AskDeps.APIKey
	// to prove BuildAsk called SetPosture internally AND inner reads forward
	// the caller's request credentials rather than falling back to APIKey.
	const callerBearer = "Bearer caller-scoped-token"
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/ask",
		strings.NewReader(`{"question":"What service entrypoint does the demo repo expose?"}`),
	)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", callerBearer)
	rec := httptest.NewRecorder()
	res.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v0/ask = %d; want 200; body=%s", rec.Code, rec.Body.String())
	}

	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode ask response: %v (raw=%s)", err, rec.Body.String())
	}
	if !stub.sawNarration.Load() {
		t.Fatalf("mock LLM did not receive narration turn; BuildAsk did not install posture via SetPosture")
	}
	prose, _ := got["answer_prose"].(string)
	if !strings.Contains(prose, askTestNarratedProse) {
		t.Fatalf("answer_prose = %q; want narrated prose containing %q", prose, askTestNarratedProse)
	}
	if auth := stub.sawAuth.Load(); auth == nil || *auth != "Bearer "+askTestCredValue {
		gotAuth := "<nil>"
		if auth != nil {
			gotAuth = *auth
		}
		t.Fatalf("provider Authorization = %q; want %q", gotAuth, "Bearer "+askTestCredValue)
	}
	if innerAuth := sawInnerAuth.Load(); innerAuth == nil || *innerAuth != callerBearer {
		gotAuth := "<nil>"
		if innerAuth != nil {
			gotAuth = *innerAuth
		}
		t.Fatalf("in-process Authorization = %q; want %q (must forward caller credentials, not APIKey)", gotAuth, callerBearer)
	}
}

// TestBuildAskNarrationClosedWhenFlagOff is the negative control for narration
// posture gating: with ESHU_ASK_ENABLED=true and ESHU_ASK_NARRATION_ENABLED
// unset, AdapterReady is true, the status endpoint reports provider_configured
// true with a non-available state, and POST /api/v0/ask skips the narration
// turn and returns the raw packet summary.
func TestBuildAskNarrationClosedWhenFlagOff(t *testing.T) {
	stub := newAskTestStubProvider(t, askTestNarratedProse)
	inProcess, _ := newAskTestInProcessHandler(askTestRawSummary)

	res := coreserve.BuildAsk(coreserve.AskDeps{
		Getenv:           askTestEnv(stub.srv.URL, false),
		InProcessHandler: inProcess,
		APIKey:           askTestAPIKey,
		Logger:           slog.Default(),
	})
	if !res.AdapterReady() {
		t.Fatalf("AdapterReady() = false; want true")
	}

	statusMux, err := coreserve.NewCoreServeMux(coreserve.CoreServeDeps{
		GraphVerify:      func(context.Context) error { return nil },
		APIKey:           askTestAPIKey,
		NarrationPosture: res.NarrationPosture(),
	})
	if err != nil {
		t.Fatalf("NewCoreServeMux: %v", err)
	}
	status := queryNarrationStatus(t, statusMux, askTestAPIKey)
	if status["provider_configured"] != true {
		t.Fatalf("provider_configured = %v; want true", status["provider_configured"])
	}
	if state, _ := status["state"].(string); strings.EqualFold(state, "available") {
		t.Fatalf("narration status state = %q; want closed when ESHU_ASK_NARRATION_ENABLED is off", state)
	}

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v0/ask",
		strings.NewReader(`{"question":"What service entrypoint does the demo repo expose?"}`),
	)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	res.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v0/ask = %d; want 200; body=%s", rec.Code, rec.Body.String())
	}
	if stub.sawNarration.Load() {
		t.Fatalf("mock LLM received narration turn when ESHU_ASK_NARRATION_ENABLED was off")
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode ask response: %v", err)
	}
	prose, _ := got["answer_prose"].(string)
	if strings.Contains(prose, askTestNarratedProse) {
		t.Fatalf("answer_prose = %q; unexpectedly contained narrated prose", prose)
	}
	if !strings.Contains(prose, askTestRawSummary) {
		t.Fatalf("answer_prose = %q; want raw packet summary %q", prose, askTestRawSummary)
	}
}

type askTestStubProvider struct {
	srv          *httptest.Server
	sawAuth      atomic.Pointer[string]
	sawNarration atomic.Bool
}

func newAskTestStubProvider(t *testing.T, narratedProse string) *askTestStubProvider {
	t.Helper()
	stub := &askTestStubProvider{}
	var turn atomic.Int32
	stub.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		stub.sawAuth.Store(&auth)
		body, _ := io.ReadAll(r.Body)
		raw := string(body)

		var payload map[string]any
		if strings.Contains(raw, "ask-eshu-narration-v1") {
			stub.sawNarration.Store(true)
			narrJSON, _ := json.Marshal(map[string]any{
				"sentences": []map[string]any{{
					"text":       narratedProse,
					"kind":       "factual",
					"provenance": []map[string]any{{"kind": "citation", "id": askTestCitationRef}},
				}},
			})
			payload = map[string]any{
				"choices": []map[string]any{{
					"message":       map[string]any{"content": string(narrJSON)},
					"finish_reason": "stop",
				}},
				"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
			}
		} else if turn.Add(1) == 1 {
			payload = map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"content": "",
						"tool_calls": []map[string]any{{
							"id":   "call_1",
							"type": "function",
							"function": map[string]any{
								"name":      "find_code",
								"arguments": `{"query":"service entrypoint","repo_id":"repo:demo"}`,
							},
						}},
					},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
			}
		} else {
			payload = map[string]any{
				"choices": []map[string]any{{
					"message":       map[string]any{"content": "final"},
					"finish_reason": "stop",
				}},
				"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
			}
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(stub.srv.Close)
	return stub
}

func newAskTestInProcessHandler(summary string) (http.Handler, *atomic.Pointer[string]) {
	var sawAuth atomic.Pointer[string]
	envelope, _ := json.Marshal(map[string]any{
		"data": map[string]any{
			"answer_packet": map[string]any{
				"prompt_family": "code_topic",
				"primary_tool":  "find_code",
				"truth_class":   "code_hint",
				"summary":       summary,
				"supported":     true,
				"citation_ref":  askTestCitationRef,
				"evidence_handles": []map[string]any{{
					"kind":            "code",
					"repo_id":         "repo:demo",
					"relative_path":   "src/service.go",
					"evidence_family": "code_symbol",
				}},
			},
		},
		"truth": map[string]any{
			"level":     "code_hint",
			"freshness": map[string]any{"state": "fresh"},
		},
		"error": nil,
	})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		sawAuth.Store(&auth)
		if r.URL.Path != "/api/v0/code/search" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(envelope)
	})
	return h, &sawAuth
}

// TestBuildAskNilLoggerFallsBackToSlogDefault proves BuildAsk normalizes a nil
// AskDeps.Logger to slog.Default() before delegating to internal/askwiring so
// engine and MCP runner logs are not silently discarded.
func TestBuildAskNilLoggerFallsBackToSlogDefault(t *testing.T) {
	stub := newAskTestStubProvider(t, askTestNarratedProse)
	inProcess, _ := newAskTestInProcessHandler(askTestRawSummary)

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	res := coreserve.BuildAsk(coreserve.AskDeps{
		Getenv:           askTestEnv(stub.srv.URL, false),
		InProcessHandler: inProcess,
		APIKey:           askTestAPIKey,
		Logger:           nil,
	})
	if !res.AdapterReady() {
		t.Fatalf("AdapterReady() = false; want true")
	}
	if !strings.Contains(buf.String(), "ask: engine budget resolved") {
		t.Fatalf("captured default slog output = %q; want askwiring log line %q (nil Logger must fall back to slog.Default)", buf.String(), "ask: engine budget resolved")
	}
}

func askTestEnv(stubURL string, narrationEnabled bool) func(string) string {
	profilesJSON := fmt.Sprintf(
		`{"profiles":[{"profile_id":"coreserve-ask-test","display_name":"Coreserve Ask Stub","provider_kind":"deepseek","credential_source":{"kind":"environment_variable","handle":%q},"model_id":"deepseek-chat","endpoint_profile_id":%q,"source_classes":["agent_reasoning"]}]}`,
		askTestCredEnv, stubURL,
	)
	values := map[string]string{
		"ESHU_ASK_ENABLED":                     "true",
		"ESHU_SEMANTIC_PROVIDER_PROFILES_JSON": profilesJSON,
		askTestCredEnv:                         askTestCredValue,
	}
	if narrationEnabled {
		values["ESHU_ASK_NARRATION_ENABLED"] = "true"
	}
	return func(key string) string { return values[key] }
}

func queryNarrationStatus(t *testing.T, handler http.Handler, apiKey string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v0/status/answer-narration", nil)
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v0/status/answer-narration = %d; want 200; body=%s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode narration status: %v (raw=%s)", err, rec.Body.String())
	}
	return got
}
