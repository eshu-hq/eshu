// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"context"
	"strings"
	"testing"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/graph"
)

func TestApplyLocalGraphBootstrapAppliesNeo4jSchema(t *testing.T) {
	originalApplySchema := localGraphApplySchema
	t.Cleanup(func() {
		localGraphApplySchema = originalApplySchema
	})

	var gotBackend graph.SchemaBackend
	var gotURI string
	var gotBackendEnv string
	var called bool
	localGraphApplySchema = func(ctx context.Context, getenv func(string) string, backend graph.SchemaBackend) error {
		called = true
		gotBackend = backend
		gotURI = getenv("ESHU_NEO4J_URI")
		gotBackendEnv = getenv("ESHU_GRAPH_BACKEND")
		if getenv("ESHU_NEO4J_DATABASE") != GraphDatabaseName {
			t.Fatalf("ESHU_NEO4J_DATABASE = %q, want %q", getenv("ESHU_NEO4J_DATABASE"), GraphDatabaseName)
		}
		return nil
	}

	err := applyLocalGraphBootstrap(
		context.Background(),
		RuntimeConfig{
			Profile:      querycontract.ProfileLocalAuthoritative,
			GraphBackend: querycontract.GraphBackendNeo4j,
		},
		&ManagedGraph{
			Backend:  querycontract.GraphBackendNeo4j,
			Address:  "127.0.0.1",
			BoltPort: 17687,
			Username: "neo4j",
			Password: "workspace-secret",
		},
	)
	if err != nil {
		t.Fatalf("applyLocalGraphBootstrap() error = %v, want nil", err)
	}
	if !called {
		t.Fatal("applyLocalGraphBootstrap() did not apply graph schema")
	}
	if gotBackend != graph.SchemaBackendNeo4j {
		t.Fatalf("schema backend = %q, want %q", gotBackend, graph.SchemaBackendNeo4j)
	}
	if gotURI != "bolt://127.0.0.1:17687" {
		t.Fatalf("ESHU_NEO4J_URI = %q, want bolt://127.0.0.1:17687", gotURI)
	}
	if gotBackendEnv != string(querycontract.GraphBackendNeo4j) {
		t.Fatalf("ESHU_GRAPH_BACKEND = %q, want %q", gotBackendEnv, querycontract.GraphBackendNeo4j)
	}
}

func TestApplyLocalGraphBootstrapRejectsBackendMismatch(t *testing.T) {
	err := applyLocalGraphBootstrap(
		context.Background(),
		RuntimeConfig{
			Profile:      querycontract.ProfileLocalAuthoritative,
			GraphBackend: querycontract.GraphBackendNeo4j,
		},
		&ManagedGraph{Backend: "other"},
	)
	if err == nil || !strings.Contains(err.Error(), "backend mismatch") {
		t.Fatalf("applyLocalGraphBootstrap() error = %v, want backend mismatch", err)
	}
}

func TestApplyLocalGraphBootstrapRejectsUnsupportedBackend(t *testing.T) {
	err := applyLocalGraphBootstrap(
		context.Background(),
		RuntimeConfig{
			Profile:      querycontract.ProfileLocalAuthoritative,
			GraphBackend: "nornicdb",
		},
		&ManagedGraph{Backend: "nornicdb"},
	)
	if err == nil || !strings.Contains(err.Error(), "only \"neo4j\" is supported") {
		t.Fatalf("applyLocalGraphBootstrap() error = %v, want neo4j-only error", err)
	}
}

func TestApplyLocalGraphBootstrapSkipsLightweightProfile(t *testing.T) {
	originalApplySchema := localGraphApplySchema
	t.Cleanup(func() {
		localGraphApplySchema = originalApplySchema
	})

	localGraphApplySchema = func(ctx context.Context, getenv func(string) string, backend graph.SchemaBackend) error {
		t.Fatal("localGraphApplySchema called for lightweight profile")
		return nil
	}

	err := applyLocalGraphBootstrap(
		context.Background(),
		RuntimeConfig{Profile: querycontract.ProfileLocalLightweight},
		nil,
	)
	if err != nil {
		t.Fatalf("applyLocalGraphBootstrap() error = %v, want nil", err)
	}
}
