// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

const (
	coreReadinessProbeTimeout = 2 * time.Second
	coreReadinessServiceName  = "eshu-core-api"
)

var errCorePostgresNotConfigured = errors.New("postgres: handle not configured")

type coreReadinessResult struct {
	Service string `json:"service"`
	Probe   string `json:"probe"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
}

func writeCoreReadiness(w http.ResponseWriter, err error) {
	body := coreReadinessResult{
		Service: coreReadinessServiceName,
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
	pingCtx, cancel := context.WithTimeout(ctx, coreReadinessProbeTimeout)
	defer cancel()
	return rawDB.PingContext(pingCtx)
}

// newCoreProbeMetricsMux builds the :8080 mux served by eshu-core-api:
// only GET /health, GET /readyz (Postgres ping), and /metrics (when non-nil)
// are mounted; every other path returns 404 Not Found.
func newCoreProbeMetricsMux(rawDB *sql.DB, prometheusHandler http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		writeCoreReadiness(w, checkCorePostgresReadiness(r.Context(), rawDB))
	})
	if prometheusHandler != nil {
		mux.Handle("/metrics", prometheusHandler)
	}
	return mux
}
