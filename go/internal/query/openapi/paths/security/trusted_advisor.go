// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const securityTrustedAdvisorRoutes = `
    "/api/v0/security/trusted-advisor/checks/summary": {
      "get": {
        "tags": ["security"],
        "summary": "Summarize AWS Trusted Advisor checks and flagged resource totals",
        "description": "Aggregates current AWS Trusted Advisor checks backed by the cloud_trusted_advisor_checks_current read model with optional bounded group_by rollups (status|source|account_id|aws_service|category). Empty scoped grants short-circuit with TruthBasisNoBackendRead and zero database reads.",
        "operationId": "countTrustedAdvisorChecks",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional AWS account ID filter."},
          {"name": "check_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional Trusted Advisor check ID filter."},
          {"name": "status", "in": "query", "required": false, "schema": {"type": "string", "enum": ["ERROR", "WARNING", "OK"]}, "description": "Optional check status filter."},
          {"name": "source", "in": "query", "required": false, "schema": {"type": "string", "enum": ["ta_check", "security_hub", "rds", "well_architected", "compute_optimizer", "cost_optimization_hub", "other"]}, "description": "Optional recommendation source filter."},
          {"name": "aws_service", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional AWS service filter."},
          {"name": "category", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional Trusted Advisor category filter."},
          {"name": "group_by", "in": "query", "required": false, "schema": {"type": "string", "enum": ["status", "source", "account_id", "aws_service", "category"]}, "description": "Optional grouping dimension."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}, "description": "Maximum grouped buckets returned (1-200, default 50)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000}, "description": "Zero-based grouped bucket pagination offset (0-10000, default 0)."}
        ],
        "responses": {
          "200": {
            "description": "Trusted Advisor check summary totals and optional grouped rollup",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["summary", "groups", "limit", "truncated", "filters"],
                  "properties": {
                    "summary": {"type": "object", "description": "Aggregate check counts and affected resource counts.", "additionalProperties": true},
                    "group_by": {"type": "string", "description": "Applied grouping dimension when supplied."},
                    "groups": {"type": "array", "description": "Deterministic grouped check rollup buckets.", "items": {"type": "object", "description": "One grouped Trusted Advisor check summary bucket.", "additionalProperties": true}},
                    "limit": {"type": "integer", "description": "Applied group limit."},
                    "offset": {"type": "integer", "description": "Applied zero-based group offset."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next zero-based group offset when truncated is true; null when complete or past the maximum offset."},
                    "truncated": {"type": "boolean", "description": "True when additional groups exist beyond limit."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset pagination metadata for grouped Trusted Advisor check summary buckets."},
                    "filters": {"type": "object", "description": "Echoed query filters applied by the handler.", "additionalProperties": true},
                    "scoped": {"type": "boolean", "description": "True for scoped-token responses filtered by caller grants."}
                  }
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
    "/api/v0/security/trusted-advisor/checks": {
      "get": {
        "tags": ["security"],
        "summary": "List AWS Trusted Advisor checks",
        "description": "Lists bounded current AWS Trusted Advisor checks backed by the cloud_trusted_advisor_checks_current read model in deterministic order. Empty scoped grants short-circuit with TruthBasisNoBackendRead and zero database reads.",
        "operationId": "listTrustedAdvisorChecks",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional AWS account ID filter."},
          {"name": "check_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional Trusted Advisor check ID filter."},
          {"name": "status", "in": "query", "required": false, "schema": {"type": "string", "enum": ["ERROR", "WARNING", "OK"]}, "description": "Optional check status filter."},
          {"name": "source", "in": "query", "required": false, "schema": {"type": "string", "enum": ["ta_check", "security_hub", "rds", "well_architected", "compute_optimizer", "cost_optimization_hub", "other"]}, "description": "Optional recommendation source filter."},
          {"name": "aws_service", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional AWS service filter."},
          {"name": "category", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional Trusted Advisor category filter."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 25, "minimum": 1, "maximum": 100}, "description": "Maximum checks returned per page (1-100, default 25)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0}, "description": "Zero-based pagination offset."}
        ],
        "responses": {
          "200": {
            "description": "Bounded Trusted Advisor checks page",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["checks", "count", "limit", "offset", "truncated", "pagination", "filters"],
                  "properties": {
                    "checks": {"type": "array", "description": "Trusted Advisor check records in deterministic order.", "items": {"type": "object", "description": "One AWS Trusted Advisor check record.", "additionalProperties": true}},
                    "count": {"type": "integer", "description": "Number of checks returned on this page."},
                    "limit": {"type": "integer", "description": "Applied page limit."},
                    "offset": {"type": "integer", "description": "Applied pagination offset."},
                    "truncated": {"type": "boolean", "description": "True when more checks exist or response byte budget trimmed trailing rows."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata naming count_trusted_advisor_checks as suggested_rollup_tool."},
                    "filters": {"type": "object", "description": "Echoed query filters applied by the handler.", "additionalProperties": true},
                    "scoped": {"type": "boolean", "description": "True for scoped-token responses filtered by caller grants."}
                  }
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
    "/api/v0/security/trusted-advisor/resources": {
      "get": {
        "tags": ["security"],
        "summary": "List AWS Trusted Advisor flagged resources",
        "description": "Lists bounded current AWS Trusted Advisor flagged resources backed by the cloud_trusted_advisor_resources_current read model in deterministic order, omitting excluded resources unless include_excluded=true. Empty scoped grants short-circuit with TruthBasisNoBackendRead and zero database reads.",
        "operationId": "listTrustedAdvisorResources",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional AWS account ID filter."},
          {"name": "check_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional Trusted Advisor check ID filter."},
          {"name": "status", "in": "query", "required": false, "schema": {"type": "string", "enum": ["ERROR", "WARNING", "OK"]}, "description": "Optional flagged resource status filter."},
          {"name": "target_resource_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 256}, "description": "Optional target AWS resource ID filter."},
          {"name": "resource_arn", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 512}, "description": "Optional target AWS resource ARN filter."},
          {"name": "include_excluded", "in": "query", "required": false, "schema": {"type": "boolean", "default": false}, "description": "When true, include resources marked excluded in Trusted Advisor."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 25, "minimum": 1, "maximum": 100}, "description": "Maximum resources returned per page (1-100, default 25)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0}, "description": "Zero-based pagination offset."}
        ],
        "responses": {
          "200": {
            "description": "Bounded Trusted Advisor flagged resources page",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["resources", "count", "limit", "offset", "truncated", "pagination", "filters"],
                  "properties": {
                    "resources": {"type": "array", "description": "Flagged Trusted Advisor resources in deterministic order.", "items": {"type": "object", "description": "One flagged AWS Trusted Advisor resource record.", "additionalProperties": true}},
                    "count": {"type": "integer", "description": "Number of resources returned on this page."},
                    "limit": {"type": "integer", "description": "Applied page limit."},
                    "offset": {"type": "integer", "description": "Applied pagination offset."},
                    "truncated": {"type": "boolean", "description": "True when more resources exist or response byte budget trimmed trailing rows."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata naming count_trusted_advisor_checks as suggested_rollup_tool."},
                    "filters": {"type": "object", "description": "Echoed query filters applied by the handler.", "additionalProperties": true},
                    "scoped": {"type": "boolean", "description": "True for scoped-token responses filtered by caller grants."}
                  }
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
