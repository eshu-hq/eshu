// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	metricsenv "github.com/eshu-hq/eshu/go/internal/metrics/env"
	"github.com/eshu-hq/eshu/go/internal/query"
)

// newCoreMetricsSource resolves the Prometheus/Mimir time-series source
// from the collector inventory. No enabled target yields a nil source and
// the metrics routes fail closed, matching the retired wiring.
func newCoreMetricsSource(getenv func(string) string) (query.MetricsTimeSeriesSource, error) {
	return metricsenv.NewSource(getenv)
}
