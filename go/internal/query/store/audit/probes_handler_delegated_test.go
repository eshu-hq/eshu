// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/askwiring"
	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/query/toolcatalog"
	"github.com/eshu-hq/eshu/go/internal/semanticprofile"
)

// delegatedCapabilities is the closed allow-list of capabilities that may
// declare [delegated] (arbiter ruling D, #10880 AC1). Each names why its own
// handler reads no store. A second entry needs a new ruling, so the guard
// (delegatedAllowListProblems) fails on more than maxDelegatedCapabilities.
var delegatedCapabilities = map[string]string{
	"ask.natural_language_answer": "the Ask handler holds only an Asker and a Logger; the engine answers by " +
		"dispatching read-only MCP tools through the mounted API handler in-process, and each tool's own " +
		"capability declares the stores behind it, except the tools in delegateToolsWithoutCapability",
}

// maxDelegatedCapabilities pins the allow-list size the ruling granted.
const maxDelegatedCapabilities = 1

// askRoute is the route the Ask handler mounts.
const askRoute = "/api/v0/ask"

// delegatedProbe drives one route of a capability that declares [delegated]
// against its production wiring, with a capturing inner handler standing in
// for the mounted API handler the capability dispatches through. Its own
// routes must record zero SQL and zero graph reads in every variant (the
// no-store kind it joins), an answer probe must dispatch every scripted call
// and at least one inner request (none means the capability is really
// status_fixed), and every inner request must land on a registered route and
// equal what the production MCP router builds for the same tool and
// arguments.
//
// Limits: delegatedInner stands in for the mounted API handler that
// cmd/core-api (coreDeferredHandler) and cmd/eshu-local-api (apiHandler) pass
// as BuildAskHandler's inProcessHandler; no pin checks that those call sites
// pass the mounted mux rather than a stub. A scoped-grant variant never
// reaches an inner dispatch: the engine refuses an authenticated caller whose
// request carries no Authorization header, and the probe sets the grant on
// the context only, so scoped variants are held to zero reads but their
// dispatch path is not driven.
type delegatedProbe struct {
	capability, variant string
	// body and accept are the request; accept selects an SSE variant.
	body, accept string
	// status is the expected response code; zero means any 2xx.
	status int
	// refusal marks a wiring-state refusal (the default-off handler). It is
	// checked here and in every no-read variant, but it does not join
	// handlerProbes(): the tool replay keeps one handler per type, and the
	// answering wiring is the one that could read.
	refusal bool
	// calls are the tool calls the scripted provider issues; an answer probe
	// must see each of them dispatched.
	calls []scriptedCall
	// build wires the handler like production. It must reach the handler only
	// through askwiring.BuildAskHandler (the port pin checks the literal).
	build func(sql *audit.Recorder, graph *audit.GraphRecorder, second bool) mounter
}

// scriptedCall is one tool call the scripted provider returns.
type scriptedCall struct {
	tool string
	args map[string]any
}

// askScript is the first-turn tool plan of every Ask answer probe: a POST
// tool with a body and a GET tool with a query, both owned by a capability.
var askScript = []scriptedCall{
	{tool: "find_code", args: map[string]any{"query": "handler", "repo_id": canonicalProbeRepo, "limit": 5}},
	{tool: "get_capability_catalog", args: map[string]any{}},
}

// delegatedProbeFamilies lists every delegated capability's probes.
var delegatedProbeFamilies = []func() []delegatedProbe{askDelegatedProbes}

// askDelegatedProbes probes POST /api/v0/ask as JSON, as SSE, and default-off.
func askDelegatedProbes() []delegatedProbe {
	const capability = "ask.natural_language_answer"
	body := `{"question":"where is the probe handler defined?"}`
	return []delegatedProbe{
		{capability: capability, variant: "JSON answer", body: body, calls: askScript, build: askBuild},
		{capability: capability, variant: "SSE answer", body: body, accept: "text/event-stream", calls: askScript, build: askBuild},
		{
			capability: capability, variant: "default-off refusal", body: body, status: http.StatusServiceUnavailable,
			refusal: true, build: askDisabledBuild,
		},
	}
}

