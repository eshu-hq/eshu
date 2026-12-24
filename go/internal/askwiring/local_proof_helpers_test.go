// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package askwiring_test

// local_proof_helpers_test.go contains stub, harness, and assertion helpers
// for the Ask Eshu local proof (local_proof_test.go).

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/askwiring"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/semanticprofile"
)

const (
	askProofAPIKey       = "ask-proof-shared-token"
	askProofCredEnv      = "ASK_PROOF_STUB_KEY"
	askProofCredValue    = "stub-key-not-a-real-secret"
	askProofCitationRef  = "citation:redacted-demo"
	askProofCodeRoute    = "/api/v0/code/search"
	askProofCodeRouteAsk = "/api/v0/ask"
	askProofCleanSummary = "The demo repository exposes one supported service entrypoint."
)

type askStubScript struct {
	mainTurns []openAICompatCompletion
	narration openAICompatCompletion
}

type openAICompatCompletion struct {
	content   string
	toolCalls []openAICompatToolCall
}

type openAICompatToolCall struct {
	id   string
	name string
	args string
}

func newAskStubProvider(t *testing.T, script askStubScript) (*httptest.Server, *atomic.Pointer[string]) {
	t.Helper()
	var turn atomic.Int32
	var sawAuth atomic.Pointer[string]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		sawAuth.Store(&auth)
		body, _ := io.ReadAll(r.Body)
		raw := string(body)
		isNarration := strings.Contains(raw, "ask-eshu-narration-v1")
		var comp openAICompatCompletion
		if isNarration {
			comp = script.narration
		} else {
			idx := int(turn.Add(1)) - 1
			if idx < len(script.mainTurns) {
				comp = script.mainTurns[idx]
			} else {
				comp = script.mainTurns[len(script.mainTurns)-1]
			}
		}
		if !isNarration && strings.Contains(raw, `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(encodeStubSSE(comp))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(encodeStubCompletion(comp))
	}))
	t.Cleanup(srv.Close)
	return srv, &sawAuth
}

func encodeStubCompletion(comp openAICompatCompletion) []byte {
	type fn struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	type tc struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function fn     `json:"function"`
	}
	calls := make([]tc, 0, len(comp.toolCalls))
	for _, c := range comp.toolCalls {
		calls = append(calls, tc{ID: c.id, Type: "function", Function: fn{Name: c.name, Arguments: c.args}})
	}
	finish := "stop"
	var toolCalls any
	if len(calls) > 0 {
		finish = "tool_calls"
		toolCalls = calls
	}
	payload := map[string]any{
		"choices": []map[string]any{{
			"message":       map[string]any{"content": comp.content, "tool_calls": toolCalls},
			"finish_reason": finish,
		}},
		"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
	}
	b, _ := json.Marshal(payload)
	return b
}

func encodeStubSSE(comp openAICompatCompletion) []byte {
	type fn struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	type tc struct {
		Index    int    `json:"index"`
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function fn     `json:"function"`
	}
	calls := make([]tc, 0, len(comp.toolCalls))
	for i, c := range comp.toolCalls {
		calls = append(calls, tc{Index: i, ID: c.id, Type: "function", Function: fn{Name: c.name, Arguments: c.args}})
	}
	finish := "stop"
	delta := map[string]any{}
	if comp.content != "" {
		delta["content"] = comp.content
	}
	if len(calls) > 0 {
		finish = "tool_calls"
		delta["tool_calls"] = calls
	}
	chunk := map[string]any{
		"choices": []map[string]any{{"delta": delta, "finish_reason": finish}},
		"usage":   map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
	}
	cb, _ := json.Marshal(chunk)
	var b strings.Builder
	b.WriteString("data: ")
	b.Write(cb)
	b.WriteString("\n\ndata: [DONE]\n\n")
	return []byte(b.String())
}

func stubProviderProfilesJSON(baseURL string) string {
	return fmt.Sprintf(`{"profiles":[{"profile_id":"local-ask-proof","display_name":"Local Ask Proof Stub","provider_kind":%q,"credential_source":{"kind":"environment_variable","handle":%q},"model_id":"deepseek-chat","endpoint_profile_id":%q,"source_classes":[%q]}]}`,
		semanticprofile.ProviderDeepSeek, askProofCredEnv, baseURL, semanticprofile.SourceAgentReasoning)
}

func citedEnvelopeBody(summary string) []byte {
	packet := map[string]any{
		"prompt_family": "code_topic",
		"primary_tool":  "find_code",
		"truth_class":   "code_hint",
		"summary":       summary,
		"supported":     true,
		"citation_ref":  askProofCitationRef,
		"evidence_handles": []map[string]any{{
			"kind":            "code",
			"repo_id":         "repo:demo",
			"relative_path":   "src/service.go",
			"evidence_family": "code_symbol",
		}},
	}
	envelope := map[string]any{
		"data":  map[string]any{"answer_packet": packet},
		"truth": map[string]any{"level": "code_hint", "freshness": map[string]any{"state": "fresh"}},
		"error": nil,
	}
	b, _ := json.Marshal(envelope)
	return b
}

func askProofEnv(stubURL string, overrides map[string]string) func(string) string {
	base := map[string]string{
		"ESHU_ASK_ENABLED":                      "true",
		"ESHU_ASK_NARRATION_ENABLED":            "true",
		semanticprofile.EnvProviderProfilesJSON: stubProviderProfilesJSON(stubURL),
		askProofCredEnv:                         askProofCredValue,
	}
	for k, v := range overrides {
		if v == "" {
			delete(base, k)
			continue
		}
		base[k] = v
	}
	return func(key string) string { return base[key] }
}

func buildAskProofHandler(t *testing.T, getenv func(string) string, innerLeaf http.Handler) http.Handler {
	t.Helper()
	router, err := query.BuildCoreRouter(query.CoreServeDeps{
		Profile:      query.ProfileProduction,
		GraphBackend: query.GraphBackendNeo4j,
	})
	if err != nil {
		t.Fatalf("BuildCoreRouter() error = %v", err)
	}
	apiMux := http.NewServeMux()
	router.Mount(apiMux)

	authedMux := query.AuthMiddlewareWithScopedTokens(askProofAPIKey, nil, apiMux)

	inProcess := http.Handler(authedMux)
	if innerLeaf != nil {
		leaf := authRequiredLeafHandler{leaf: innerLeaf}
		inProcess = leafOverrideHandler{leafPath: askProofCodeRoute, leaf: leaf, rest: authedMux}
	}

	result := askwiring.BuildAskHandler(getenv, inProcess, askProofAPIKey, slog.Default())
	posture := askwiring.BuildNarrationPosture(getenv, result.AdapterReady())
	result.SetPosture(posture)
	result.Handler.Mount(apiMux)
	if router.Status != nil {
		router.Status.NarrationPosture = posture
	}
	return authedMux
}

type authRequiredLeafHandler struct {
	leaf http.Handler
}

func (h authRequiredLeafHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+askProofAPIKey {
		http.Error(w, "missing propagated authorization", http.StatusUnauthorized)
		return
	}
	h.leaf.ServeHTTP(w, r)
}

type leafOverrideHandler struct {
	leafPath string
	leaf     http.Handler
	rest     http.Handler
}

func (h leafOverrideHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == h.leafPath {
		h.leaf.ServeHTTP(w, r)
		return
	}
	h.rest.ServeHTTP(w, r)
}

func postAskJSON(handler http.Handler, question string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, askProofCodeRouteAsk, strings.NewReader(`{"question":`+jsonQuote(question)+`}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+askProofAPIKey)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func postAskSSE(handler http.Handler, question string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, askProofCodeRouteAsk, strings.NewReader(`{"question":`+jsonQuote(question)+`}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+askProofAPIKey)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

type sseEvent struct {
	name string
	data string
}

func parseSSE(body string) []sseEvent {
	var events []sseEvent
	var cur sseEvent
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			cur.name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			cur.data = strings.TrimPrefix(line, "data: ")
		case line == "":
			if cur.name != "" {
				events = append(events, cur)
			}
			cur = sseEvent{}
		}
	}
	return events
}

func cleanScript(prose string) askStubScript {
	return askStubScript{
		mainTurns: []openAICompatCompletion{
			{toolCalls: []openAICompatToolCall{{id: "call_1", name: "find_code", args: `{"query":"service entrypoint","repo_id":"repo:demo"}`}}},
			{content: "final"},
		},
		narration: openAICompatCompletion{content: fmt.Sprintf(
			`{"sentences":[{"text":%s,"kind":"factual","provenance":[{"kind":"citation","id":%q}]}]}`,
			jsonQuote(prose), askProofCitationRef,
		)},
	}
}

func buildLeakHandler(t *testing.T, leak string) http.Handler {
	t.Helper()
	srv, _ := newAskStubProvider(t, cleanScript(leak))
	getenv := askProofEnv(srv.URL, nil)
	leaf := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(citedEnvelopeBody(askProofCleanSummary))
	})
	return buildAskProofHandler(t, getenv, leaf)
}

func assertNoLeakJSON(t *testing.T, rec *httptest.ResponseRecorder, leak string) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("leak ask status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), leak) {
		t.Fatalf("leak %q present in JSON answer body: %s", leak, rec.Body.String())
	}
}

func assertNoLeakSSE(t *testing.T, rec *httptest.ResponseRecorder, leak string) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("leak ask SSE status = %d, want 200; body: %s", rec.Code, rec.Body.String())
	}
	for _, ev := range parseSSE(rec.Body.String()) {
		if ev.name == "token" && strings.Contains(ev.data, leak) {
			t.Fatalf("leak %q present in SSE token delta: %s", leak, ev.data)
		}
	}
	if strings.Contains(rec.Body.String(), leak) {
		t.Fatalf("leak %q present anywhere in SSE body: %s", leak, rec.Body.String())
	}
}
