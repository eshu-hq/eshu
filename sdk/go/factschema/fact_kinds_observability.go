// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

// Additional observability v1 fact-kind identifiers (eshu-hq/eshu-sdk#109).
// Split into its own file because fact_kinds.go is near the 500-line file cap.
const (
	// FactKindObservabilityContactPoint is the "observability.contact_point"
	// fact kind: plaintext structural Grafana contact point and notification
	// routing metadata (never secrets or webhook credentials).
	FactKindObservabilityContactPoint = "observability.contact_point"

	// FactKindObservabilityActiveAlert is the "observability.active_alert"
	// fact kind: a live firing, pending, alerting, or suppressed alert from
	// Grafana, Prometheus/Mimir, or Loki.
	FactKindObservabilityActiveAlert = "observability.active_alert"

	// FactKindObservabilityServiceGraphEdge is the
	// "observability.service_graph_edge" fact kind: a runtime service-to-service
	// call edge observed from Mimir service-graph metrics or Tempo TraceQL.
	FactKindObservabilityServiceGraphEdge = "observability.service_graph_edge"
)
