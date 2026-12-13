// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const securityComputePostureRoutes = `
    "/api/v0/security/compute-posture/summary": {
      "get": {
        "tags": ["security"],
        "summary": "Summarize fleet compute vulnerability posture and OS EOL counts",
        "description": "Aggregates fleet compute vulnerability posture across EC2 instances, AMIs, and ECR container images backed by the cloud_vulnerability_posture_current read model with optional account environment joins against the cloud_account_metadata_current read model. Supports account_id, env, region, resource_type, platform, eol_only, exposure_tier, has_public_exploit, fix_available, image_digest, scan_status, and group_by (platform|account_id|env|resource_type|exposure_tier|eol_status). Empty scoped grants short-circuit with TruthBasisNoBackendRead and zero database reads.",
        "operationId": "countComputePosture",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud account ID filter."},
          {"name": "env", "in": "query", "required": false, "schema": {"type": "string", "enum": ["PROD", "NON-PROD", "UNKNOWN"]}, "description": "Optional account environment classification filter."},
          {"name": "region", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud region filter."},
          {"name": "resource_type", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional compute resource type filter."},
          {"name": "platform", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional OS platform filter."},
          {"name": "eol_only", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "When true, restrict to end-of-life OS resources."},
          {"name": "exposure_tier", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional internet exposure tier filter."},
          {"name": "has_public_exploit", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "When set, filter by whether resources have findings with public exploits."},
          {"name": "fix_available", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "When set, filter by whether resources have available patches/fixes."},
          {"name": "image_digest", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional OCI image sha256 digest filter."},
          {"name": "scan_status", "in": "query", "required": false, "schema": {"type": "string", "enum": ["ACTIVE", "INACTIVE", "UNSUPPORTED", "SUSPENDED", "TRUNCATED", "UNKNOWN"]}, "description": "Optional scanner coverage status filter."},
          {"name": "group_by", "in": "query", "required": false, "schema": {"type": "string", "enum": ["platform", "account_id", "env", "resource_type", "exposure_tier", "eol_status"]}, "description": "Optional rollup grouping dimension."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}, "description": "Maximum grouped buckets returned (1-200, default 50)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000}, "description": "Zero-based grouped bucket pagination offset (0-10000, default 0)."}
        ],
        "responses": {
          "200": {
            "description": "Fleet compute vulnerability posture totals and optional grouped rollup",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["totals", "groups", "limit", "truncated", "filters"],
                  "properties": {
                    "totals": {
                      "type": "object",
                      "description": "Aggregate resource and vulnerability counts across matching rows.",
                      "properties": {
                        "total_resources": {"type": "integer", "description": "Total matching compute resources."},
                        "eol_resources": {"type": "integer", "description": "Matching resources running an end-of-life OS."},
                        "with_public_exploit": {"type": "integer", "description": "Matching resources with at least one finding having a public exploit."},
                        "with_fix_available": {"type": "integer", "description": "Matching resources with at least one fixable finding."},
                        "critical_count": {"type": "integer", "description": "Sum of critical findings across matching resources."},
                        "high_count": {"type": "integer", "description": "Sum of high findings across matching resources."},
                        "medium_count": {"type": "integer", "description": "Sum of medium findings across matching resources."},
                        "low_count": {"type": "integer", "description": "Sum of low findings across matching resources."},
                        "informational_count": {"type": "integer", "description": "Sum of informational findings across matching resources."},
                        "total_findings_count": {"type": "integer", "description": "Sum of all active findings across matching resources."},
                        "public_exploit_count": {"type": "integer", "description": "Sum of findings with public exploits."},
                        "critical_with_exploit_and_fix_count": {"type": "integer", "description": "Sum of critical findings with both public exploit and available fix."},
                        "fix_os_update": {"type": "integer", "description": "Sum of findings remediable via OS package update."},
                        "fix_kernel_reboot": {"type": "integer", "description": "Sum of findings remediable via kernel update and reboot."},
                        "fix_app_dep": {"type": "integer", "description": "Sum of findings remediable via application dependency update."},
                        "no_fix_yet": {"type": "integer", "description": "Sum of findings with no vendor fix available yet."}
                      }
                    },
                    "group_by": {"type": "string", "description": "Applied grouping dimension when supplied."},
                    "groups": {
                      "type": "array",
                      "description": "Deterministic grouped posture rollup rows ordered by resource_count DESC, critical_count DESC, high_count DESC, key ASC.",
                      "items": {
                        "type": "object",
                        "description": "One grouped compute posture bucket.",
                        "required": ["key", "resource_count"],
                        "properties": {
                          "key": {"type": "string", "description": "Bucket value for group_by (UNKNOWN when unpopulated)."},
                          "resource_count": {"type": "integer", "description": "Resources in this bucket."},
                          "eol_resource_count": {"type": "integer", "description": "End-of-life OS resources in this bucket."},
                          "with_public_exploit_count": {"type": "integer", "description": "Resources with public exploits in this bucket."},
                          "with_fix_available_count": {"type": "integer", "description": "Resources with available fixes in this bucket."},
                          "critical_count": {"type": "integer", "description": "Critical findings in this bucket."},
                          "high_count": {"type": "integer", "description": "High findings in this bucket."},
                          "medium_count": {"type": "integer", "description": "Medium findings in this bucket."},
                          "low_count": {"type": "integer", "description": "Low findings in this bucket."},
                          "total_findings_count": {"type": "integer", "description": "Total findings in this bucket."},
                          "public_exploit_count": {"type": "integer", "description": "Public exploit findings in this bucket."},
                          "fix_os_update": {"type": "integer", "description": "OS update fix count in this bucket."},
                          "fix_kernel_reboot": {"type": "integer", "description": "Kernel reboot fix count in this bucket."},
                          "fix_app_dep": {"type": "integer", "description": "Application dependency fix count in this bucket."},
                          "no_fix_yet": {"type": "integer", "description": "Unfixable finding count in this bucket."}
                        }
                      }
                    },
                    "limit": {"type": "integer", "description": "Applied group limit."},
                    "offset": {"type": "integer", "description": "Applied zero-based group offset."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next zero-based group offset when truncated is true; null when complete or past the maximum offset."},
                    "truncated": {"type": "boolean", "description": "True when additional groups exist beyond limit."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset pagination metadata for grouped compute posture buckets."},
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
    "/api/v0/security/compute-posture": {
      "get": {
        "tags": ["security"],
        "summary": "List per-resource fleet compute vulnerability posture rows",
        "description": "Lists bounded per-resource vulnerability posture rows backed by the cloud_vulnerability_posture_current read model ordered deterministically by critical_count DESC, high_count DESC, resource_id ASC, enriched with cloud account alias/environment and optional ECR runtime exposure inheritance. Empty scoped grants short-circuit with TruthBasisNoBackendRead and zero database reads.",
        "operationId": "listComputePosture",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud account ID filter."},
          {"name": "env", "in": "query", "required": false, "schema": {"type": "string", "enum": ["PROD", "NON-PROD", "UNKNOWN"]}, "description": "Optional account environment classification filter."},
          {"name": "region", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud region filter."},
          {"name": "resource_type", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional compute resource type filter."},
          {"name": "platform", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional OS platform filter."},
          {"name": "eol_only", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "When true, restrict to end-of-life OS resources."},
          {"name": "exposure_tier", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional internet exposure tier filter."},
          {"name": "has_public_exploit", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "When set, filter by whether resources have public exploits."},
          {"name": "fix_available", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "When set, filter by whether resources have available fixes."},
          {"name": "image_digest", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional OCI image sha256 digest filter."},
          {"name": "scan_status", "in": "query", "required": false, "schema": {"type": "string", "enum": ["ACTIVE", "INACTIVE", "UNSUPPORTED", "SUSPENDED", "TRUNCATED", "UNKNOWN"]}, "description": "Optional scanner coverage status filter."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 25, "minimum": 1, "maximum": 100}, "description": "Maximum resources returned per page (1-100, default 25)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0}, "description": "Zero-based pagination offset."}
        ],
        "responses": {
          "200": {
            "description": "Bounded fleet compute vulnerability posture page",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["items", "count", "limit", "offset", "truncated", "pagination", "filters"],
                  "properties": {
                    "items": {
                      "type": "array",
                      "description": "Compute resource posture rows ordered by critical_count DESC, high_count DESC, resource_id ASC.",
                      "items": {
                        "type": "object",
                        "description": "One compute resource posture record.",
                        "required": ["provider", "source_service", "account_id", "region", "resource_type", "resource_id", "scan_status", "observed_at"],
                        "properties": {
                          "provider": {"type": "string", "description": "Cloud provider identifier."},
                          "source_service": {"type": "string", "description": "Vulnerability scanner source service."},
                          "account_id": {"type": "string", "description": "Cloud account ID."},
                          "account_alias": {"type": "string", "description": "Account alias enriched via the cloud_account_metadata_current read model."},
                          "env": {"type": "string", "description": "Account environment classification (PROD, NON-PROD, UNKNOWN)."},
                          "region": {"type": "string", "description": "Cloud region."},
                          "resource_type": {"type": "string", "description": "Compute resource type."},
                          "resource_id": {"type": "string", "description": "Resource identifier."},
                          "resource_arn": {"type": "string", "description": "Resource ARN when available."},
                          "image_digest": {"type": "string", "description": "Container image sha256 digest when applicable."},
                          "image_tags": {"type": "array", "description": "Container image tags.", "items": {"type": "string"}},
                          "repository_name": {"type": "string", "description": "Container repository name."},
                          "platform": {"type": "string", "description": "Operating system platform."},
                          "eol_status": {"type": "string", "description": "OS end-of-life status."},
                          "exposure_tier": {"type": "string", "description": "Internet exposure tier."},
                          "exposure_source": {"type": "string", "description": "Source of derived ECR runtime exposure when enriched."},
                          "open_internet_ports": {"type": "array", "description": "Observed open internet ports.", "items": {"type": "integer"}},
                          "scan_status": {"type": "string", "description": "Scanner coverage status."},
                          "scan_status_reason": {"type": "string", "description": "Optional scanner coverage detail."},
                          "truncated": {"type": "boolean", "description": "True when scanner findings for this resource were truncated."},
                          "critical_count": {"type": "integer", "description": "Active critical finding count."},
                          "high_count": {"type": "integer", "description": "Active high finding count."},
                          "medium_count": {"type": "integer", "description": "Active medium finding count."},
                          "low_count": {"type": "integer", "description": "Active low finding count."},
                          "informational_count": {"type": "integer", "description": "Active informational finding count."},
                          "total_findings_count": {"type": "integer", "description": "Total active finding count."},
                          "public_exploit_count": {"type": "integer", "description": "Findings with public exploit count."},
                          "critical_with_exploit_and_fix_count": {"type": "integer", "description": "Critical findings with both exploit and fix."},
                          "fix_os_update": {"type": "integer", "description": "Findings fixable via OS package update."},
                          "fix_kernel_reboot": {"type": "integer", "description": "Findings fixable via kernel reboot."},
                          "fix_app_dep": {"type": "integer", "description": "Findings fixable via application dependency update."},
                          "no_fix_yet": {"type": "integer", "description": "Findings with no vendor fix available."},
                          "last_scanned_at": {"type": "string", "format": "date-time", "description": "Timestamp of last vulnerability scan."},
                          "observed_at": {"type": "string", "format": "date-time", "description": "Timestamp when posture row was observed."}
                        }
                      }
                    },
                    "count": {"type": "integer", "description": "Number of posture rows returned on this page."},
                    "limit": {"type": "integer", "description": "Applied page limit."},
                    "offset": {"type": "integer", "description": "Applied pagination offset."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist or response byte budget trimmed trailing rows."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata naming count_compute_posture as suggested_rollup_tool."},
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
