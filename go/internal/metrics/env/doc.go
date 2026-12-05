// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package env resolves a Prometheus/Mimir metrics time-series source from
// collector inventory environment variables.
//
// ResolveConfig parses CollectorInstancesVar (ESHU_COLLECTOR_INSTANCES_JSON),
// selects the single enabled prometheus_mimir collector instance (optionally
// pinned via PrometheusMimirCollectorInstanceIDVar), and maps its single
// enabled target into a metrics.PrometheusTimeSeriesConfig while resolving
// token_env and tenant_id_env references through getenv.
//
// NewSource and NewSourceWithClient build a metrics.TimeSeriesSource from the
// resolved config. When no enabled prometheus_mimir collector instance or
// target is configured, both return (nil, nil) so callers fail closed without
// an error. Ambiguous instances or targets, unknown explicit instance IDs,
// malformed JSON, unsupported providers, or unresolved secret/tenant env vars
// fail closed with a non-nil error.
package env
