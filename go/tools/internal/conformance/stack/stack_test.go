// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package stack

import (
	"context"
	"strings"
	"testing"
)

func TestAllocateDistinctPorts(t *testing.T) {
	ports, err := allocateDistinctPorts(3)
	if err != nil {
		t.Fatalf("allocateDistinctPorts: %v", err)
	}
	if len(ports) != 3 {
		t.Fatalf("len(ports) = %d, want 3", len(ports))
	}
	seen := map[int]bool{}
	for _, p := range ports {
		if p <= 0 || p > 65535 {
			t.Fatalf("invalid port %d", p)
		}
		if seen[p] {
			t.Fatalf("duplicate port allocated: %v", ports)
		}
		seen[p] = true
	}
}

func TestSanitizeLabel(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "cell"},
		{"Worker_Kill/1", "worker-kill-1"},
		{"  N=4  ", "n-4"},
		{"this-label-is-much-longer-than-twenty-four-chars", "this-label-is-much-longe"},
	}
	for _, tc := range cases {
		if got := sanitizeLabel(tc.in); got != tc.want {
			t.Errorf("sanitizeLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStartExternalRequiresEndpoints(t *testing.T) {
	_, err := Start(context.Background(), Config{NoDocker: true})
	if err == nil {
		t.Fatal("Start(NoDocker) with empty DSN succeeded, want error")
	}
	_, err = Start(context.Background(), Config{NoDocker: true, PostgresDSN: "postgres://localhost/db"})
	if err == nil {
		t.Fatal("Start(NoDocker) with empty Neo4j URI succeeded, want error")
	}
}

func TestStackEnvPinsEndpointsAndExtraOverrides(t *testing.T) {
	s := &Stack{
		PostgresDSN:   "postgresql://eshu:pw@127.0.0.1:54321/eshu",
		Neo4jURI:      "bolt://127.0.0.1:54322",
		Neo4jUser:     "neo4j",
		Neo4jPassword: "secret",
		Neo4jDatabase: "neo4j",
	}
	env := s.Env("ESHU_REDUCER_WORKERS=4")
	got := map[string]string{}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			got[k] = v
		}
	}
	if got["ESHU_GRAPH_BACKEND"] != "neo4j" {
		t.Fatalf("ESHU_GRAPH_BACKEND = %q, want neo4j", got["ESHU_GRAPH_BACKEND"])
	}
	if got["ESHU_POSTGRES_DSN"] != s.PostgresDSN || got["ESHU_FACT_STORE_DSN"] != s.PostgresDSN {
		t.Fatalf("postgres DSNs not pinned: %q / %q", got["ESHU_POSTGRES_DSN"], got["ESHU_FACT_STORE_DSN"])
	}
	if got["NEO4J_URI"] != s.Neo4jURI || got["ESHU_NEO4J_URI"] != s.Neo4jURI {
		t.Fatalf("neo4j URIs not pinned: %q / %q", got["NEO4J_URI"], got["ESHU_NEO4J_URI"])
	}
	if got["ESHU_REDUCER_WORKERS"] != "4" {
		t.Fatalf("extra override missing: ESHU_REDUCER_WORKERS=%q", got["ESHU_REDUCER_WORKERS"])
	}
}

func TestUnifiedDiffShowsDifferences(t *testing.T) {
	a := []byte("line1\nnode-a\nline3\n")
	b := []byte("line1\nnode-b\nline3\n")
	diff := UnifiedDiff("N=1", a, "N=4", b, 50)
	if !strings.Contains(diff, "--- N=1") || !strings.Contains(diff, "+++ N=4") {
		t.Fatalf("missing diff headers:\n%s", diff)
	}
	if !strings.Contains(diff, "-node-a") || !strings.Contains(diff, "+node-b") {
		t.Fatalf("missing changed lines:\n%s", diff)
	}
}

func TestFindRepoRoot(t *testing.T) {
	root, err := FindRepoRoot("")
	if err != nil {
		t.Fatalf("FindRepoRoot: %v", err)
	}
	if root == "" {
		t.Fatal("FindRepoRoot returned empty path")
	}
}
