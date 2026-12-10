// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

const (
	// SpanQueryObservabilityCoverageCorrelations wraps reducer-owned
	// observability coverage correlation reads from durable facts (which
	// monitored resources or services have alarm/dashboard/log/trace coverage
	// versus which are gaps).
	SpanQueryObservabilityCoverageCorrelations = "query.observability_coverage_correlations"
	// SpanQueryObservabilityDashboardsList wraps the fleet observability
	// dashboards list read over observability_assets_current (#12237).
	SpanQueryObservabilityDashboardsList = "query.observability.dashboards.list"
	// SpanQueryObservabilityRulesList wraps the fleet observability alert and
	// recording rules list read over observability_assets_current (#12237).
	SpanQueryObservabilityRulesList = "query.observability.rules.list"
	// SpanQueryObservabilitySignalsList wraps the fleet observability signals
	// list read over observability_assets_current (#12237).
	SpanQueryObservabilitySignalsList = "query.observability.signals.list"
)
