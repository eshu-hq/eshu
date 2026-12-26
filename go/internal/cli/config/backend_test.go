// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"strings"
	"testing"
)

func TestConfigureDatabaseBackendPersistsNeo4jSelection(t *testing.T) {
	t.Setenv(homeEnvVar, t.TempDir())

	got, err := ConfigureDatabaseBackend("neo4j")
	if err != nil {
		t.Fatalf("ConfigureDatabaseBackend() error = %v, want nil", err)
	}
	if got != "neo4j" {
		t.Fatalf("ConfigureDatabaseBackend() = %q, want neo4j", got)
	}

	if got := ResolveValue("ESHU_GRAPH_BACKEND", ""); got != "neo4j" {
		t.Fatalf("ESHU_GRAPH_BACKEND = %q, want neo4j", got)
	}
	if got := ResolveValue("DEFAULT_DATABASE", ""); got != "neo4j" {
		t.Fatalf("DEFAULT_DATABASE = %q, want neo4j", got)
	}
	if got := ResolveValue("ESHU_NEO4J_DATABASE", ""); got != "neo4j" {
		t.Fatalf("ESHU_NEO4J_DATABASE = %q, want neo4j", got)
	}
}

func TestConfigureDatabaseBackendNormalizesNeo4jInput(t *testing.T) {
	for _, raw := range []string{"neo4j", "  Neo4j  ", "NEO4J"} {
		t.Run(strings.TrimSpace(raw), func(t *testing.T) {
			t.Setenv(homeEnvVar, t.TempDir())

			got, err := ConfigureDatabaseBackend(raw)
			if err != nil {
				t.Fatalf("ConfigureDatabaseBackend(%q) error = %v, want nil", raw, err)
			}
			if got != "neo4j" {
				t.Fatalf("ConfigureDatabaseBackend(%q) = %q, want neo4j", raw, got)
			}
			if v := ResolveValue("ESHU_GRAPH_BACKEND", ""); v != "neo4j" {
				t.Fatalf("ESHU_GRAPH_BACKEND = %q, want neo4j", v)
			}
		})
	}
}

func TestConfigureDatabaseBackendRejectsUnsupportedBackends(t *testing.T) {
	cases := []struct {
		raw      string
		wantNorm string
	}{
		{raw: "nornicdb", wantNorm: "nornicdb"},
		{raw: "nornic", wantNorm: "nornic"},
		{raw: "  NornicDB  ", wantNorm: "nornicdb"},
		{raw: "NORNIC", wantNorm: "nornic"},
		{raw: "Postgres", wantNorm: "postgres"},
	}

	for _, tc := range cases {
		t.Run(strings.TrimSpace(tc.raw), func(t *testing.T) {
			t.Setenv(homeEnvVar, t.TempDir())

			got, err := ConfigureDatabaseBackend(tc.raw)
			if err == nil {
				t.Fatalf("ConfigureDatabaseBackend(%q) = %q, want an error", tc.raw, got)
			}
			if got != "" {
				t.Errorf("backend = %q, want empty on error", got)
			}
			for _, want := range []string{tc.wantNorm, "neo4j is the only supported graph backend"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not mention %q", err, want)
				}
			}
			// A rejected backend must fail closed without writing anything.
			if len(Load()) != 0 {
				t.Errorf("Load() = %v, want no keys written for a rejected backend", Load())
			}
		})
	}
}
