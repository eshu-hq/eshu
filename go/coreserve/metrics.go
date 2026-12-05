// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	metricsenv "github.com/eshu-hq/eshu/go/internal/metrics/env"
	"github.com/eshu-hq/eshu/go/internal/query/metrics"
)

// Metrics time-series source surface (v0.9.0): identity aliases and one-line
// forwarders over go/internal/query/metrics and go/internal/metrics/env so a
// satellite host can build CoreServeDeps.Metrics for
// GET /api/v0/metrics/timeseries without duplicating collector-inventory
// selection or the Prometheus/Mimir query_range client.
type (
	// MetricPoint is one timestamped sample returned by MetricsTimeSeriesSource.
	MetricPoint = metrics.Point

	// MetricsRangeQuery carries the bounded range-query inputs passed to
	// MetricsTimeSeriesSource.RangeQuery.
	MetricsRangeQuery = metrics.RangeQuery

	// PrometheusMetricsTimeSeriesConfig configures core's Prometheus/Mimir
	// query_range time-series source. Callers that enforce custom TLS,
	// redirect, timeout, or SSRF egress policies supply Client directly.
	PrometheusMetricsTimeSeriesConfig = metrics.PrometheusTimeSeriesConfig
)

// NewPrometheusMetricsTimeSeriesSource validates cfg and returns core's
// bounded Prometheus/Mimir query_range source for CoreServeDeps.Metrics.
// Returns a literal nil interface on error.
func NewPrometheusMetricsTimeSeriesSource(
	cfg PrometheusMetricsTimeSeriesConfig,
) (MetricsTimeSeriesSource, error) {
	src, err := metrics.NewPrometheusTimeSeriesSource(cfg)
	if err != nil {
		return nil, err //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
	}
	return src, nil
}

// ResolvePrometheusMetricsTimeSeriesConfigFromEnv resolves the single enabled
// Prometheus/Mimir target from ESHU_COLLECTOR_INSTANCES_JSON and optional
// ESHU_PROMETHEUS_MIMIR_COLLECTOR_INSTANCE_ID. When no enabled target is
// configured it returns ok=false and err=nil.
func ResolvePrometheusMetricsTimeSeriesConfigFromEnv(
	getenv func(string) string,
) (PrometheusMetricsTimeSeriesConfig, bool, error) {
	return metricsenv.ResolveConfig(getenv) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// NewPrometheusMetricsTimeSeriesSourceFromEnv resolves the Prometheus/Mimir
// time-series source from collector inventory environment variables using
// core's default HTTP client. No enabled target returns a literal nil source
// and nil error.
func NewPrometheusMetricsTimeSeriesSourceFromEnv(
	getenv func(string) string,
) (MetricsTimeSeriesSource, error) {
	return metricsenv.NewSource(getenv) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// NewPrometheusMetricsTimeSeriesSourceFromEnvWithClient resolves the
// Prometheus/Mimir time-series source from collector inventory environment
// variables and attaches client when non-nil so the host enforces its own
// timeout, redirect, TLS, and dial/SSRF egress policy. No enabled target
// returns a literal nil source and nil error.
func NewPrometheusMetricsTimeSeriesSourceFromEnvWithClient(
	getenv func(string) string,
	client *http.Client,
) (MetricsTimeSeriesSource, error) {
	return metricsenv.NewSourceWithClient(getenv, client) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
