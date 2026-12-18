// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

// RunsAndDeployments documents the two migration 497 CI/CD current-state
// read-model routes:
//   - GET /api/v0/ci-cd/runs
//   - GET /api/v0/ci-cd/deployments
const RunsAndDeployments = `
    "/api/v0/ci-cd/runs": {
      "get": {
        "tags": ["ci-cd"],
        "summary": "List current-state CI/CD runs",
        "description": "Returns a bounded, cursor-paged page of CI/CD workflow runs from the indexed cicd_runs_current read model ordered by started_at DESC, scope_id, provider, run_id, run_attempt.",
        "operationId": "listCICDRuns",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "repository_id", "in": "query", "schema": {"type": "string"}, "description": "Canonical repository id or human repository selector."},
          {"name": "workflow_name", "in": "query", "schema": {"type": "string"}, "description": "CI/CD workflow name filter."},
          {"name": "commit_sha", "in": "query", "schema": {"type": "string"}, "description": "Commit SHA filter."},
          {"name": "branch", "in": "query", "schema": {"type": "string"}, "description": "Git branch filter."},
          {"name": "environment", "in": "query", "schema": {"type": "string"}, "description": "Declared CI environment filter."},
          {"name": "status", "in": "query", "schema": {"type": "string"}, "description": "Run status filter."},
          {"name": "provider", "in": "query", "schema": {"type": "string"}, "description": "CI/CD provider filter."},
          {"name": "scope_id", "in": "query", "schema": {"type": "string"}, "description": "Ingestion scope id filter."},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Opaque pagination cursor from next_cursor."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}}
        ],
        "responses": {
          "200": {
            "description": "Bounded page of CI/CD runs",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "CI/CD runs page emitted by cicd.Handler.listRuns.",
                  "properties": {
                    "runs": {
                      "type": "array",
                      "description": "Current-state CI/CD run rows (RunRow).",
                      "items": {
                        "type": "object",
                        "description": "One cicd_runs_current row.",
                        "properties": {
                          "scope_id": {"type": "string", "description": "Ingestion scope id."},
                          "provider": {"type": "string", "description": "CI/CD provider."},
                          "run_id": {"type": "string", "description": "Provider run id."},
                          "run_attempt": {"type": "string", "description": "Provider run attempt."},
                          "fact_id": {"type": "string", "description": "Source fact id."},
                          "run_number": {"type": "string", "description": "Provider run number."},
                          "repository_id": {"type": "string", "description": "Canonical repository id."},
                          "provider_repository_id": {"type": "string", "description": "Provider repository id."},
                          "workflow_name": {"type": "string", "description": "Workflow name."},
                          "workflow_id": {"type": "string", "description": "Workflow id."},
                          "workflow_path": {"type": "string", "description": "Workflow file path."},
                          "event": {"type": "string", "description": "Triggering event."},
                          "status": {"type": "string", "description": "Run status."},
                          "result": {"type": "string", "description": "Run conclusion/result."},
                          "branch": {"type": "string", "description": "Git branch."},
                          "commit_sha": {"type": "string", "description": "Commit SHA."},
                          "environment": {"type": "string", "description": "Declared environment."},
                          "actor": {"type": "string", "description": "Run actor."},
                          "triggering_actor": {"type": "string", "description": "Triggering actor."},
                          "url": {"type": "string", "description": "Provider run URL."},
                          "started_at": {"type": "string", "description": "Run start timestamp."},
                          "provider_updated_at": {"type": "string", "description": "Provider update timestamp."},
                          "observed_at": {"type": "string", "description": "Fact observation timestamp."}
                        },
                        "required": ["scope_id", "provider", "run_id", "run_attempt", "observed_at"]
                      }
                    },
                    "count": {"type": "integer", "description": "Number of rows returned on this page."},
                    "limit": {"type": "integer", "description": "Requested page limit."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "next_cursor": {"type": "string", "description": "Opaque continuation cursor present when truncated is true."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical keyset cursor pagination metadata."},
                    "collector_readiness": {"$ref": "#/components/schemas/CollectorReadinessEnvelope", "description": "Collector readiness envelope for the ci_cd_run collector, attached by the runs list handler when the readiness probe is wired."}
                  },
                  "required": ["runs", "count", "limit", "truncated"]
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
    "/api/v0/ci-cd/deployments": {
      "get": {
        "tags": ["ci-cd"],
        "summary": "List current-state CI/CD deployments",
        "description": "Returns a bounded, cursor-paged page of CI/CD deployments from the indexed cicd_deployments_current read model ordered by provider_created_at DESC, scope_id, provider, deployment_id. Rows are provider Deployments API objects only; workflows that deploy through a CLI step without a provider environment appear only in GET /api/v0/ci-cd/runs. An empty first page anchored by repository_id or scope_id carries deployment_coverage and, when workflow runs exist, a list_ci_cd_runs recommended_next_calls entry.",
        "operationId": "listCICDDeployments",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "repository_id", "in": "query", "schema": {"type": "string"}, "description": "Canonical repository id or human repository selector."},
          {"name": "environment", "in": "query", "schema": {"type": "string"}, "description": "Target deployment environment filter."},
          {"name": "commit_sha", "in": "query", "schema": {"type": "string"}, "description": "Deployed commit SHA filter."},
          {"name": "branch", "in": "query", "schema": {"type": "string"}, "description": "Deployed branch/ref filter."},
          {"name": "status", "in": "query", "schema": {"type": "string"}, "description": "Deployment status filter."},
          {"name": "provider", "in": "query", "schema": {"type": "string"}, "description": "CI/CD provider filter."},
          {"name": "scope_id", "in": "query", "schema": {"type": "string"}, "description": "Ingestion scope id filter."},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Opaque pagination cursor from next_cursor."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}}
        ],
        "responses": {
          "200": {
            "description": "Bounded page of CI/CD deployments",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "CI/CD deployments page emitted by cicd.Handler.listDeployments.",
                  "properties": {
                    "deployments": {
                      "type": "array",
                      "description": "Current-state CI/CD deployment rows (DeploymentRow).",
                      "items": {
                        "type": "object",
                        "description": "One cicd_deployments_current row.",
                        "properties": {
                          "scope_id": {"type": "string", "description": "Ingestion scope id."},
                          "provider": {"type": "string", "description": "CI/CD provider."},
                          "deployment_id": {"type": "string", "description": "Provider deployment id."},
                          "fact_id": {"type": "string", "description": "Source fact id."},
                          "repository_id": {"type": "string", "description": "Canonical repository id."},
                          "environment": {"type": "string", "description": "Normalized deployment environment."},
                          "original_environment": {"type": "string", "description": "Original provider environment name."},
                          "commit_sha": {"type": "string", "description": "Deployed commit SHA."},
                          "branch": {"type": "string", "description": "Deployed ref/branch."},
                          "task": {"type": "string", "description": "Deployment task name."},
                          "status": {"type": "string", "description": "Latest deployment status."},
                          "status_id": {"type": "string", "description": "Latest deployment status id."},
                          "production_environment": {"type": "boolean", "description": "Whether the environment is flagged as production."},
                          "transient_environment": {"type": "boolean", "description": "Whether the environment is transient."},
                          "environment_url": {"type": "string", "description": "Environment URL."},
                          "log_url": {"type": "string", "description": "Deployment log URL."},
                          "provider_created_at": {"type": "string", "description": "Provider creation timestamp."},
                          "provider_updated_at": {"type": "string", "description": "Provider update timestamp."},
                          "observed_at": {"type": "string", "description": "Fact observation timestamp."}
                        },
                        "required": ["scope_id", "provider", "deployment_id", "observed_at"]
                      }
                    },
                    "count": {"type": "integer", "description": "Number of rows returned on this page."},
                    "limit": {"type": "integer", "description": "Requested page limit."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "next_cursor": {"type": "string", "description": "Opaque continuation cursor present when truncated is true."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical keyset cursor pagination metadata."},
                    "collector_readiness": {"$ref": "#/components/schemas/CollectorReadinessEnvelope", "description": "Collector readiness envelope for the ci_cd_run collector, attached by the deployments list handler when the readiness probe is wired."},
                    "deployment_coverage": {
                      "type": "object",
                      "description": "Present only on an empty first page anchored by repository_id or scope_id. Explains that cicd_deployments_current holds provider Deployments API objects only, whether the anchor has workflow runs in cicd_runs_current, and which active ci.warning facts report omitted deployment evidence.",
                      "properties": {
                        "status": {"type": "string", "enum": ["checked", "unavailable"], "description": "checked when the coverage probe ran; unavailable when it failed, in which case no runs or warnings claim is made."},
                        "source": {"type": "string", "enum": ["provider_deployments_api"], "description": "The evidence source cicd_deployments_current covers."},
                        "workflow_runs_observed": {"type": "boolean", "description": "Whether cicd_runs_current holds workflow runs for the anchor within the caller grant. Omitted when status is unavailable."},
                        "warnings": {
                          "type": "array",
                          "description": "Active ci.warning facts (deployment_permission_denied, deployments_truncated) for the scopes of the anchor's workflow runs.",
                          "items": {
                            "type": "object",
                            "description": "One active collector warning about omitted deployment evidence.",
                            "properties": {
                              "scope_id": {"type": "string", "description": "Collector scope the warning belongs to."},
                              "reason": {"type": "string", "description": "Warning reason, for example deployment_permission_denied."},
                              "message": {"type": "string", "description": "Redacted collector warning message."},
                              "observed_at": {"type": "string", "description": "Warning fact observation timestamp."}
                            },
                            "required": ["scope_id", "reason", "observed_at"]
                          }
                        },
                        "reason": {"type": "string", "description": "Plain-language explanation of what the empty page does and does not prove."}
                      },
                      "required": ["status", "source", "warnings", "reason"]
                    },
                    "recommended_next_calls": {
                      "type": "array",
                      "description": "Follow-up calls emitted with deployment_coverage when the anchor has workflow runs: list_ci_cd_runs with the same repository_id/scope_id.",
                      "items": {
                        "type": "object",
                        "description": "One follow-up tool call.",
                        "properties": {
                          "tool": {"type": "string", "description": "MCP tool name."},
                          "reason": {"type": "string", "description": "Why the call is recommended."},
                          "arguments": {"type": "object", "description": "Tool arguments.", "additionalProperties": {}}
                        },
                        "required": ["tool", "reason", "arguments"]
                      }
                    }
                  },
                  "required": ["deployments", "count", "limit", "truncated"]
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
