// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/cli/procexec"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// ChildEnv builds the environment a supervised child service runs with: the
// workspace Postgres DSN, the owner profile and graph backend, the managed
// graph connection settings, then the caller's overrides, layered over the
// parent environment in that order.
func ChildEnv(dsn string, runtimeConfig RuntimeConfig, graph *ManagedGraph, overrides map[string]string) []string {
	values := map[string]string{
		"ESHU_POSTGRES_DSN":      dsn,
		"ESHU_FACT_STORE_DSN":    dsn,
		"ESHU_CONTENT_STORE_DSN": dsn,
		"ESHU_LISTEN_ADDR":       "127.0.0.1:0",
		"ESHU_METRICS_ADDR":      "127.0.0.1:0",
		"ESHU_QUERY_PROFILE":     string(runtimeConfig.Profile),
		"ESHU_DISABLE_NEO4J":     "",
	}
	if runtimeConfig.Profile == querycontract.ProfileLocalLightweight {
		values["ESHU_DISABLE_NEO4J"] = "true"
	}
	if runtimeConfig.GraphBackend != "" {
		values["ESHU_GRAPH_BACKEND"] = string(runtimeConfig.GraphBackend)
	}
	for key, value := range graphEnvOverrides(graph) {
		values[key] = value
	}
	for key, value := range overrides {
		values[key] = value
	}
	return procexec.MergeEnvironment(procexec.Environ(), values)
}

func localHostIngesterOverrides(
	layout eshulocal.Layout,
	mode HostMode,
	runtimeConfig RuntimeConfig,
	getenv func(string) string,
) map[string]string {
	overrides := map[string]string{
		"ESHU_WATCH_PATH":        layout.WorkspaceRoot,
		"ESHU_REPO_SOURCE_MODE":  "filesystem",
		"ESHU_FILESYSTEM_ROOT":   layout.WorkspaceRoot,
		"ESHU_FILESYSTEM_DIRECT": "true",
		"ESHU_REPOS_DIR":         filepath.Join(layout.CacheDir, "repos"),
	}
	if runtimeConfig.GraphBackend != "" {
		overrides["ESHU_GRAPH_BACKEND"] = string(runtimeConfig.GraphBackend)
	}
	if shouldTuneLocalAuthoritative(runtimeConfig) {
		cpus := strconv.Itoa(localHostCPUCount())
		setOverrideIfUnset(overrides, getenv, "ESHU_SNAPSHOT_WORKERS", cpus)
		setOverrideIfUnset(overrides, getenv, "ESHU_PARSE_WORKERS", cpus)
		setOverrideIfUnset(overrides, getenv, "ESHU_PROJECTOR_WORKERS", cpus)
	}
	return overrides
}

// shouldTuneLocalAuthoritative applies owner-injected CPU defaults to the
// local authoritative Neo4j profile.
func shouldTuneLocalAuthoritative(runtimeConfig RuntimeConfig) bool {
	return runtimeConfig.Profile == querycontract.ProfileLocalAuthoritative &&
		runtimeConfig.GraphBackend == querycontract.GraphBackendNeo4j
}

// localHostCPUCount normalizes runtime CPU discovery so test doubles and
// unusual host reports cannot produce an invalid worker count.
func localHostCPUCount() int {
	cpus := localHostNumCPU()
	if cpus < 1 {
		return 1
	}
	return cpus
}

// setOverrideIfUnset preserves explicit developer tuning while letting the
// local owner supply CPU-aware defaults for child processes.
func setOverrideIfUnset(overrides map[string]string, getenv func(string) string, key, value string) {
	if getenv != nil && strings.TrimSpace(getenv(key)) != "" {
		return
	}
	overrides[key] = value
}

// resolveLocalHostRuntimeConfig resolves the local owner runtime config using
// the lightweight profile as the default when no profile is requested. It is the
// default-preserving entry point for watch-mode owners (the lightweight indexer).
func resolveLocalHostRuntimeConfig(getenv func(string) string) (RuntimeConfig, error) {
	return resolveLocalHostRuntimeConfigWithDefault(getenv, querycontract.ProfileLocalLightweight)
}

