// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/codequery"
)

// TestCodeGraphOpenLiveServesCypherMount is the v0.8.0 live proof: a code
// mount (POST /api/v0/code/cypher) served over query.OpenCodeGraph's
// Reader against a throwaway Neo4j. It writes nothing: the RETURN probe
// only reads, and the throwaway database is discarded with its container.
//
//	Run: ESHU_OCI_PROVE_LIVE=1 ESHU_GRAPH_BACKEND=neo4j \
//		ESHU_NEO4J_URI=bolt://127.0.0.1:17687 \
//		ESHU_NEO4J_USERNAME=neo4j ESHU_NEO4J_PASSWORD=<password> \
//		go test ./internal/query/codequery -run TestCodeGraphOpenLiveServesCypherMount -count=1 -v
func TestCodeGraphOpenLiveServesCypherMount(t *testing.T) {
	if strings.TrimSpace(os.Getenv("ESHU_OCI_PROVE_LIVE")) == "" {
		t.Skip("set ESHU_OCI_PROVE_LIVE=1 to run the code-graph live proof")
	}
	for _, key := range []string{"ESHU_NEO4J_URI", "ESHU_NEO4J_USERNAME", "ESHU_NEO4J_PASSWORD"} {
		if strings.TrimSpace(os.Getenv(key)) == "" {
			t.Fatalf("%s is required (a throwaway Neo4j with a disposable password)", key)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	handle, err := query.OpenCodeGraph(ctx, os.Getenv, logger, nil)
	if err != nil {
		t.Fatalf("OpenCodeGraph(live env): %v", err)
	}
	defer func() { _ = handle.Close(context.Background()) }()
	if err := handle.Verify(ctx); err != nil {
		t.Fatalf("Verify(live Neo4j): %v", err)
	}
	reader := handle.Reader()
	if reader == nil {
		t.Fatal("live handle Reader() = nil; want a reader")
	}
	rows, err := reader.Run(ctx, "RETURN 1 AS one", nil)
	if err != nil {
		t.Fatalf("RETURN probe: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("RETURN probe rows = %v; want one row", rows)
	}
	mux := http.NewServeMux()
	if err := codequery.MountCodeCypher(mux, codequery.CodeCypherDeps{Neo4j: reader}); err != nil {
		t.Fatalf("mount cypher: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v0/code/cypher", strings.NewReader(`{"cypher_query":"RETURN 1 AS one"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cypher over OpenCodeGraph Reader() status = %d; want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"one"`) {
		t.Fatalf("cypher body = %s; want the RETURN probe column", rec.Body.String())
	}
}
