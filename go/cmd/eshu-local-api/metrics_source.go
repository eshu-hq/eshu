// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"net/http"

	metricsenv "github.com/eshu-hq/eshu/go/internal/metrics/env"
	"github.com/eshu-hq/eshu/go/internal/query"
)

func metricsTimeSeriesSourceFromEnv(
	getenv func(string) string,
	client *http.Client,
) (query.MetricsTimeSeriesSource, error) {
	return metricsenv.NewSourceWithClient(getenv, client)
}
