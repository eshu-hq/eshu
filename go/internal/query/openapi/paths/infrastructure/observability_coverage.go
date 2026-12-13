// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infrastructure

// ObservabilityCoverage is the OpenAPI path fragment documenting the
// `/api/v0/observability/coverage/correlations` route. openapi.Spec
// concatenates it into the published document; keep it in lockstep with the
// handlers and docs/public/reference/http-api.md.
const ObservabilityCoverage = `
    "/api/v0/observability/coverage/correlations": {
      "get": {
        "tags": ["observability"],
        "summary": "List observability coverage correlations",
        "description": "Lists reducer-owned observability coverage correlation rows: which monitored cloud resources, services, or observability metadata identities have alarm, dashboard, scrape, rule, log, or trace coverage versus which coverage gaps remain. Coverage is structural correlation over source facts and resource identity facts, not a health assertion derived from telemetry values. At least one anchor (scope_id, provider, coverage_signal, observability_object_ref, target_uid, or target_service_ref) is required; a request with none returns 400. Scoped tokens receive rows intersected with the caller's granted repositories/ingestion scopes; a scoped caller with no grants receives an empty page without a query.",
        "operationId": "listObservabilityCoverageCorrelations",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "scope_id", "in": "query", "schema": {"type": "string"}, "description": "Reducer scope ID to anchor lookup."},
          {"name": "provider", "in": "query", "schema": {"type": "string"}, "description": "Observability provider such as aws, grafana, prometheus, mimir, loki, or tempo."},
          {"name": "coverage_signal", "in": "query", "schema": {"type": "string"}, "description": "Coverage signal class such as alarm, dashboard, scrape_target, rule, log_signal, trace_signal, or unsupported."},
          {"name": "observability_object_ref", "in": "query", "schema": {"type": "string"}, "description": "Provider-native observability object reference such as a CloudWatch alarm ARN."},
          {"name": "target_uid", "in": "query", "schema": {"type": "string"}, "description": "Monitored cloud resource UID (ARN or bare resource id) to anchor lookup."},
          {"name": "target_service_ref", "in": "query", "schema": {"type": "string"}, "description": "Target service reference such as an X-Ray service name to anchor lookup."},
          {"name": "source_class", "in": "query", "schema": {"type": "string", "enum": ["declared", "applied", "observed", "mixed"]}, "description": "Optional evidence class filter."},
          {"name": "resource_class", "in": "query", "schema": {"type": "string"}, "description": "Optional provider resource class filter such as dashboard, scrape_config, log_signal, or trace_signal."},
          {"name": "outcome", "in": "query", "schema": {"type": "string", "enum": ["exact", "derived", "ambiguous", "unresolved", "stale", "rejected", "drifted", "permission_hidden"]}},
          {"name": "coverage_status", "in": "query", "schema": {"type": "string"}, "description": "Optional coverage status filter such as covered or gap."},
          {"name": "after_correlation_id", "in": "query", "schema": {"type": "string"}, "description": "Correlation ID from next_cursor when continuing a truncated page."},
          {"name": "limit", "in": "query", "required": true, "schema": {"type": "integer", "minimum": 1, "maximum": 200}}
        ],
        "responses": {
          "200": {
            "description": "Observability coverage correlation rows",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "correlations": {
                      "type": "array",
                      "description": "Page of observability coverage correlation rows, emitted by the coverage handler from the reducer read model as []coverage.CorrelationResult.",
                      "items": {
                        "type": "object",
                        "description": "One observability coverage correlation row. Owner: coverage handler reducer read model (coverage.CorrelationResult).",
                        "properties": {
                          "correlation_id": {"type": "string", "description": "Correlation identity emitted by coverage.CorrelationResult.CorrelationID."},
                          "provider": {"type": "string", "description": "Observability provider emitted by coverage.CorrelationResult.Provider."},
                          "coverage_signal": {"type": "string", "description": "Coverage signal class emitted by coverage.CorrelationResult.CoverageSignal."},
                          "observability_object_ref": {"type": "string", "description": "Provider-native observability object reference emitted by coverage.CorrelationResult.ObservabilityObjectRef."},
                          "observability_resource_uid": {"type": "string", "description": "Observability resource UID emitted by coverage.CorrelationResult.ObservabilityUID."},
                          "target_uid": {"type": "string", "description": "Monitored resource UID emitted by coverage.CorrelationResult.TargetUID."},
                          "target_service_ref": {"type": "string", "description": "Target service reference emitted by coverage.CorrelationResult.TargetServiceRef."},
                          "outcome": {"type": "string", "description": "Correlation outcome emitted by coverage.CorrelationResult.Outcome."},
                          "reason": {"type": "string", "description": "Machine-readable reason emitted by coverage.CorrelationResult.Reason."},
                          "coverage_status": {"type": "string", "description": "Coverage status (covered or gap) emitted by coverage.CorrelationResult.CoverageStatus."},
                          "provenance_only": {"type": "boolean", "description": "Whether the row is provenance-only, emitted by coverage.CorrelationResult.ProvenanceOnly."},
                          "resolution_mode": {"type": "string", "description": "Resolution mode emitted by coverage.CorrelationResult.ResolutionMode."},
                          "source_class": {"type": "string", "description": "Primary evidence class emitted by coverage.CorrelationResult.SourceClass."},
                          "source_classes": {"type": "array", "items": {"type": "string"}, "description": "Contributing evidence classes emitted by coverage.CorrelationResult.SourceClasses."},
                          "source_kind": {"type": "string", "description": "Primary source kind emitted by coverage.CorrelationResult.SourceKind."},
                          "source_kinds": {"type": "array", "items": {"type": "string"}, "description": "Contributing source kinds emitted by coverage.CorrelationResult.SourceKinds."},
                          "source_outcome": {"type": "string", "description": "Primary source outcome emitted by coverage.CorrelationResult.SourceOutcome."},
                          "source_outcomes": {"type": "array", "items": {"type": "string"}, "description": "Contributing source outcomes emitted by coverage.CorrelationResult.SourceOutcomes."},
                          "resource_class": {"type": "string", "description": "Provider resource class emitted by coverage.CorrelationResult.ResourceClass."},
                          "freshness_state": {"type": "string", "description": "Freshness state emitted by coverage.CorrelationResult.FreshnessState."},
                          "candidate_target_uids": {"type": "array", "items": {"type": "string"}, "description": "Candidate target UIDs emitted by coverage.CorrelationResult.CandidateTargetUIDs."},
                          "evidence_fact_ids": {"type": "array", "items": {"type": "string"}, "description": "Backing evidence fact ids emitted by coverage.CorrelationResult.EvidenceFactIDs."}
                        },
                        "required": ["correlation_id", "outcome", "provenance_only"]
                      }
                    },
                    "count": {"type": "integer", "description": "Rows returned in this page, emitted by the coverage handler as len(results)."},
                    "limit": {"type": "integer", "description": "Echo of the caller's page size, emitted by the coverage handler from the normalized limit."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page, emitted by the coverage handler from the lookahead row."},
                    "next_cursor": {
                      "type": "object",
                      "description": "Continuation cursor for the next page (present only when truncated), emitted by the coverage handler from the last row.",
                      "properties": {
                        "after_correlation_id": {"type": "string", "description": "Correlation id of the last row, emitted by the coverage handler from the last CorrelationResult.CorrelationID."}
                      },
                      "required": ["after_correlation_id"]
                    },
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by the coverage handler."}
                  },
                  "required": ["correlations", "count", "limit", "truncated", "pagination"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
`