// resolveLocalHostRuntimeConfigWithDefault resolves the local owner runtime
// config, falling back to defaultProfile only when ESHU_QUERY_PROFILE is unset.
// An explicit ESHU_QUERY_PROFILE always wins so operators can opt out of the
// mode default (for example forcing lightweight on a large repo).
func resolveLocalHostRuntimeConfigWithDefault(getenv func(string) string, defaultProfile querycontract.QueryProfile) (RuntimeConfig, error) {
	profile := defaultProfile
	rawProfile := strings.TrimSpace(getenv("ESHU_QUERY_PROFILE"))
	if rawProfile != "" {
		parsedProfile, err := querycontract.ParseQueryProfile(rawProfile)
		if err != nil {
			return RuntimeConfig{}, fmt.Errorf("parse ESHU_QUERY_PROFILE: %w", err)
		}
		switch parsedProfile {
		case querycontract.ProfileLocalLightweight, querycontract.ProfileLocalAuthoritative:
			profile = parsedProfile
		default:
			return RuntimeConfig{}, fmt.Errorf(
				"local Eshu service supports only %q or %q query profiles, got %q",
				querycontract.ProfileLocalLightweight,
				querycontract.ProfileLocalAuthoritative,
				parsedProfile,
			)
		}
	}

	rawGraphBackend := strings.TrimSpace(getenv("ESHU_GRAPH_BACKEND"))
	if profile == querycontract.ProfileLocalLightweight {
		if rawGraphBackend != "" {
			return RuntimeConfig{}, fmt.Errorf("ESHU_GRAPH_BACKEND is not supported with %q", profile)
		}
		return RuntimeConfig{Profile: profile}, nil
	}

	if rawGraphBackend == "" {
		return RuntimeConfig{
			Profile:      profile,
			GraphBackend: querycontract.GraphBackendNeo4j,
		}, nil
	}

	graphBackend, err := querycontract.ParseGraphBackend(rawGraphBackend)
	if err != nil {
		return RuntimeConfig{}, fmt.Errorf("parse ESHU_GRAPH_BACKEND: %w", err)
	}
	if graphBackend != querycontract.GraphBackendNeo4j {
		return RuntimeConfig{}, fmt.Errorf("unsupported ESHU_GRAPH_BACKEND %q: only %q is supported", graphBackend, querycontract.GraphBackendNeo4j)
	}
	return RuntimeConfig{
		Profile:      profile,
		GraphBackend: graphBackend,
	}, nil
}

// requestedAttachRuntimeConfig describes the runtime config the operator
// explicitly requested for an `eshu mcp start` stdio session, used only to
// detect a mismatch against an already-running owner. It is the mcp-stdio attach
// counterpart of the owner-creation default, so it resolves with the same
// authoritative default: a graph-backend-only signal such as
// ESHU_GRAPH_BACKEND=neo4j is treated as an authoritative request (matching a
// running authoritative owner) rather than rejected as an invalid lightweight
// combination. An empty environment is not an explicit request, so any running
// owner is attached regardless of profile.
func requestedAttachRuntimeConfig(getenv func(string) string) (RuntimeConfig, bool, error) {
	explicit := strings.TrimSpace(getenv("ESHU_QUERY_PROFILE")) != "" || strings.TrimSpace(getenv("ESHU_GRAPH_BACKEND")) != ""
	if !explicit {
		return RuntimeConfig{}, false, nil
	}

	runtimeConfig, err := resolveLocalHostRuntimeConfigWithDefault(getenv, querycontract.ProfileLocalAuthoritative)
	if err != nil {
		return RuntimeConfig{}, false, err
	}
	return runtimeConfig, true, nil
}

// RuntimeConfigFromOwnerRecord reads the profile and graph backend a running
// owner recorded for itself. A record with no profile predates profile
// recording and is read as lightweight; an authoritative record with no backend
// is read as Neo4j.
func RuntimeConfigFromOwnerRecord(record eshulocal.OwnerRecord) (RuntimeConfig, error) {
	if strings.TrimSpace(record.Profile) == "" {
		return RuntimeConfig{Profile: querycontract.ProfileLocalLightweight}, nil
	}

	profile, err := querycontract.ParseQueryProfile(record.Profile)
	if err != nil {
		return RuntimeConfig{}, fmt.Errorf("parse owner record profile: %w", err)
	}
	if profile == querycontract.ProfileLocalLightweight {
		return RuntimeConfig{Profile: profile}, nil
	}
	if strings.TrimSpace(record.GraphBackend) == "" {
		return RuntimeConfig{
			Profile:      profile,
			GraphBackend: querycontract.GraphBackendNeo4j,
		}, nil
	}

	graphBackend, err := querycontract.ParseGraphBackend(record.GraphBackend)
	if err != nil {
		return RuntimeConfig{}, fmt.Errorf("parse owner record graph backend: %w", err)
	}
	if graphBackend != querycontract.GraphBackendNeo4j {
		return RuntimeConfig{}, fmt.Errorf("unsupported owner record graph backend %q: only %q is supported", graphBackend, querycontract.GraphBackendNeo4j)
	}
	return RuntimeConfig{
		Profile:      profile,
		GraphBackend: graphBackend,
	}, nil
}

func applyLocalBootstrap(ctx context.Context, dsn string) error {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open local postgres bootstrap connection: %w", err)
	}
	defer func() { _ = db.Close() }()

	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping local postgres bootstrap connection: %w", err)
	}
	if err := pgstorage.ApplyDefinitions(ctx, pgstorage.SQLDB{DB: db}, localBootstrapDefinitions(os.Getenv)); err != nil {
		return fmt.Errorf("apply local postgres bootstrap: %w", err)
	}
	return nil
}

func localBootstrapDefinitions(getenv func(string) string) []pgstorage.Definition {
	if deferContentSearchIndexes(getenv) {
		return pgstorage.BootstrapDefinitionsWithoutContentSearchIndexes()
	}
	return pgstorage.BootstrapDefinitions()
}

func deferContentSearchIndexes(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	raw := strings.TrimSpace(getenv(deferContentSearchIndexesEnv))
	return raw == "1" || strings.EqualFold(raw, "true") || strings.EqualFold(raw, "yes")
}
