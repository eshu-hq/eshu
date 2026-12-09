// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/cli/support"
	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/core/auth"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/ask"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/serviceintelhttp"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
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

// componentPolicyFromCoreEnv builds the component trust policy from env.
func componentPolicyFromCoreEnv(getenv func(string) string) component.Policy {
	if getenv == nil {
		return component.Policy{}
	}
	policy := component.Policy{
		Mode:              strings.TrimSpace(getenv("ESHU_COMPONENT_TRUST_MODE")),
		AllowedIDs:        splitCoreEnvList(getenv("ESHU_COMPONENT_ALLOW_IDS")),
		AllowedPublishers: splitCoreEnvList(getenv("ESHU_COMPONENT_ALLOW_PUBLISHERS")),
		RevokedIDs:        splitCoreEnvList(getenv("ESHU_COMPONENT_REVOKE_IDS")),
		RevokedPublishers: splitCoreEnvList(getenv("ESHU_COMPONENT_REVOKE_PUBLISHERS")),
		CoreVersion:       strings.TrimSpace(getenv("ESHU_COMPONENT_CORE_VERSION")),
	}
	return component.ConfigureProvenanceFromEnv(policy, getenv)
}

func splitCoreEnvList(raw string) []string {
	var out []string
	for _, field := range strings.Split(raw, ",") {
		if value := strings.TrimSpace(field); value != "" {
			out = append(out, value)
		}
	}
	return out
}

// mountCoreCLISupport registers the CLI-support endpoints (packet render,
// report compose, bundle capture/validate, answer-quality score). They live
// here rather than in the query constructor because the handler package
// imports query.
func mountCoreCLISupport(mux *http.ServeMux, _ *query.APIRouter) {
	(&support.Handlers{}).Mount(mux)
}

// serviceIntelligenceAggregates builds the aggregate store the service
// intelligence report reads supply-chain impact counts through. With the winners
// gate on the report's precise-profile calls read route V under the transaction-local
// jit switch, so the store carries the instruments: every read is counted and timed
// by route like the API's own aggregate routes, and the probe-failure WARN names the
// deployment the 503 blames.
func serviceIntelligenceAggregates(
	reader db.ReadStore,
	readImpactFromWinners bool,
	logger *slog.Logger,
	instruments *telemetry.Instruments,
) impact.PostgresAggregateStore {
	store := impact.NewPostgresAggregateStoreWithReadStore(reader, readImpactFromWinners)
	store.Logger = logger
	store.Instruments = instruments
	return store
}

// mountCoreServiceIntelligence registers the service intelligence report
// route over durable Postgres evidence sources. It lives here because the
// handler package imports query. readImpactFromWinners carries the #10880
// slice 2b aggregate read gate so the report route follows the same
// cutover as the count and inventory routes.
func mountCoreServiceIntelligence(
	rawDB *sql.DB,
	logger *slog.Logger,
	readImpactFromWinners bool,
	instruments *telemetry.Instruments,
) func(*http.ServeMux, *query.APIRouter) {
	return func(mux *http.ServeMux, router *query.APIRouter) {
		if router == nil {
			return
		}
		reader := pgstatus.NewSQLReadStore(rawDB)
		supplyChainAggregates := serviceIntelligenceAggregates(reader, readImpactFromWinners, logger, instruments)
		findingsStore := impact.NewPostgresFindingStoreWithReadStore(reader, readImpactFromWinners)
		findingsStore.Instruments = instruments
		(&serviceintelhttp.ReportHandler{
			Entities: router.Entities,
			Incidents: serviceintelhttp.NewDurableIncidentEvidenceSource(
				pgstatus.NewServiceCatalogIDResolver(reader),
				pgstatus.NewServiceIncidentEvidenceLoader(reader),
				logger,
			),
			SupplyChain: serviceintelhttp.NewDurableSupplyChainEvidenceSource(
				supplyChainAggregates,
				logger,
			).WithFindingsStore(findingsStore),
		}).Mount(mux)
	}
}

