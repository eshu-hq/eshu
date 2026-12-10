// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// ServiceGraphEdge is the schema-version-1 typed payload for the
// "observability.service_graph_edge" fact kind: one runtime service-to-service
// call edge observed from Mimir service-graph metrics
// (traces_service_graph_request_total) or Tempo TraceQL metrics.
//
// Redaction by construction: carries only service/namespace names, connection
// classification, and aggregate latency/rate/count statistics. Never carries
// raw trace spans, request payloads, or user PII.
//
// SourceInstanceID, ClientService, and ServerService are required; every other
// field is optional.
type ServiceGraphEdge struct {
	// SourceInstanceID is the collector-derived source instance identity.
	// Required on every observability fact kind.
	SourceInstanceID string `json:"source_instance_id"`

	// ClientService is the calling service name. Required.
	ClientService string `json:"client_service"`

	// ServerService is the target service name. Required.
	ServerService string `json:"server_service"`

	// Provider is the observability provider token ("mimir", "tempo",
	// "prometheus"). Optional.
	Provider *string `json:"provider,omitempty"`

	// ClientNamespace is the calling service's namespace. Optional.
	ClientNamespace *string `json:"client_namespace,omitempty"`

	// ServerNamespace is the target service's namespace. Optional.
	ServerNamespace *string `json:"server_namespace,omitempty"`

	// ConnectionType classifies the observed edge (for example "virtual_node",
	// "database", "messaging", "http", "grpc"). Optional.
	ConnectionType *string `json:"connection_type,omitempty"`

	// RequestRate is the observed request rate (requests per second) over the
	// measurement window. Optional.
	RequestRate *float64 `json:"request_rate,omitempty"`

	// ErrorRate is the observed error fraction or rate over the measurement
	// window. Optional.
	ErrorRate *float64 `json:"error_rate,omitempty"`

	// RequestCount is the aggregate request count observed over the
	// measurement window. Optional.
	RequestCount *int64 `json:"request_count,omitempty"`

	// ErrorCount is the aggregate error count observed over the measurement
	// window. Optional.
	ErrorCount *int64 `json:"error_count,omitempty"`

	// P95LatencyMs is the observed 95th-percentile request latency in
	// milliseconds. Optional.
	P95LatencyMs *float64 `json:"p95_latency_ms,omitempty"`

	// WindowSeconds is the aggregation window duration in seconds. Optional.
	WindowSeconds *int64 `json:"window_seconds,omitempty"`

	// ObservedAt is the collector observation timestamp (RFC 3339). Optional.
	ObservedAt *string `json:"observed_at,omitempty"`
}
