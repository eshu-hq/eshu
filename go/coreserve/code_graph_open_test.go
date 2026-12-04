// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// codeGraphEnv builds the injected env the handle reads: no process env,
// so the tests stay hermetic.
func codeGraphEnv(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

// TestOpenCodeGraphBadEnvFailsWithoutDial proves a bad env is an Open
// error that leaves nothing behind, through the exported surface only: an
// external consumer such as eshu-api cannot import the internal runtime
// to build this handle itself.
func TestOpenCodeGraphBadEnvFailsWithoutDial(t *testing.T) {
	t.Parallel()
	handle, err := coreserve.OpenCodeGraph(context.Background(), codeGraphEnv(nil), slog.Default(), nil)
	if err == nil {
		t.Fatal("OpenCodeGraph(empty env) = nil error; want a config error")
	}
	if handle != nil {
		t.Fatalf("OpenCodeGraph(empty env) = %#v; want no handle", handle)
	}
}

// TestOpenCodeGraphLazyDeadPort proves Open dials nothing through the
// exported surface only: a refused loopback port still opens, and the
// handle reports the upstream env (backend-driven defaults included).
func TestOpenCodeGraphLazyDeadPort(t *testing.T) {
	t.Parallel()
	vars := map[string]string{
		"ESHU_NEO4J_URI":      "bolt://127.0.0.1:1",
		"ESHU_NEO4J_USERNAME": "neo4j",
		"ESHU_NEO4J_PASSWORD": "x",
	}
	handle, err := coreserve.OpenCodeGraph(context.Background(), codeGraphEnv(vars), slog.Default(), nil)
	if err != nil {
		t.Fatalf("OpenCodeGraph(dead port) = %v; want a lazy handle", err)
	}
	t.Cleanup(func() { _ = handle.Close(context.Background()) })
	if reader := handle.Reader(); reader == nil {
		t.Fatal("lazy handle Reader() = nil; want a reader")
	}
	if got := string(handle.Backend()); got != "nornicdb" {
		t.Errorf("Backend() = %q; want the upstream nornicdb default", got)
	}
	if got := handle.MaxConns(); got != 100 {
		t.Errorf("MaxConns() = %d; want the upstream default 100", got)
	}
}

// TestOpenCodeGraphBackendFollowsEnv proves the exported Backend and
// MaxConns follow ESHU_GRAPH_BACKEND and
// ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE with zero driver imports: the
// consumer test binary links no Neo4j driver package.
func TestOpenCodeGraphBackendFollowsEnv(t *testing.T) {
	t.Parallel()
	vars := map[string]string{
		"ESHU_NEO4J_URI":                      "bolt://127.0.0.1:1",
		"ESHU_NEO4J_USERNAME":                 "neo4j",
		"ESHU_NEO4J_PASSWORD":                 "x",
		"ESHU_GRAPH_BACKEND":                  "neo4j",
		"ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE": "7",
	}
	handle, err := coreserve.OpenCodeGraph(context.Background(), codeGraphEnv(vars), slog.Default(), nil)
	if err != nil {
		t.Fatalf("OpenCodeGraph: %v", err)
	}
	t.Cleanup(func() { _ = handle.Close(context.Background()) })
	if handle.Backend() != coreserve.GraphBackendNeo4j {
		t.Errorf("Backend() = %q; want the exported neo4j backend", string(handle.Backend()))
	}
	if got := handle.MaxConns(); got != 7 {
		t.Errorf("MaxConns() = %d; want 7", got)
	}
	if coreserve.GraphBackendNeo4j != "neo4j" || coreserve.GraphBackendNornicDB != "nornicdb" {
		t.Errorf("backend consts = %q, %q; want neo4j, nornicdb",
			string(coreserve.GraphBackendNeo4j), string(coreserve.GraphBackendNornicDB))
	}
}

// TestCodeGraphNilReaderIsLiteralNil pins the nil *CodeGraph an unconfigured
// host passes, through the exported surface only: every method is safe and
// Reader is a literal nil interface. A zero coreserve.CodeGraph{} is not the
// same thing: TestCodeGraphZeroValueReaderPanics pins that. Neither test
// promises anything about how a mounted route treats a nil reader.
func TestCodeGraphNilReaderIsLiteralNil(t *testing.T) {
	t.Parallel()
	var handle *coreserve.CodeGraph
	if reader := handle.Reader(); reader != nil {
		t.Fatalf("nil handle Reader() = %#v; want a literal nil interface", reader)
	}
	if err := handle.Close(context.Background()); err != nil {
		t.Fatalf("nil handle Close() = %v; want nil", err)
	}
	if got := handle.MaxConns(); got != 0 {
		t.Fatalf("nil handle MaxConns() = %d; want 0", got)
	}
	if got := handle.Backend(); got != "" {
		t.Errorf("nil handle Backend() = %q; want empty", got)
	}
	if err := handle.Verify(context.Background()); err == nil {
		t.Error("nil handle Verify() = nil; want an error")
	}
}

// TestCodeGraphZeroValueReaderPanics pins the documented hazard of a zero
// coreserve.CodeGraph{}: Reader panics. A parent re-pin that changes this
// fails here, so the package documentation is revisited with it.
func TestCodeGraphZeroValueReaderPanics(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Error("zero CodeGraph{}.Reader() did not panic; update the documented hazard")
		}
	}()
	var handle coreserve.CodeGraph
	handle.Reader()
}

// TestOpenCodeGraphReaderServesCypherFailure proves the Reader OpenCodeGraph
// hands out is the store the cypher mount serves: threading it answers
// core's 503 graph-unavailable verdict (not the unmounted 404) when the
// dead port refuses the read. The fake-free refused dial keeps the test
// hermetic.
func TestOpenCodeGraphReaderServesCypherFailure(t *testing.T) {
	t.Parallel()
	vars := map[string]string{
		"ESHU_NEO4J_URI":      "bolt://127.0.0.1:1",
		"ESHU_NEO4J_USERNAME": "neo4j",
		"ESHU_NEO4J_PASSWORD": "x",
	}
	handle, err := coreserve.OpenCodeGraph(context.Background(), codeGraphEnv(vars), slog.Default(), nil)
	if err != nil {
		t.Fatalf("OpenCodeGraph: %v", err)
	}
	t.Cleanup(func() { _ = handle.Close(context.Background()) })
	mux := http.NewServeMux()
	deps := coreserve.CodeCypherDeps{Neo4j: handle.Reader()}
	if err := coreserve.MountCodeCypher(mux, deps); err != nil {
		t.Fatalf("mount: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v0/code/cypher", strings.NewReader(`{"cypher_query":"RETURN 1 AS one"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("broken-graph status = %d; want 503; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "graph temporarily unavailable") {
		t.Errorf("broken-graph body = %s; want the fixed %q", rec.Body.String(), "graph temporarily unavailable")
	}
}
