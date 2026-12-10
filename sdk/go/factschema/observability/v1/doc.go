// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package v1 defines the schema-version-1 typed payload structs for the
// "observability" fact family (Contract System v1 §3.1,
// docs/internal/design/contract-system-v1.md), decoded through the parent
// factschema package's kind-keyed seam (decode.go, decode_observability.go).
//
// Twenty-one fact kinds live here, spanning two collection lanes that share
// the observability family:
//
//   - DECLARED lane (git collector, generic passthrough): DeclaredFolder,
//     DeclaredDashboard, DeclaredDatasource, DeclaredAlertRule,
//     DeclaredScrapeConfig, DeclaredMetricRule, DeclaredMetricRoute,
//     DeclaredLogRoute, DeclaredTraceRoute.
//   - OBSERVED/APPLIED lane (live grafana/loki/tempo/prometheusmimir plus the
//     git applied passthrough): AppliedResource, AppliedSyncState,
//     ObservedDashboard, ObservedTarget, ObservedRule, ObservedLogSignal,
//     ObservedTraceSignal, ContactPoint, ActiveAlert, ServiceGraphEdge.
//   - SourceInstance and CoverageWarning span both lanes.
//
// # Plaintext structural fields and redaction by schema construction
//
// The observed structs (ObservedDashboard, ObservedRule, ObservedTarget,
// ObservedLogSignal, ObservedTraceSignal, SourceInstance) and the runtime
// kinds (ContactPoint, ActiveAlert, ServiceGraphEdge) carry additive-optional
// plaintext structural fields (names, titles, sanitized URLs, allowlisted
// low-cardinality labels/annotations, referenced metrics/queries, volume
// stats, and service-graph latency/rate aggregates) alongside the legacy
// fingerprint fields so pre-#109 collectors remain backward-compatible.
// By construction, no struct in this package declares fields for raw log
// bodies, raw trace spans, datasource credentials/auth headers, webhook
// secrets, tokens, or PII.
//
// # Why coverage-metadata structs carry the full candidate-key union
//
// The family's single reducer payload consumer is the coverage-metadata
// classifier (go/internal/reducer/obscoverage/observability_coverage_metadata.go,
// observabilityMetadataEvidenceFromEnvelope). It reads a bounded union of named
// keys — a 20-entry object-ref fallback chain plus the
// provider/backend_kind/source_kind/source_class/resource_class/outcome/
// freshness_state/warning_kind/drift_candidate_reason/declared_match_state/
// service_hints/service_ref reads — via firstNonBlank and switch, the SAME
// union regardless of fact kind. Each of the eighteen coverage-metadata/source
// structs therefore models that full union so the reducer reads every candidate
// from the typed struct, while the three runtime kinds (ContactPoint,
// ActiveAlert, ServiceGraphEdge) declare only their own runtime fields. Because
// the parent module's marshal-free decoder (decode_map.go) ignores unknown
// top-level keys, a closed struct exposing exactly those keys is byte-identical
// to the raw payloadString map access it replaces: a key the emitter never sets
// simply decodes to nil, exactly as payloadString returned "" for an absent key.
//
// # Required fields
//
// SourceInstanceID (source_instance_id) is required on every kind. It is the one
// identity field EVERY observability collector injects on EVERY kind in BOTH
// lanes: git_observability_facts.go's observabilityBasePayload sets it
// unconditionally, and every live-collector basePayload sets it from a
// validate-non-blank ctx.SourceInstanceID. A fact missing it is a malformed
// collector emission, so it dead-letters as a classified input_invalid decode
// error rather than yielding a coverage decision with no source anchor.
//
// ProviderObjectUID (provider_object_uid) is ALSO required on the four observed
// kinds whose sole live emitter validates the uid non-blank and always writes
// it: ObservedDashboard (grafana), ObservedTarget (prometheusmimir),
// ObservedLogSignal (loki), ObservedTraceSignal (tempo). It stays OPTIONAL on
// ObservedRule, because the Grafana observed_rule emitter identifies the rule by
// alert_rule_uid instead — requiring provider_object_uid there would dead-letter
// every Grafana observed rule. ContactPoint additionally requires
// contact_point_uid, ActiveAlert additionally requires alert_uid, and
// ServiceGraphEdge additionally requires client_service and server_service.
//
// No per-kind UID or name field is required on the DECLARED lane. That lane is a
// generic passthrough that copies whatever keys the source manifest declared, so
// requiring, say, dashboard_uid on DeclaredDashboard would dead-letter a valid
// declared fact whose manifest simply lacks that exact key — a silent accuracy
// regression, the opposite of this family's decode-time guarantee. Every declared
// per-kind key is therefore an optional pointer.
//
// # Flatness and version shims
//
// Every struct here is FLAT — none carries an untyped Attributes pass-through.
// Unlike the AWS/GCP cloud-inventory families, no observability kind is a
// polymorphic multi-shape envelope whose service-specific fields must be typed
// per subtype: the reducer reads only the bounded candidate union above, which a
// closed struct covers. A required field is non-pointer with no omitempty; an
// optional field is a pointer carrying omitempty, so an absent value decodes to
// nil and stays distinct from an observed empty string.
//
// The reducer decodes only the latest struct for each kind. Version shims for an
// older schema major live in the parent factschema package's decode seam
// (decodeLatestMajor in decode.go), never in this package or in reducer handler
// code.
package v1