// askBuild is the answering Ask wiring: BuildAskHandler with Ask enabled and
// an agent_reasoning profile on the scripted provider. It ignores the second
// wiring state: the Ask handler has one wiring, so both states build the same
// handler.
func askBuild(*audit.Recorder, *audit.GraphRecorder, bool) mounter {
	return askHandler(scriptedProvider(askScript), true)
}

// askDisabledBuild is the production default: ESHU_ASK_ENABLED unset, so
// BuildAskHandler returns a handler with a nil Asker that answers 503.
func askDisabledBuild(*audit.Recorder, *audit.GraphRecorder, bool) mounter {
	return askHandler("", false)
}

var askHandlers sync.Map // providerURL + enabled -> *ask.Handler

// askHandler builds (once per provider and state) the Ask handler through
// askwiring.BuildAskHandler with a fake getenv. The handler holds no store
// port, so one instance serves every variant and the tool replay.
func askHandler(providerURL string, enabled bool) mounter {
	key := fmt.Sprintf("%s|%v", providerURL, enabled)
	if h, ok := askHandlers.Load(key); ok {
		return h.(mounter)
	}
	env := map[string]string{}
	if enabled {
		env[askwiring.EnvAskEnabled] = "true"
		env["ESHU_PROBE_PROVIDER_KEY"] = "probe-credential"
		env[semanticprofile.EnvProviderProfilesJSON] = `[{"profile_id":"probe","provider_kind":"` +
			semanticprofile.ProviderOpenAICompatible + `","model_id":"probe-model","endpoint_profile_id":"` + providerURL +
			`","credential_source":{"kind":"environment_variable","handle":"ESHU_PROBE_PROVIDER_KEY"},` +
			`"source_classes":["` + semanticprofile.SourceAgentReasoning + `"]}]`
	}
	result := askwiring.BuildAskHandler(func(k string) string { return env[k] }, delegatedInner,
		"", slog.New(slog.DiscardHandler))
	if enabled && !result.AdapterReady() {
		panic("askwiring.BuildAskHandler did not build an engine for the scripted provider")
	}
	h, _ := askHandlers.LoadOrStore(key, result.Handler)
	return h.(mounter)
}

// innerRequest is one request a delegated handler dispatched in-process.
type innerRequest struct{ method, uri, body string }

func (r innerRequest) String() string { return r.method + " " + r.uri + " " + r.body }

// innerSink collects the inner requests of one probe run; it travels in the
// request context, which the engine and the MCP dispatch carry through.
type innerSink struct {
	mu       sync.Mutex
	requests []innerRequest
}

type innerSinkKey struct{}

