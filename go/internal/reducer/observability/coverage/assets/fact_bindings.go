// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// ObservabilityAssetsProjectBinding declares this package's verified reducer
// consumption of observability fact kinds projected into
// observability_assets_current (#12235). Build-time metadata only.
var ObservabilityAssetsProjectBinding = contract.Bind(contract.Binding{
	ID:         "assets/project",
	FamilyID:   "observability",
	ReducerDir: "go/internal/reducer/observability/coverage/assets",
	Symbol:     "Projector",
	Kinds: []string{
		"observability.active_alert",
		"observability.applied_resource",
		"observability.applied_sync_state",
		"observability.contact_point",
		"observability.coverage_warning",
		"observability.declared_alert_rule",
		"observability.declared_dashboard",
		"observability.declared_datasource",
		"observability.declared_folder",
		"observability.declared_log_route",
		"observability.declared_metric_route",
		"observability.declared_metric_rule",
		"observability.declared_scrape_config",
		"observability.declared_trace_route",
		"observability.observed_dashboard",
		"observability.observed_log_signal",
		"observability.observed_rule",
		"observability.observed_target",
		"observability.observed_trace_signal",
		"observability.service_graph_edge",
		"observability.source_instance",
	},
})
