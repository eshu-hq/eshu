// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package assets serves the bounded fleet observability asset read APIs and
// cross-domain observability enricher (#12237):
//   - GET /api/v0/observability/dashboards
//   - GET /api/v0/observability/rules
//   - GET /api/v0/observability/signals
//
// Handler reads allowlisted current-state rows from
// observability_assets_current (#12235) through ObservabilityAssetStore
// (implemented by PostgresAssetStore). Rows are ordered in deterministic fleet
// browse keyset order (asset_kind, provider, source_instance_id, title,
// asset_id, scope_id) matching observability_assets_current_fleet_browse_idx,
// with opaque version-1 base64url JSON cursors bound by a 12-byte SHA-256
// filter digest.
//
// Graph-backed filters (workload_id, repo_id, pagerduty_service_id) resolve
// bounded (scope_id, asset_id) primary keys through GraphAssetBinder over the
// #12236 Neo4j observability and PagerDuty topology edges (OBSERVES_WORKLOAD,
// MONITORS_WORKLOAD, LOGS_FOR, TRACES_WORKLOAD, DOCUMENTED_IN, OWNED_BY_REPO,
// PAGES_SERVICE). Scoped caller grants fail closed in both Neo4j and Postgres:
// an empty grant skips backend reads entirely, an ungranted repository returns
// an explicit truth omission without disclosing binding size, and an empty
// bound key set returns an empty page without scanning Postgres.
//
// ObservabilityEnricher attaches bounded dashboards, alert rules, firing alert
// counts, and TempoService OBSERVED_CALLS edges to repository, workload, graph
// target, and incident answers without failing the parent query on unavailable
// backends.
package assets