// delegatedInner stands in for the mounted API handler: it records each
// request into the context's sink and answers an empty JSON object.
var delegatedInner = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	if sink, ok := r.Context().Value(innerSinkKey{}).(*innerSink); ok {
		sink.mu.Lock()
		sink.requests = append(sink.requests, readInner(r))
		sink.mu.Unlock()
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{}`))
})

func readInner(r *http.Request) innerRequest {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	return innerRequest{r.Method, r.URL.RequestURI(), string(body)}
}

var scriptedProviders sync.Map // script key -> URL

// scriptedProvider serves an OpenAI-compatible chat completions endpoint that
// answers the first turn with calls (when any) and every turn after a tool
// result with a final answer, as JSON or as an event stream. It is stateless,
// so one server serves every probe with the same script.
func scriptedProvider(calls []scriptedCall) string {
	key := fmt.Sprint(calls)
	if url, ok := scriptedProviders.Load(key); ok {
		return url.(string)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		toolTurn := len(calls) > 0
		for _, m := range req.Messages {
			if m.Role == "tool" {
				toolTurn = false
			}
		}
		var toolCalls []map[string]any
		if toolTurn {
			for i, call := range calls {
				args, _ := json.Marshal(call.args)
				toolCalls = append(toolCalls, map[string]any{
					"index": i, "id": fmt.Sprintf("call-%d", i), "type": "function",
					"function": map[string]any{"name": call.tool, "arguments": string(args)},
				})
			}
		}
		content, finish := "The probe handler is defined in the scripted answer.", "stop"
		if toolTurn {
			content, finish = "", "tool_calls"
		}
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			delta := map[string]any{"content": content}
			if toolTurn {
				delta = map[string]any{"tool_calls": toolCalls}
			}
			chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": finish}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
			return
		}
		message := map[string]any{"content": content, "tool_calls": toolCalls}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": message, "finish_reason": finish}}})
	}))
	url, _ := scriptedProviders.LoadOrStore(key, server.URL)
	return url.(string)
}

// noStore returns p as a no-store probe of the Ask route.
func (p delegatedProbe) noStore() noStoreProbe {
	return noStoreProbe{
		capability: p.capability, variant: p.variant, target: askRoute, body: p.body,
		accept: p.accept, status: p.status, build: p.build,
	}
}

// delegatedProbes runs every family in delegatedProbeFamilies.
func delegatedProbes() []delegatedProbe {
	var out []delegatedProbe
	for _, family := range delegatedProbeFamilies {
		out = append(out, family()...)
	}
	return out
}

// delegatedNoStoreProbes is the noStoreProbeFamilies entry of the delegated
// kind: the answer probes of every allow-listed capability whose matrix row
// declares exactly [delegated]. A capability still waived under another
// declaration joins nothing, so the machinery runs on the real tree only once
// the row is flipped; delegatedProbeProblems drives every probe regardless.
func delegatedNoStoreProbes() []noStoreProbe {
	declared := matrixDeclarations()
	var out []noStoreProbe
	for _, p := range delegatedProbes() {
		if _, listed := delegatedCapabilities[p.capability]; listed && !p.refusal &&
			noStoreToken(declared[p.capability]) == delegatedToken {
			out = append(out, p.noStore())
		}
	}
	return out
}

// delegatedJoined names the capabilities delegatedNoStoreProbes joined.
func delegatedJoined() map[string]bool {
	out := map[string]bool{}
	for _, p := range delegatedNoStoreProbes() {
		out[p.capability] = true
	}
	return out
}

var matrixOnce = sync.OnceValue(func() map[string][]string {
	_, file, _, _ := runtime.Caller(0)
	matrix, err := capabilitycatalog.LoadMatrix(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "..", "specs"))
	if err != nil {
		panic(fmt.Sprintf("LoadMatrix: %v", err))
	}
	out := map[string][]string{}
	for _, c := range matrix.Capabilities {
		out[c.Capability] = c.AnsweringStores
	}
	return out
})

// matrixDeclarations is declaredStores for code with no *testing.T.
func matrixDeclarations() map[string][]string { return matrixOnce() }

// routerRequests returns the requests the production MCP router sends for one
// tool call, with the arguments decoded from JSON as the engine receives them.
func routerRequests(call scriptedCall) []innerRequest {
	raw, _ := json.Marshal(call.args)
	var args map[string]any
	_ = json.Unmarshal(raw, &args)
	sink := &innerSink{}
	ctx := context.WithValue(context.Background(), innerSinkKey{}, sink)
	_, _, _, _ = toolcatalog.RunReadOnlyTool(ctx, delegatedInner, call.tool, args, "", slog.New(slog.DiscardHandler))
	return sink.requests
}

// driveDelegated sends p's unscoped request in one wiring state and returns
// the response code and every inner request it dispatched.
func driveDelegated(p delegatedProbe, second bool) (int, []innerRequest) {
	mux := http.NewServeMux()
	p.build(&audit.Recorder{}, &audit.GraphRecorder{}, second).Mount(mux)
	sink := &innerSink{}
	ctx := context.WithValue(context.Background(), innerSinkKey{}, sink)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, askRoute, strings.NewReader(p.body))
	if p.accept != "" {
		req.Header.Set("Accept", p.accept)
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	sink.mu.Lock()
	defer sink.mu.Unlock()
	return response.Code, append([]innerRequest(nil), sink.requests...)
}

// delegatedProbeProblems is the delegated rule as a pure function over the
// probes and the registered route patterns, so the seeded pairs can plant
// each failure. Per probe and wiring state it reports a wrong status, an
// answer probe that dispatched nothing (status_fixed, not delegated) or
// missed a scripted call, a refusal that dispatched anything, an inner
// request no registered route serves, an inner request the production router
// does not build for any scripted call, and any recorded read in any no-read
// variant (the refusal is not in handlerProbes, so it is checked here).
func delegatedProbeProblems(probes []delegatedProbe, patterns []string) []string {
	mux := http.NewServeMux()
	for _, pattern := range patterns {
		mux.HandleFunc(pattern, func(http.ResponseWriter, *http.Request) {})
	}
	var problems []string
	for _, p := range probes {
		label := p.capability + " / " + p.variant
		want := map[string]bool{}
		for _, call := range p.calls {
			for _, r := range routerRequests(call) {
				want[r.String()] = true
			}
		}
		for _, second := range []bool{false, true} {
			code, inner := driveDelegated(p, second)
			if (p.status == 0 && (code < 200 || code > 299)) || (p.status != 0 && code != p.status) {
				problems = append(problems, fmt.Sprintf("%s answered %d (second wiring state %v), want status %d (0 is any 2xx)",
					label, code, second, p.status))
			}
			switch {
			case p.refusal && len(inner) > 0:
				problems = append(problems, fmt.Sprintf("%s is a refusal but dispatched %v", label, inner))
			case !p.refusal && len(inner) == 0:
				problems = append(problems, fmt.Sprintf("%s dispatched no inner request: a capability that answers "+
					"without dispatching reads nothing anywhere and is status_fixed, not delegated", label))
			}
			seen := map[string]bool{}
			for _, r := range inner {
				seen[r.String()] = true
				probe, _ := http.NewRequest(r.method, r.uri, strings.NewReader(r.body))
				if _, pattern := mux.Handler(probe); pattern == "" {
					problems = append(problems, fmt.Sprintf("%s dispatched %s, which no registered route serves", label, r))
				}
				if !want[r.String()] {
					problems = append(problems, fmt.Sprintf("%s dispatched %s, which the production MCP router does not "+
						"build for any scripted call", label, r))
				}
			}
			if !p.refusal {
				for _, r := range sortedKeys(want) {
					if !seen[r] {
						problems = append(problems, fmt.Sprintf("%s never dispatched scripted request %s", label, r))
					}
				}
			}
		}
		for _, v := range noReadVariants(p.noStore()) {
			if _, reads := handlerUsed(v); reads != 0 {
				problems = append(problems, fmt.Sprintf("%s / %s issued %d reads: a delegated handler reads no store "+
					"itself; declare the store or dispatch the read through a tool", v.capability, v.variant, reads))
			}
		}
	}
	sort.Strings(problems)
	return problems
}

// delegatedKindProblems reports a [delegated] capability driven by a plain
// no-store probe (which captures no inner dispatch) and a delegated probe
// joined under a capability that does not declare exactly [delegated].
func delegatedKindProblems(declared map[string][]string, noStore, joined map[string]bool) []string {
	var problems []string
	for _, capability := range sortedKeys(noStore) {
		isDelegated := noStoreToken(declared[capability]) == delegatedToken
		switch {
		case isDelegated && !joined[capability]:
			problems = append(problems, fmt.Sprintf("%s declares [delegated] but a plain no-store probe drives it: "+
				"probe it in delegatedProbeFamilies so its inner dispatches are captured", capability))
		case !isDelegated && joined[capability]:
			problems = append(problems, fmt.Sprintf("%s: a delegated probe drives it but it declares %v",
				capability, declared[capability]))
		}
	}
	return problems
}
