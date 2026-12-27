// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"strings"
	"testing"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
)

func TestResolveLocalHostRuntimeConfig(t *testing.T) {
	t.Run("defaults to lightweight profile", func(t *testing.T) {
		got, err := resolveLocalHostRuntimeConfig(func(string) string { return "" })
		if err != nil {
			t.Fatalf("resolveLocalHostRuntimeConfig() error = %v, want nil", err)
		}
		if got.Profile != querycontract.ProfileLocalLightweight {
			t.Fatalf("Profile = %q, want %q", got.Profile, querycontract.ProfileLocalLightweight)
		}
		if got.GraphBackend != "" {
			t.Fatalf("GraphBackend = %q, want empty", got.GraphBackend)
		}
	})

	t.Run("authoritative defaults to neo4j", func(t *testing.T) {
		got, err := resolveLocalHostRuntimeConfig(func(key string) string {
			if key == "ESHU_QUERY_PROFILE" {
				return string(querycontract.ProfileLocalAuthoritative)
			}
			return ""
		})
		if err != nil {
			t.Fatalf("resolveLocalHostRuntimeConfig() error = %v, want nil", err)
		}
		if got.Profile != querycontract.ProfileLocalAuthoritative {
			t.Fatalf("Profile = %q, want %q", got.Profile, querycontract.ProfileLocalAuthoritative)
		}
		if got.GraphBackend != querycontract.GraphBackendNeo4j {
			t.Fatalf("GraphBackend = %q, want %q", got.GraphBackend, querycontract.GraphBackendNeo4j)
		}
	})

	t.Run("authoritative rejects nornicdb backend", func(t *testing.T) {
		_, err := resolveLocalHostRuntimeConfig(func(key string) string {
			switch key {
			case "ESHU_QUERY_PROFILE":
				return string(querycontract.ProfileLocalAuthoritative)
			case "ESHU_GRAPH_BACKEND":
				return "nornicdb"
			default:
				return ""
			}
		})
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "neo4j") {
			t.Fatalf("resolveLocalHostRuntimeConfig() error = %v, want neo4j-only error", err)
		}
	})

	t.Run("rejects unsupported profiles", func(t *testing.T) {
		_, err := resolveLocalHostRuntimeConfig(func(key string) string {
			if key == "ESHU_QUERY_PROFILE" {
				return string(querycontract.ProfileProduction)
			}
			return ""
		})
		if err == nil || !strings.Contains(err.Error(), "local Eshu service supports only") {
			t.Fatalf("resolveLocalHostRuntimeConfig() error = %v, want unsupported profile error", err)
		}
	})

	t.Run("rejects graph backend override in lightweight mode", func(t *testing.T) {
		_, err := resolveLocalHostRuntimeConfig(func(key string) string {
			if key == "ESHU_GRAPH_BACKEND" {
				return string(querycontract.GraphBackendNeo4j)
			}
			return ""
		})
		if err == nil || !strings.Contains(err.Error(), "ESHU_GRAPH_BACKEND") {
			t.Fatalf("resolveLocalHostRuntimeConfig() error = %v, want graph-backend override error", err)
		}
	})
}

// TestDefaultProfileForMode pins the top-of-funnel default: an MCP stdio owner
// boots the authoritative profile so graph-backed questions like "who calls
// this function" are answerable on a fresh install, while the watch owner used
// by the lightweight indexer stays Postgres-only.
func TestDefaultProfileForMode(t *testing.T) {
	if got := defaultProfileForMode(ModeMCPStdio); got != querycontract.ProfileLocalAuthoritative {
		t.Fatalf("defaultProfileForMode(mcp_stdio) = %q, want %q", got, querycontract.ProfileLocalAuthoritative)
	}
	if got := defaultProfileForMode(ModeWatch); got != querycontract.ProfileLocalLightweight {
		t.Fatalf("defaultProfileForMode(watch) = %q, want %q", got, querycontract.ProfileLocalLightweight)
	}
}

// TestRequestedAttachRuntimeConfig pins the mcp-stdio attach contract: an empty
// environment is not an explicit request (any owner attaches), while a
// graph-backend-only signal resolves to authoritative rather than erroring as an
// invalid lightweight combination, so it matches a running authoritative owner.
func TestRequestedAttachRuntimeConfig(t *testing.T) {
	t.Run("empty environment is not explicit", func(t *testing.T) {
		_, explicit, err := requestedAttachRuntimeConfig(func(string) string { return "" })
		if err != nil {
			t.Fatalf("requestedAttachRuntimeConfig() error = %v, want nil", err)
		}
		if explicit {
			t.Fatalf("explicit = true, want false for empty environment")
		}
	})

	t.Run("graph backend only resolves authoritative", func(t *testing.T) {
		got, explicit, err := requestedAttachRuntimeConfig(func(key string) string {
			if key == "ESHU_GRAPH_BACKEND" {
				return string(querycontract.GraphBackendNeo4j)
			}
			return ""
		})
		if err != nil {
			t.Fatalf("requestedAttachRuntimeConfig() error = %v, want nil", err)
		}
		if !explicit {
			t.Fatalf("explicit = false, want true when ESHU_GRAPH_BACKEND is set")
		}
		if got.Profile != querycontract.ProfileLocalAuthoritative {
			t.Fatalf("Profile = %q, want %q", got.Profile, querycontract.ProfileLocalAuthoritative)
		}
		if got.GraphBackend != querycontract.GraphBackendNeo4j {
			t.Fatalf("GraphBackend = %q, want %q", got.GraphBackend, querycontract.GraphBackendNeo4j)
		}
	})
}

func TestResolveLocalHostRuntimeConfigWithDefault(t *testing.T) {
	t.Run("authoritative default selects neo4j when env unset", func(t *testing.T) {
		got, err := resolveLocalHostRuntimeConfigWithDefault(func(string) string { return "" }, querycontract.ProfileLocalAuthoritative)
		if err != nil {
			t.Fatalf("resolveLocalHostRuntimeConfigWithDefault() error = %v, want nil", err)
		}
		if got.Profile != querycontract.ProfileLocalAuthoritative {
			t.Fatalf("Profile = %q, want %q", got.Profile, querycontract.ProfileLocalAuthoritative)
		}
		if got.GraphBackend != querycontract.GraphBackendNeo4j {
			t.Fatalf("GraphBackend = %q, want %q", got.GraphBackend, querycontract.GraphBackendNeo4j)
		}
	})

	t.Run("explicit lightweight env overrides authoritative default", func(t *testing.T) {
		got, err := resolveLocalHostRuntimeConfigWithDefault(func(key string) string {
			if key == "ESHU_QUERY_PROFILE" {
				return string(querycontract.ProfileLocalLightweight)
			}
			return ""
		}, querycontract.ProfileLocalAuthoritative)
		if err != nil {
			t.Fatalf("resolveLocalHostRuntimeConfigWithDefault() error = %v, want nil", err)
		}
		if got.Profile != querycontract.ProfileLocalLightweight {
			t.Fatalf("Profile = %q, want %q", got.Profile, querycontract.ProfileLocalLightweight)
		}
		if got.GraphBackend != "" {
			t.Fatalf("GraphBackend = %q, want empty", got.GraphBackend)
		}
	})
}
