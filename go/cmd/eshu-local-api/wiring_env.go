// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/query"
	internalruntime "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/status"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/gomodules"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// resolveSupplyChainImpactWinnersRead reads ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ
// once at binary startup and emits a single WARN when an explicit non-empty
// value disables the maintained winners read model (#12095). Raw env strings
// are never emitted in structured attributes.
func resolveSupplyChainImpactWinnersRead(getenv func(string) string, logger *slog.Logger) bool {
	raw := ""
	if getenv != nil {
		raw = strings.TrimSpace(getenv(query.SupplyChainImpactWinnersReadEnv))
	}
	enabled := query.SupplyChainImpactWinnersReadEnabled(raw)
	if raw != "" && !enabled && logger != nil {
		reason := "explicit_false"
		if _, err := strconv.ParseBool(raw); err != nil {
			reason = "invalid_bool"
		}
		logger.Warn(
			"supply-chain impact winners read model explicitly disabled; legacy fact_records impact reads are unmaintained after the PR-C2 write stop and serve empty on new generations or stale pre-write-stop rows until retention removes them",
			telemetry.EventAttr("supply_chain.impact.winners_read.disabled"),
			slog.String("env", query.SupplyChainImpactWinnersReadEnv),
			slog.String("reason", reason),
		)
	}
	return enabled
}

// componentPolicyFromEnv builds a component trust policy from environment
// variables. It reads the trust mode, allowed/revoked IDs and publishers,
// and the core component version.
func componentPolicyFromEnv(getenv func(string) string) component.Policy {
	return component.ConfigureProvenanceFromEnv(component.Policy{
		Mode:              strings.TrimSpace(getenv("ESHU_COMPONENT_TRUST_MODE")),
		AllowedIDs:        componentEnvList(getenv("ESHU_COMPONENT_ALLOW_IDS")),
		AllowedPublishers: componentEnvList(getenv("ESHU_COMPONENT_ALLOW_PUBLISHERS")),
		RevokedIDs:        componentEnvList(getenv("ESHU_COMPONENT_REVOKE_IDS")),
		RevokedPublishers: componentEnvList(getenv("ESHU_COMPONENT_REVOKE_PUBLISHERS")),
		CoreVersion:       strings.TrimSpace(getenv("ESHU_COMPONENT_CORE_VERSION")),
	}, getenv)
}

// componentEnvList splits a comma-separated env value into trimmed, non-empty
// strings. An empty or whitespace-only value yields a nil slice.
func componentEnvList(raw string) []string {
	fields := strings.Split(raw, ",")
	values := make([]string, 0, len(fields))
	for _, field := range fields {
		if value := strings.TrimSpace(field); value != "" {
			values = append(values, value)
		}
	}
	return values
}

// mountRuntimeSurface attaches the runtime admin surface (health probes,
// /metrics, /admin/status) to the API handler. The returned handler routes
// admin paths internally and delegates everything else to apiHandler.
func mountRuntimeSurface(
	apiHandler http.Handler,
	serviceName string,
	reader status.Reader,
	prometheusHandler http.Handler,
	db *sql.DB,
	driver neo4jdriver.DriverWithContext,
) (http.Handler, error) {
	adminMux, err := internalruntime.NewStatusAdminMux(
		serviceName,
		reader,
		apiHandler,
		internalruntime.WithPrometheusHandler(prometheusHandler),
		internalruntime.WithReadinessProbes(
			internalruntime.ReadinessProbesForDependencies(db, driver)...,
		),
	)
	if err != nil {
		return nil, err
	}
	return adminMux, nil
}

// newGoEvidenceFencer builds the Go-evidence fencer wired onto repository
// retirement so retiring a repository retracts active Go evidence and reopens
// cross-scope holders before nulling active_generation_id (#11357).
func newGoEvidenceFencer(database db.ExecQueryer, instruments *telemetry.Instruments) gomodules.Store {
	return gomodules.NewStore(database).
		WithHolderReopener(pgstatus.ReopenSupplyChainImpactHolderInTransaction).
		WithSupportsReadiness(gomodules.SupportsReadiness(
			pgstatus.NewSupplyChainImpactSupportsReadyBinding(instruments, telemetry.SupplyChainImpactSupportsReaderGoModulesFence),
		)).
		WithGoEvidenceLockObserver(func(ctx context.Context, wait time.Duration, timedOut bool) {
			instruments.RecordGoFenceAdvisoryLockWait(ctx, wait, timedOut)
		})
}
