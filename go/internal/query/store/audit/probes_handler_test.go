// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// handlerProbe drives one production HTTP handler through one route against a
// SQL recorder and a graph recorder, and reads back every statement and Cypher
// text the handler issued. The audit compares the union of both to the
// capability's declaration, so a handler that reads the graph, a content table,
// or a fact table its declaration omits fails.
type handlerProbe struct {
	capability string
	variant    string
	// run builds the handler, drives the route, and returns the handler it
	// served so TestHandlerProbesWireEveryProductionPort can check its ports.
	run func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter
}

// mounter is the route-registration method every probed handler has.
type mounter interface{ Mount(*http.ServeMux) }

// serve sends one request through h's routes, drops the response, and returns
// h: the audit reads what the handler asked the stores, not what it answered.
// An empty body sends a GET, a body a POST, the request carries any headers
// withProbeHeaders put in ctx, and it carries no auth context (an unscoped
// caller, as in the local profile) unless the probe runs under a scoped grant
// (probes_handler_scoped_test.go).
func serve(ctx context.Context, h mounter, target, body string) mounter {
	return serveAccept(ctx, h, target, body, "")
}

// serveAccept is serve with the request's Accept header set to accept when it
// is not empty, so a probe can drive a content-negotiated variant (the Ask
// route answers an event stream for text/event-stream).
func serveAccept(ctx context.Context, h mounter, target, body, accept string) mounter {
	mux := http.NewServeMux()
	h.Mount(mux)
	method := http.MethodGet
	if body != "" {
		method = http.MethodPost
	}
	if renamed, ok := ctx.Value(nameSelectorKey{}).(*bool); ok &&
		(strings.Contains(target, canonicalProbeRepo) || strings.Contains(body, canonicalProbeRepo)) {
		*renamed = true
		target = strings.ReplaceAll(target, canonicalProbeRepo, nameProbeRepo)
		body = strings.ReplaceAll(body, canonicalProbeRepo, nameProbeRepo)
	}
	req := httptest.NewRequestWithContext(requestContext(ctx), method, target, strings.NewReader(body))
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if headers, ok := ctx.Value(probeHeadersKey{}).(map[string]string); ok {
		for name, value := range headers {
			req.Header.Set(name, value)
		}
	}
	_, pattern := mux.Handler(req)
	if record, ok := ctx.Value(routeRecorderKey{}).(*[]string); ok {
		*record = append(*record, pattern)
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	if record, ok := ctx.Value(statusRecorderKey{}).(*[]routeStatus); ok {
		*record = append(*record, newRouteStatus(pattern, response))
	}
	return h
}

// statusRecorderKey carries a *[]routeStatus in a probe's context. serve
// appends the route pattern and response status of each request, so the
// status guard (probes_status_test.go) fails a probe that answers 500.
type statusRecorderKey struct{}

// routeStatus is one served request's route pattern and response status, the
// start of a 5xx body (the error an operator reads), and the state it ran in:
// the Found answer, and the graph answering rows.
type routeStatus struct {
	pattern    string
	code       int
	body       string
	found, hit bool
}

// newRouteStatus returns the status of one served response.
func newRouteStatus(pattern string, response *httptest.ResponseRecorder) routeStatus {
	out := routeStatus{pattern: pattern, code: response.Code}
	if response.Code >= http.StatusInternalServerError {
		body := strings.Join(strings.Fields(response.Body.String()), " ")
		out.body = body[:min(160, len(body))]
	}
	return out
}

// probeHeadersKey carries a map[string]string of request headers in a probe's
// context. serve sets each one on the request it sends, so a probe of a route
// that branches on a header (the Idempotency-Key of an admin mutation) drives
// that branch through serve, under every derived variant.
type probeHeadersKey struct{}

// withProbeHeaders returns ctx carrying headers for serve to send.
func withProbeHeaders(ctx context.Context, headers map[string]string) context.Context {
	return context.WithValue(ctx, probeHeadersKey{}, headers)
}

// routeRecorderKey carries a *[]string in a probe's context. serve appends the
// route pattern each request matched, so the route coverage guard
// (probes_route_coverage_test.go) reads which routes a probe drives from the
// mux itself rather than from a hand-kept list.
type routeRecorderKey struct{}

// handlerUsed classifies one handler probe's reads, in every state runProbe
// drives, into one used set.
func handlerUsed(p handlerProbe) (audit.Used, int) {
	run := runProbe(p)
	return run.used, run.reads
}

// TestHandlerProbedCapabilitiesReadOnlyDeclaredStores is the handler half of
// the honesty audit.
func TestHandlerProbedCapabilitiesReadOnlyDeclaredStores(t *testing.T) {
	declared := declaredStores(t)
	runs := registeredProbeRuns()
	for _, problem := range handlerProbeProblemsOf(declared, noStoreCapabilities(), probesOf(runs), usesOf(runs)) {
		t.Error(problem)
	}
	for _, problem := range noStoreAnswerProblems(noStoreProbes()) {
		t.Error(problem)
	}
	for _, problem := range noStoreBuilderProblems(noStoreProbes()) {
		t.Error(problem)
	}
	// The tool half: every request shape a covered capability's MCP tools send
	// is replayed through the wired handlers and audited against that
	// capability, so a route or shape no hand-written probe drives cannot read
	// an undeclared store (probes_tool_replay_test.go).
	covered, outOfScope := replayedCapabilities()
	for _, capability := range sortedKeys(outOfScope) {
		t.Logf("tool replay skips %s: %s", capability, outOfScope[capability])
	}
	for _, problem := range toolReplayProblems(declared, toolReplays(t, covered), toolReplayExemptions) {
		t.Error(problem)
	}
}

// handlerProbeFamilies lists every base handler probe family, one function per
// family, in the order handlerProbes runs them. A new family adds one line here
// and keeps its probes in its own probes_handler_*_test.go file; it never edits
// another family's function or the derivation in handlerProbes.
var handlerProbeFamilies = []func() []handlerProbe{
	registryHandlerProbes,
	codeHandlerProbes,
	platformHandlerProbes,
	readModelHandlerProbes,
	routeHandlerProbes,
	entityHandlerProbes,
	supplyChainHandlerProbes,
	reachabilityHandlerProbes,
	cicdHandlerProbes,
	secretsIAMHandlerProbes,
	iacManagementHandlerProbes,
	adminCatalogHandlerProbes,
	operatorHandlerProbes,
	governanceAdmissionHandlerProbes,
	codeFlowHandlerProbes,
	replatformingHandlerProbes,
	incidentFleetHandlerProbes,
	kubernetesLiveHandlerProbes,
	observabilityAssetsHandlerProbes,
	documentationEvidenceHandlerProbes,
	driftHandlerProbes,
	correlationEvidenceHandlerProbes,
	noStoreHandlerProbes,
	codeGraphHandlerProbes,
	l1GraphHandlerProbes,
	statusHandlerProbes,
	graphHandlerProbes,
	manifestDependencyHandlerProbes,
	factHandlerProbes,
	contextOverviewHandlerProbes, incidentHandlerProbes,
}

// handlerProbes lists every capability a handler probe drives. A capability
// absent here and from probes() must appear in testdata/probe-waivers.txt. It
// returns a copy of the set buildHandlerProbes derives, built once per test
// binary (registeredProbeSet).
func handlerProbes() []handlerProbe {
	return slices.Clone(registeredProbeSet())
}

// declaredHandlerProbes collects the base handler probes across every family
// plus hitProbes without executing probes to derive runtime variants, so
// inventory checks inspecting capability coverage stay socket-free.
func declaredHandlerProbes() []handlerProbe {
	var out []handlerProbe
	for _, family := range handlerProbeFamilies {
		out = append(out, family()...)
	}
	return append(out, hitProbes()...)
}

// buildHandlerProbes runs every family in handlerProbeFamilies, then derives
// the name-selector and graph-hit variants of those base probes, adds the
// hit-row probes, and derives a scoped-grant variant of everything.
func buildHandlerProbes() []handlerProbe {
	var out []handlerProbe
	for _, family := range handlerProbeFamilies {
		out = append(out, family()...)
	}
	out = append(out, nameSelectorProbes(out)...)
	out = append(out, graphHitProbes(out)...)
	out = append(out, hitProbes()...)
	return append(out, scopedGrantProbes(out)...)
}
