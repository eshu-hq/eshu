// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// replayState is one wiring state of a replayed request: the graph empty or
// answering hitRow, the code profile and winners gate (profile), the Found
// answer, and the supply chain ready state (a fresh winners watermark).
type replayState struct {
	hit, found, ready bool
	profile           querycontract.QueryProfile
}

// replayToolRequest sends one captured request through the wired handler that
// mounts its route, once per replay state, and returns what it read. A state
// whose run scanned a default-false noFrom answer runs again in the Found
// state. The gate-on state runs once more with a fresh winners watermark when
// it recorded the watermark statement, so the reads behind supply chain
// readiness are replayed.
func replayToolRequest(capability, tool string, req capturedToolRequest) toolReplay {
	out := toolReplay{capability: capability, tool: tool, method: req.method, target: req.target, body: string(req.body)}
	var parts []audit.Used
	for _, grant := range replayAuthStates() {
		ctx := context.Background()
		if grant != nil {
			ctx = auth.ContextWithAuthContext(ctx, *grant)
		}
		for _, hit := range []bool{false, true} {
			for _, profile := range []querycontract.QueryProfile{"", querycontract.ProfileLocalAuthoritative} {
				pending := []replayState{{hit: hit, profile: profile}}
				readyQueued := false
				for len(pending) > 0 {
					state := pending[0]
					pending = pending[1:]
					sql := replayOnce(ctx, req, state, &out, &parts)
					if !state.found && sql.DefaultFalse() > 0 {
						found := state
						found.found = true
						pending = append(pending, found)
					}
					if profile != "" && !state.ready && !readyQueued && recordedWatermark(sql) {
						readyQueued = true
						pending = append(pending, replayState{hit: hit, profile: profile, ready: true})
					}
				}
			}
		}
	}
	out.used = audit.Union(parts...)
	return out
}

// replayOnce sends req through the first replay builder that serves it, on
// fresh recorders in state, adds what it read to out and parts, and returns
// the SQL recorder.
func replayOnce(ctx context.Context, req capturedToolRequest, state replayState, out *toolReplay, parts *[]audit.Used) *audit.Recorder {
	out.states = append(out.states, state)
	sql, graph := &audit.Recorder{Found: state.found}, &audit.GraphRecorder{}
	if state.hit {
		graph.Rows = func(string) []map[string]any { return []map[string]any{hitRow()} }
	}
	if state.ready {
		sql.Rows = freshWatermark
	}
	for _, h := range replayBuilders(sql, graph, state.profile) {
		mux := http.NewServeMux()
		h.Mount(mux)
		httpReq := httptest.NewRequestWithContext(ctx, req.method, req.target, bytes.NewReader(req.body))
		if _, pattern := mux.Handler(httpReq); pattern == "" {
			continue
		}
		out.served = true
		_, out.pattern = mux.Handler(httpReq)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httpReq)
		status := newRouteStatus(out.pattern, response)
		status.found, status.hit = state.found, state.hit
		out.statuses = append(out.statuses, status)
		break
	}
	for _, answer := range sql.Answers() {
		if oneRowGuarded(answer) {
			out.answers = append(out.answers, answer)
		}
	}
	out.reads += len(sql.Statements()) + len(graph.Reads())
	*parts = append(*parts, classifyStatements(sql.Statements()...), audit.ClassifyGraph(graph.Reads()...))
	return sql
}
