// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"go.opentelemetry.io/otel"

	"github.com/eshu-hq/eshu/go/internal/invariant"
	"github.com/eshu-hq/eshu/go/internal/query"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	apiHTTPDisabledEnv                = "ESHU_CORE_API_HTTP_DISABLED"
	coreHeadlessReadinessProbeTimeout = 2 * time.Second
	coreHeadlessReadinessServiceName  = "eshu-core-api"
)

var errCorePostgresNotConfigured = errors.New("postgres: handle not configured")

// apiHTTPDisabledFromEnv reports whether core-api disables its :8080 API HTTP
// surface and serves only probes, metrics, admin bootstrap seeding, OIDC
// session refresh, and the :8089 commit listener. Only the exact value "1"
// (no whitespace trimming, matching envregistry VarEnum ["0", "1"]) opts in;
// every other value keeps the full API HTTP mux unchanged.
func apiHTTPDisabledFromEnv(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	return getenv(apiHTTPDisabledEnv) == "1"
}

type coreHeadlessReadinessResult struct {
	Service string `json:"service"`
	Probe   string `json:"probe"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
}

func writeCoreHeadlessReadiness(w http.ResponseWriter, err error) {
	body := coreHeadlessReadinessResult{
		Service: coreHeadlessReadinessServiceName,
		Probe:   "readyz",
		Status:  "ok",
	}
	status := http.StatusOK
	if err != nil {
		status = http.StatusServiceUnavailable
		body.Status = "error"
		body.Error = err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func checkCorePostgresReadiness(ctx context.Context, rawDB *sql.DB) error {
	if rawDB == nil {
		return errCorePostgresNotConfigured
	}
	pingCtx, cancel := context.WithTimeout(ctx, coreHeadlessReadinessProbeTimeout)
	defer cancel()
	return rawDB.PingContext(pingCtx)
}

// newCoreProbeMetricsMux builds the minimal :8080 mux used when
// ESHU_CORE_API_HTTP_DISABLED=1: only GET /health, GET /readyz (Postgres
// ping), and /metrics (when non-nil, matching mountCoreMetrics) are mounted;
// every other path returns 404 Not Found.
func newCoreProbeMetricsMux(rawDB *sql.DB, prometheusHandler http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		query.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		writeCoreHeadlessReadiness(w, checkCorePostgresReadiness(r.Context(), rawDB))
	})
	if prometheusHandler != nil {
		mux.Handle("/metrics", prometheusHandler)
	}
	return mux
}

// serveHTTPDisabled runs core-api without its :8080 API HTTP surface. It skips
// Neo4j, differential capture, query.NewCoreServeMux, and all API/auth/ask/CLI/
// service-intelligence HTTP routes while keeping admin bootstrap seeding, OIDC
// session refresh, the :8089 commit listener, and probes/metrics alive.
func serveHTTPDisabled(ctx context.Context, getenv func(string) string, logger *slog.Logger, addr string) error {
	stores, err := openCoreStores(ctx, getenv, logger, false)
	if err != nil {
		return err
	}
	defer stores.close()
	rawDB := stores.postgres
	providers := stores.telemetry

	instruments, err := telemetry.NewInstruments(otel.Meter(telemetry.DefaultSignalName))
	if err != nil {
		return fmt.Errorf("register query instruments: %w", err)
	}
	// Count invariant violations on eshu_dp_runtime_invariant_violations_total.
	invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))

	auditStore := query.CoreGovernanceAuditStore(rawDB, instruments, logger)
	appender := query.CoreGovernanceAuditAppender(auditStore)

	if err := SeedCoreAdminBootstrap(
		ctx, db.ExecQueryer(pgstatus.SQLDB{DB: rawDB}), getenv, instruments, logger, appender,
	); err != nil {
		return fmt.Errorf("seed initial admin: %w", err)
	}

	listenerCtx, stopListener := context.WithCancel(ctx)
	defer stopListener()

	if err := startCoreOIDCSessionRefresh(listenerCtx, getenv, rawDB, instruments, logger); err != nil {
		return err
	}

	commitErrCh, err := startCoreCommitListener(listenerCtx, getenv, rawDB, instruments, logger)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		stopListener()
		_ = awaitCommitResult(commitErrCh)
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	handler := newCoreProbeMetricsMux(rawDB, providers.PrometheusHandler)
	server := &http.Server{Addr: ln.Addr().String(), Handler: handler, ReadHeaderTimeout: 30 * time.Second}
	logger.Info("core api http surface disabled; serving probes, metrics, commit listener, and oidc refresh only",
		telemetry.EventAttr("runtime.server.listening"),
		slog.String("addr", ln.Addr().String()),
		slog.Bool("api_http_disabled", true),
	)
	primaryErrCh := make(chan error, 1)
	go func() { primaryErrCh <- server.Serve(ln) }()
	return joinCoreServers(ctx, stopListener, server, primaryErrCh, commitErrCh, coreShutdownTimeout(getenv))
}
