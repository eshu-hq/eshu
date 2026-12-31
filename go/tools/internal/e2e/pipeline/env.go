// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/eshu-hq/eshu/go/tools/internal/e2e/stack"
)

const (
	// DefaultAPIKey is the local-only shared bearer key used between eshu-api,
	// eshu-mcp, eshu-cli, and the E2E HTTP evaluator.
	// #nosec G101 -- disposable local E2E bearer key for ephemeral test stack, never a production secret.
	DefaultAPIKey = "eshu-e2e-local-api-key"

	// devOnlyAuthEncKey is a fixed, publicly known all-zero placeholder key so
	// eshu-api startup passes fail-closed bootstrap sealing checks in local runs.
	devOnlyAuthEncKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
)

// EnvOptions supplies the runtime parameters needed to build the shared
// environment for bootstrap-index, ingester, reducer, eshu-api, and eshu-mcp.
type EnvOptions struct {
	Endpoints       stack.Endpoints
	APIReadDSN      string
	WorkDir         string
	StagedRepoDir   string
	GitCollectorBin string
	APIKey          string
	QueryProfile    string
}

// BuildRuntimeEnv returns the deterministic key/value environment map shared
// across core and satellite E2E runtime processes.
func BuildRuntimeEnv(opts EnvOptions) map[string]string {
	apiKey := opts.APIKey
	if apiKey == "" {
		apiKey = DefaultAPIKey
	}
	queryProfile := opts.QueryProfile
	if queryProfile == "" {
		queryProfile = "production"
	}
	database := opts.Endpoints.Neo4jDatabase
	if database == "" {
		database = stack.DefaultNeo4jDatabase
	}
	apiReadDSN := opts.APIReadDSN
	if apiReadDSN == "" {
		apiReadDSN = opts.Endpoints.PostgresDSN
	}

	homeDir := filepath.Join(opts.WorkDir, "home")
	reposDir := filepath.Join(opts.WorkDir, "repos")

	return map[string]string{
		"ESHU_GRAPH_BACKEND":                         "neo4j",
		"NEO4J_URI":                                  opts.Endpoints.Neo4jURI,
		"NEO4J_USERNAME":                             opts.Endpoints.Neo4jUser,
		"NEO4J_PASSWORD":                             opts.Endpoints.Neo4jPassword,
		"NEO4J_DATABASE":                             database,
		"ESHU_NEO4J_URI":                             opts.Endpoints.Neo4jURI,
		"ESHU_NEO4J_USERNAME":                        opts.Endpoints.Neo4jUser,
		"ESHU_NEO4J_PASSWORD":                        opts.Endpoints.Neo4jPassword,
		"ESHU_NEO4J_DATABASE":                        database,
		"DEFAULT_DATABASE":                           database,
		"ESHU_API_GRAPH_READ_URI":                    opts.Endpoints.Neo4jURI,
		"ESHU_API_GRAPH_READ_USERNAME":               opts.Endpoints.Neo4jUser,
		"ESHU_API_GRAPH_READ_PASSWORD":               opts.Endpoints.Neo4jPassword,
		"ESHU_API_GRAPH_READ_DATABASE":               database,
		"ESHU_POSTGRES_DSN":                          opts.Endpoints.PostgresDSN,
		"ESHU_CONTENT_STORE_DSN":                     opts.Endpoints.PostgresDSN,
		"ESHU_API_READ_DSN":                          apiReadDSN,
		"ESHU_HOME":                                  homeDir,
		"ESHU_REPOS_DIR":                             reposDir,
		"ESHU_REPO_SOURCE_MODE":                      "filesystem",
		"ESHU_FILESYSTEM_DIRECT":                     "false",
		"ESHU_FILESYSTEM_ROOT":                       opts.StagedRepoDir,
		"ESHU_GIT_AUTH_METHOD":                       "none",
		"ESHU_GITHUB_ORG":                            "acme",
		"ESHU_REPOSITORY_RULES_JSON":                 "[]",
		"ESHU_QUERY_PROFILE":                         queryProfile,
		"ESHU_EMIT_DATAFLOW":                         "true",
		"ESHU_API_KEY":                               apiKey,
		"ESHU_AUTH_SECRET_ENC_KEY":                   devOnlyAuthEncKey,
		"ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ":      "true",
		"ESHU_SSM_HOST_MAX_CAPTURE_AGE":              "2h",
		"ESHU_SSM_HOST_MAX_CROSS_TYPE_SKEW":          "30m",
		"ESHU_SSM_HOST_MAX_PLATFORM_OBSERVATION_AGE": "1h",
		"ESHU_LISTEN_ADDR":                           "127.0.0.1:0",
		"ESHU_METRICS_ADDR":                          "127.0.0.1:0",
		"ESHU_COLLECTOR_GIT_SATELLITE_BINARY":        opts.GitCollectorBin,
		"GIT_TRACE2_EVENT":                           "0",
		"GIT_TRACE2_PERF":                            "0",
	}
}

// MergeProcessEnv overlays overrides onto the current process environment and
// removes conflicting keys such as ESHU_PPROF_ADDR.
func MergeProcessEnv(overrides map[string]string, extra map[string]string) []string {
	merged := make(map[string]string, len(overrides)+len(extra))
	for k, v := range overrides {
		merged[k] = v
	}
	for k, v := range extra {
		merged[k] = v
	}

	dropKeys := make([]string, 0, len(merged)+2)
	dropKeys = append(dropKeys, "ESHU_PPROF_ADDR", "ESHU_API_ADDR")
	for k := range merged {
		dropKeys = append(dropKeys, k)
	}
	env := stripEnvKeys(os.Environ(), dropKeys...)

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, fmt.Sprintf("%s=%s", k, merged[k]))
	}
	return env
}
