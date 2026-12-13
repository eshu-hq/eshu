// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

// ReadModelRoutes documents the three migration 497 supply-chain current-state
// read-model routes:
//   - GET /api/v0/supply-chain/sbom-components
//   - GET /api/v0/supply-chain/code-scanning/alerts
//   - GET /api/v0/supply-chain/secret-scanning/alerts
const ReadModelRoutes = `
    "/api/v0/supply-chain/sbom-components": {
      "get": {
        "tags": ["supply-chain"],
        "summary": "List current-state SBOM components",
        "description": "Returns a bounded, cursor-paged page of SBOM components from the indexed sbom_components_current read model ordered by (scope_id, document_id, component_key).",
        "operationId": "listSBOMComponents",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "purl", "in": "query", "schema": {"type": "string"}, "description": "Exact Package URL filter."},
          {"name": "ecosystem", "in": "query", "schema": {"type": "string"}, "description": "Package ecosystem filter."},
          {"name": "package_name", "in": "query", "schema": {"type": "string"}, "description": "Exact package name filter."},
          {"name": "version", "in": "query", "schema": {"type": "string"}, "description": "Exact package version filter."},
          {"name": "subject_digest", "in": "query", "schema": {"type": "string"}, "description": "Image or artifact digest filter."},
          {"name": "license", "in": "query", "schema": {"type": "string"}, "description": "SPDX license identifier filter."},
          {"name": "repository_id", "in": "query", "schema": {"type": "string"}, "description": "Canonical repository id or human repository selector."},
          {"name": "workload_id", "in": "query", "schema": {"type": "string"}, "description": "Reducer-admitted workload id filter."},
          {"name": "scope_id", "in": "query", "schema": {"type": "string"}, "description": "Ingestion scope id filter."},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Opaque pagination cursor from next_cursor."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}}
        ],
        "responses": {
          "200": {
            "description": "Bounded page of SBOM components",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "SBOM component page emitted by readmodel.Handler.listSBOMComponents.",
                  "properties": {
                    "components": {
                      "type": "array",
                      "description": "SBOM component rows backed by the sbom_components_current read model.",
                      "items": {
                        "type": "object",
                        "description": "One sbom_components_current row (SBOMComponentRow).",
                        "properties": {
                          "scope_id": {"type": "string", "description": "Ingestion scope id."},
                          "document_id": {"type": "string", "description": "SBOM document id."},
                          "component_key": {"type": "string", "description": "Stable component identity within the document."},
                          "fact_id": {"type": "string", "description": "Source fact id."},
                          "component_id": {"type": "string", "description": "Document-native component id."},
                          "purl": {"type": "string", "description": "Package URL."},
                          "package_name": {"type": "string", "description": "Package name."},
                          "ecosystem": {"type": "string", "description": "Package ecosystem."},
                          "version": {"type": "string", "description": "Package version."},
                          "licenses": {"type": "array", "items": {"type": "string"}, "description": "Declared SPDX licenses."},
                          "package_id": {"type": "string", "description": "Normalized package id."},
                          "cpe": {"type": "string", "description": "CPE identifier when declared."},
                          "component_type": {"type": "string", "description": "SBOM component type."},
                          "dependency_scope": {"type": "string", "description": "Dependency scope when declared."},
                          "supplier_name": {"type": "string", "description": "Declared component supplier."},
                          "subject_digest": {"type": "string", "description": "Attached subject image/artifact digest."},
                          "repository_ids": {"type": "array", "items": {"type": "string"}, "description": "Attached repository ids."},
                          "workload_ids": {"type": "array", "items": {"type": "string"}, "description": "Attached workload ids."},
                          "observed_at": {"type": "string", "description": "Fact observation timestamp (RFC 3339)."}
                        },
                        "required": ["scope_id", "document_id", "component_key", "observed_at"]
                      }
                    },
                    "count": {"type": "integer", "description": "Number of rows returned on this page."},
                    "limit": {"type": "integer", "description": "Requested page limit."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "next_cursor": {"type": "string", "description": "Opaque continuation cursor present when truncated is true."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical keyset cursor pagination metadata."}
                  },
                  "required": ["components", "count", "limit", "truncated"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "409": {"$ref": "#/components/responses/Conflict"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/supply-chain/code-scanning/alerts": {
      "get": {
        "tags": ["supply-chain"],
        "summary": "List metadata-only code scanning alerts",
        "description": "Returns a bounded, cursor-paged page of code scanning alerts backed by the security_scanning_alerts_current read model ordered by provider_updated_at DESC, alert_key ASC.",
        "operationId": "listCodeScanningAlerts",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "repository_id", "in": "query", "schema": {"type": "string"}, "description": "Canonical repository id or human repository selector."},
          {"name": "state", "in": "query", "schema": {"type": "string"}, "description": "Alert state filter."},
          {"name": "severity", "in": "query", "schema": {"type": "string"}, "description": "Alert severity filter."},
          {"name": "rule_id", "in": "query", "schema": {"type": "string"}, "description": "Static analysis rule identifier filter."},
          {"name": "provider", "in": "query", "schema": {"type": "string"}, "description": "Provider filter."},
          {"name": "scope_id", "in": "query", "schema": {"type": "string"}, "description": "Ingestion scope id filter."},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Opaque pagination cursor from next_cursor."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}}
        ],
        "responses": {
          "200": {
            "description": "Bounded page of code scanning alerts",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Code scanning alert page emitted by readmodel.Handler.listCodeScanningAlerts.",
                  "properties": {
                    "alerts": {
                      "type": "array",
                      "description": "Metadata-only code scanning alert rows (CodeScanningAlertRow).",
                      "items": {
                        "type": "object",
                        "description": "One code scanning alert row.",
                        "properties": {
                          "scope_id": {"type": "string", "description": "Ingestion scope id."},
                          "provider": {"type": "string", "description": "Alert provider."},
                          "repository_id": {"type": "string", "description": "Canonical repository id."},
                          "repository_name": {"type": "string", "description": "Repository display name."},
                          "alert_key": {"type": "string", "description": "Stable alert key."},
                          "fact_id": {"type": "string", "description": "Source fact id."},
                          "provider_repository_id": {"type": "string", "description": "Provider repository identifier."},
                          "provider_alert_id": {"type": "string", "description": "Provider alert identifier."},
                          "provider_alert_number": {"type": "integer", "description": "Provider alert number."},
                          "state": {"type": "string", "description": "Provider alert state."},
                          "severity": {"type": "string", "description": "Alert severity."},
                          "rule_id": {"type": "string", "description": "Rule identifier."},
                          "rule_name": {"type": "string", "description": "Rule display name."},
                          "rule_severity": {"type": "string", "description": "Rule default severity."},
                          "cwes": {"type": "array", "items": {"type": "string"}, "description": "Associated CWE identifiers."},
                          "tool_name": {"type": "string", "description": "Analyzer tool name."},
                          "tool_version": {"type": "string", "description": "Analyzer tool version."},
                          "category": {"type": "string", "description": "Analysis category."},
                          "dismissed_reason": {"type": "string", "description": "Structured dismissal reason code."},
                          "file_path": {"type": "string", "description": "Repository-relative file path."},
                          "start_line": {"type": "integer", "description": "Start line number."},
                          "end_line": {"type": "integer", "description": "End line number."},
                          "commit_sha": {"type": "string", "description": "Commit SHA."},
                          "ref": {"type": "string", "description": "Git ref."},
                          "source_url": {"type": "string", "description": "Provider alert URL."},
                          "provider_created_at": {"type": "string", "description": "Provider alert creation timestamp."},
                          "provider_updated_at": {"type": "string", "description": "Provider alert update timestamp."},
                          "closed_at": {"type": "string", "description": "Alert close timestamp."},
                          "observed_at": {"type": "string", "description": "Fact observation timestamp."}
                        },
                        "required": ["scope_id", "provider", "repository_id", "alert_key", "observed_at"]
                      }
                    },
                    "count": {"type": "integer", "description": "Number of rows returned on this page."},
                    "limit": {"type": "integer", "description": "Requested page limit."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "next_cursor": {"type": "string", "description": "Opaque continuation cursor present when truncated is true."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical keyset cursor pagination metadata."}
                  },
                  "required": ["alerts", "count", "limit", "truncated"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "409": {"$ref": "#/components/responses/Conflict"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/supply-chain/secret-scanning/alerts": {
      "get": {
        "tags": ["supply-chain"],
        "summary": "List strictly metadata-only secret scanning alerts",
        "description": "Returns a bounded, cursor-paged page of strictly metadata-only secret scanning alerts backed by the security_scanning_alerts_current read model ordered by provider_updated_at DESC, alert_key ASC. Never returns raw secrets, matched snippets, SARIF messages, or free-text dismissal comments.",
        "operationId": "listSecretScanningAlerts",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "repository_id", "in": "query", "schema": {"type": "string"}, "description": "Canonical repository id or human repository selector."},
          {"name": "state", "in": "query", "schema": {"type": "string"}, "description": "Alert state filter."},
          {"name": "secret_type", "in": "query", "schema": {"type": "string"}, "description": "Detector pattern identifier filter (never a raw secret value)."},
          {"name": "validity", "in": "query", "schema": {"type": "string"}, "description": "Provider secret validity classification filter."},
          {"name": "resolution", "in": "query", "schema": {"type": "string"}, "description": "Structured resolution classification filter."},
          {"name": "provider", "in": "query", "schema": {"type": "string"}, "description": "Provider filter."},
          {"name": "scope_id", "in": "query", "schema": {"type": "string"}, "description": "Ingestion scope id filter."},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Opaque pagination cursor from next_cursor."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}}
        ],
        "responses": {
          "200": {
            "description": "Bounded page of strictly metadata-only secret scanning alerts",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Secret scanning alert page emitted by readmodel.Handler.listSecretScanningAlerts.",
                  "properties": {
                    "alerts": {
                      "type": "array",
                      "description": "Strictly metadata-only secret scanning alert rows (SecretScanningAlertRow).",
                      "items": {
                        "type": "object",
                        "description": "One metadata-only secret scanning alert row.",
                        "properties": {
                          "scope_id": {"type": "string", "description": "Ingestion scope id."},
                          "provider": {"type": "string", "description": "Alert provider."},
                          "repository_id": {"type": "string", "description": "Canonical repository id."},
                          "repository_name": {"type": "string", "description": "Repository display name."},
                          "alert_key": {"type": "string", "description": "Stable alert key."},
                          "fact_id": {"type": "string", "description": "Source fact id."},
                          "provider_repository_id": {"type": "string", "description": "Provider repository identifier."},
                          "provider_alert_id": {"type": "string", "description": "Provider alert identifier."},
                          "provider_alert_number": {"type": "integer", "description": "Provider alert number."},
                          "state": {"type": "string", "description": "Provider alert state."},
                          "secret_type": {"type": "string", "description": "Detector pattern identifier."},
                          "secret_type_display_name": {"type": "string", "description": "Human-readable detector pattern name."},
                          "validity": {"type": "string", "description": "Secret validity classification."},
                          "resolution": {"type": "string", "description": "Structured resolution code."},
                          "push_protection_bypassed": {"type": "boolean", "description": "Whether push protection was bypassed."},
                          "publicly_leaked": {"type": "boolean", "description": "Whether the secret was publicly leaked."},
                          "multi_repo": {"type": "boolean", "description": "Whether the alert spans multiple repositories."},
                          "location_type": {"type": "string", "description": "Location classification."},
                          "file_path": {"type": "string", "description": "Repository-relative file path."},
                          "start_line": {"type": "integer", "description": "Start line number."},
                          "end_line": {"type": "integer", "description": "End line number."},
                          "commit_sha": {"type": "string", "description": "Commit SHA."},
                          "ref": {"type": "string", "description": "Git ref."},
                          "source_url": {"type": "string", "description": "Provider alert URL."},
                          "provider_created_at": {"type": "string", "description": "Provider alert creation timestamp."},
                          "provider_updated_at": {"type": "string", "description": "Provider alert update timestamp."},
                          "closed_at": {"type": "string", "description": "Alert close timestamp."},
                          "observed_at": {"type": "string", "description": "Fact observation timestamp."}
                        },
                        "required": ["scope_id", "provider", "repository_id", "alert_key", "observed_at"]
                      }
                    },
                    "count": {"type": "integer", "description": "Number of rows returned on this page."},
                    "limit": {"type": "integer", "description": "Requested page limit."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "metadata_only": {"type": "boolean", "description": "Always true: guarantees no raw secrets, snippets, SARIF messages, or free-text dismissal comments are returned."},
                    "next_cursor": {"type": "string", "description": "Opaque continuation cursor present when truncated is true."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical keyset cursor pagination metadata."}
                  },
                  "required": ["alerts", "count", "limit", "truncated", "metadata_only"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "409": {"$ref": "#/components/responses/Conflict"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
`