// mountCoreAsk mounts the ask engine handler built by main.
func mountCoreAsk(handler *ask.Handler) func(*http.ServeMux, *query.APIRouter) {
	return func(mux *http.ServeMux, _ *query.APIRouter) {
		if handler == nil {
			return
		}
		handler.Mount(mux)
	}
}

// mountCoreMetrics exposes the Prometheus handler on the bare mux (public
// via publicHTTPPaths, sharing the auth chain like every other route).
// A nil handler mounts nothing.
func mountCoreMetrics(prometheusHandler http.Handler) func(*http.ServeMux, *query.APIRouter) {
	return func(mux *http.ServeMux, _ *query.APIRouter) {
		if prometheusHandler == nil {
			return
		}
		mux.Handle("/metrics", prometheusHandler)
	}
}

// startCoreOIDCSessionRefresh starts the background OIDC active-session
// revocation refresh worker when configured. A nil worker (the feature is
// off) starts nothing and reports no error.
func startCoreOIDCSessionRefresh(
	ctx context.Context,
	getenv func(string) string,
	rawDB *sql.DB,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) error {
	worker, err := auth.NewOIDCSessionRefreshWorker(getenv, rawDB, instruments, logger)
	if err != nil {
		return fmt.Errorf("configure oidc session refresh: %w", err)
	}
	if worker == nil {
		return nil
	}
	go worker.Run(ctx)
	logger.Info("oidc session refresh worker started",
		telemetry.EventAttr("auth.oidc.session_refresh.started"))
	return nil
}

// v1PrefixAliasMiddleware rewrites /api/v1/* paths to /api/v0/* before auth
// so scoped-token and browser-session route classification sees the v0 path.
func v1PrefixAliasMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/") {
			r2 := r.Clone(r.Context())
			u := *r.URL
			u.Path = "/api/v0/" + r.URL.Path[len("/api/v1/"):]
			// RawPath carries an escaped spelling (a %2F inside a live object
			// id); left alone, EscapedPath() keeps /api/v1/ and both the
			// scoped-route gate and the v0 pattern miss the request.
			if strings.HasPrefix(u.RawPath, "/api/v1/") {
				u.RawPath = "/api/v0/" + u.RawPath[len("/api/v1/"):]
			}
			r2.URL = &u
			next.ServeHTTP(w, r2)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// wrapCoreAPIMiddleware is the exact outer /api chain serve() installs:
// the deprecation headers outside the v1 alias rewrite, so the header
// check sees the original /api/v1/ spelling and /api/v1/ requests never
// carry Deprecation/Sunset. Only direct /api/v0/ requests do.
func wrapCoreAPIMiddleware(handler http.Handler, sunset string) http.Handler {
	return deprecationHeadersMiddleware(v1PrefixAliasMiddleware(handler), sunset)
}

// deprecationHeadersMiddleware adds Deprecation/Sunset headers to /api/v0/*
// responses. It runs outside the v1 rewrite so /api/v1/ requests never
// carry the headers.
func deprecationHeadersMiddleware(next http.Handler, sunset string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v0/") {
			w.Header().Set("Deprecation", "true")
			w.Header().Set("Sunset", sunset)
		}
		next.ServeHTTP(w, r)
	})
}

// readCoreSunsetDate reads the Sunset header date, defaulting to the pinned
// value on unset or unparsable input.
func readCoreSunsetDate(getenv func(string) string) string {
	const defaultDate = "Thu, 01 Jul 2027 00:00:00 GMT"
	if getenv == nil {
		return defaultDate
	}
	if v := strings.TrimSpace(getenv("ESHU_API_V0_SUNSET_DATE")); v != "" {
		if _, err := time.Parse(time.RFC1123, v); err == nil {
			return v
		}
	}
	return defaultDate
}

// coreShutdownTimeout reads the graceful shutdown timeout, defaulting to
// 30 s on unset or invalid input.
func coreShutdownTimeout(getenv func(string) string) time.Duration {
	if getenv != nil {
		if raw := strings.TrimSpace(getenv("ESHU_API_SHUTDOWN_TIMEOUT")); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil {
				return d
			}
		}
	}
	return defaultShutdown
}
