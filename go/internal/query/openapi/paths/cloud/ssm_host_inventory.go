// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

// SSMHostInventory documents the admitted SSM host inventory observation
// readback route. It serves committed SSMHostApplication and SSMHostPlatform
// observation nodes with the read-time capture status overlay
// (successful/partial/stale/unknown) derived from the active generation's
// admitted facts. The route is read-only, bounded, host-paged, and
// truth-labeled; it surfaces observations only and never synthesizes
// vulnerability, package-correlation, or supply-chain findings.
const SSMHostInventory = `
    "/api/v0/cloud/ssm-host-inventory": {
      "get": {
        "summary": "List SSM host inventory observations with capture status (bounded, filterable, host-paged)",
        "operationId": "listSSMHostInventory",
        "x-scoped-token-support": true,
        "description": "Reads committed SSMHostApplication/SSMHostPlatform observation nodes overlaid with the active generation's admitted aws_ssm_host_application/platform facts. Filterable by instance_id, account_id, region, and status (successful, partial, stale, unknown). local_lightweight and local_authoritative return unsupported_capability (the read joins graph observation nodes with admitted Postgres facts). Scoped tokens receive hosts intersected with the caller's granted repositories/ingestion scopes; a scoped caller with no grants receives an empty page without a query. A 503 means the freshness bounds are not configured on this API instance or a reader verdict is retryable; any other read failure answers 500 internal_error with a fixed message. No 5xx body carries backend error text.",
        "parameters": [
          {"name": "instance_id", "in": "query", "description": "Filter by the exact EC2 managed node instance id.", "schema": {"type": "string"}},
          {"name": "account_id", "in": "query", "description": "Filter by the exact AWS account id.", "schema": {"type": "string"}},
          {"name": "region", "in": "query", "description": "Filter by the exact AWS region.", "schema": {"type": "string"}},
          {"name": "status", "in": "query", "description": "Filter by read-time capture status: successful, partial, stale, or unknown. Applies after host paging, so a filtered page may be short.", "schema": {"type": "string", "enum": ["successful", "partial", "stale", "unknown"]}},
          {"name": "platform_name", "in": "query", "description": "Optional case-insensitive substring filter on host platform_name (for example, Ubuntu, Amazon Linux, CentOS). Evaluated before host paging over the bounded host scan window (up to 1000 hosts), keeping filtered pages full and cursors stable.", "schema": {"type": "string"}},
          {"name": "platform_version", "in": "query", "description": "Optional exact or prefix filter on host platform_version (for example, 20.04, 2023, 7). Evaluated before host paging over the bounded host scan window (up to 1000 hosts), keeping filtered pages full and cursors stable.", "schema": {"type": "string"}},
          {"name": "eol_only", "in": "query", "description": "When true, return only hosts whose observed OS platform is classified end-of-life. Evaluated before host paging over the bounded host scan window (up to 1000 hosts), keeping filtered pages full and cursors stable.", "schema": {"type": "boolean"}},
          {"name": "limit", "in": "query", "description": "Host page size.", "schema": {"type": "integer", "minimum": 1, "maximum": 100, "default": 10}},
          {"name": "cursor", "in": "query", "description": "Continuation cursor: non-negative integer host offset returned in next_cursor of the previous page.", "schema": {"type": "string"}}
        ],
        "responses": {
          "200": {
            "description": "Bounded SSM host inventory page ordered by partition, account, region, instance",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "hosts": {
                      "type": "array",
                      "description": "Page of SSM host views, emitted by query.ssmHostInventoryResponse from ssmHostInventoryReadModel.Hosts.",
                      "items": {
                        "type": "object",
                        "description": "One SSM host view. Owner: query.ssmHostInventoryResponse.",
                        "properties": {
                          "partition": {"type": "string", "description": "AWS partition of the managed node, emitted by query.ssmHostView.Partition."},
                          "account_id": {"type": "string", "description": "AWS account of the managed node, emitted by query.ssmHostView.AccountID."},
                          "region": {"type": "string", "description": "AWS region of the managed node, emitted by query.ssmHostView.Region."},
                          "instance_id": {"type": "string", "description": "EC2 managed node instance id, emitted by query.ssmHostView.InstanceID."},
                          "status": {"type": "string", "enum": ["successful", "partial", "stale", "unknown"], "description": "Read-time capture status overlaid from the active generation's admitted facts, emitted by query.ssmHostView.Status."},
                          "status_reason": {"type": "string", "description": "Machine-readable reason for a non-successful status, emitted by query.ssmHostView.StatusReason."},
                          "capture_time": {"type": "string", "description": "Observation capture time emitted by query.ssmHostView.CaptureTime."},
                          "scope_id": {"type": "string", "description": "Canonical ingestion scope of the host, emitted by query.ssmHostView.ScopeID."},
                          "generation_id": {"type": "string", "description": "Active generation the overlay was assessed against, emitted by query.ssmHostView.GenerationID."},
                          "applications": {
                            "type": "array",
                            "description": "Committed allowlisted application rows, capped per host with applications_truncated set when the cap bites. Emitted by query.ssmHostView.Applications via the ssm_host_inventory_overlay application projection.",
                            "items": {
                              "type": "object",
                            "description": "One allowlisted application row. Owner: ssm_host_inventory_overlay application projection.",
                              "properties": {
                                "uid": {"type": "string", "description": "Application row identity emitted by the ssm_host_inventory_overlay application projection."},
                                "name": {"type": "string", "description": "Application name emitted by the ssm_host_inventory_overlay application projection."},
                                "version": {"type": "string", "description": "Application version emitted by the ssm_host_inventory_overlay application projection."},
                                "release": {"type": "string", "description": "Application release emitted by the ssm_host_inventory_overlay application projection."},
                                "epoch": {"type": "string", "description": "Application epoch emitted by the ssm_host_inventory_overlay application projection."},
                                "package_id": {"type": "string", "description": "Application package identity emitted by the ssm_host_inventory_overlay application projection."},
                                "architecture": {"type": "string", "description": "Application architecture emitted by the ssm_host_inventory_overlay application projection."},
                                "capture_time": {"type": "string", "description": "Application capture time emitted by the ssm_host_inventory_overlay application projection."}
                              },
                              "required": ["uid"]
                            }
                          },
                          "applications_truncated": {"type": "boolean", "description": "True when the per-host application cap bit, emitted by query.ssmHostView.ApplicationsTruncated."},
                          "platforms": {
                            "type": "array",
                            "description": "Platform detail rows for the host, emitted by query.ssmHostView.Platforms via the ssm_host_inventory_overlay platform projection.",
                            "items": {
                              "type": "object",
                            "description": "One platform detail row. Owner: ssm_host_inventory_overlay platform projection.",
                              "properties": {
                                "uid": {"type": "string", "description": "Platform row identity emitted by the ssm_host_inventory_overlay platform projection."},
                                "source_type": {"type": "string", "description": "Platform source class emitted by the ssm_host_inventory_overlay platform projection."},
                                "platform_type": {"type": "string", "description": "Platform type emitted by the ssm_host_inventory_overlay platform projection."},
                                "platform_name": {"type": "string", "description": "Platform name emitted by the ssm_host_inventory_overlay platform projection."},
                                "platform_version": {"type": "string", "description": "Platform version emitted by the ssm_host_inventory_overlay platform projection."},
                                "capture_time": {"type": "string", "description": "Platform capture time emitted by the ssm_host_inventory_overlay platform projection."},
                                "observation_time": {"type": "string", "description": "Platform observation time emitted by the ssm_host_inventory_overlay platform projection."}
                              },
                              "required": ["uid"]
                            }
                          },
                          "eol_status": {"type": "string", "enum": ["eol", "support-ending", "supported", "unknown"], "description": "Deterministic OS end-of-life lifecycle status derived from observed platform_name and platform_version."},
                          "eol_date": {"type": "string", "description": "Known end-of-life date (YYYY-MM-DD) for the observed OS platform version when recognized."},
                          "facts_truncated": {"type": "boolean", "description": "True when admitted facts for this host were capped, emitted by query.ssmHostView.FactsTruncated."}
                        },
                        "required": ["partition", "account_id", "region", "instance_id", "status"]
                      }
                    },
                    "count": {"type": "integer", "description": "Number of hosts returned on this page, emitted by query.ssmHostInventoryResponse."},
                    "limit": {"type": "integer", "description": "Applied host page size limit, emitted by query.ssmHostInventoryResponse."},
                    "truncated": {"type": "boolean", "description": "True when additional hosts exist beyond this page, emitted by query.ssmHostInventoryResponse."},
                    "malformed_facts": {"type": "integer", "description": "Count of admitted facts skipped as undecodable for this page, emitted by query.ssmHostInventoryResponse from ssmHostInventoryReadModel.MalformedFacts."},
                    "next_cursor": {"type": "string", "description": "Continuation cursor: merged-universe host offset for the next page (empty when the universe is exhausted), emitted by query.ssmHostInventoryResponse from ssmHostInventoryReadModel.NextCursor."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by query.ssmHostInventoryResponse."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
    "/api/v0/cloud/ssm-host-inventory/summary": {
      "get": {
        "summary": "Summarize SSM host inventory OS/EOL counts with optional grouping",
        "operationId": "countSSMHostInventory",
        "x-scoped-token-support": true,
        "description": "Aggregates bounded SSM host inventory observations overlaid with active admitted facts and deterministic OS end-of-life classification. Filterable by instance_id, account_id, region, status, platform_name, platform_version, and eol_only, with optional group_by (platform_name|platform_version|account_id|region|status|eol_status). Empty scoped grants short-circuit with TruthBasisNoBackendRead and zero backend reads.",
        "parameters": [
          {"name": "instance_id", "in": "query", "description": "Exact EC2 managed node instance id filter.", "schema": {"type": "string"}},
          {"name": "account_id", "in": "query", "description": "Exact AWS account id filter.", "schema": {"type": "string"}},
          {"name": "region", "in": "query", "description": "Exact AWS region filter.", "schema": {"type": "string"}},
          {"name": "status", "in": "query", "description": "Read-time capture status filter.", "schema": {"type": "string", "enum": ["successful", "partial", "stale", "unknown"]}},
          {"name": "platform_name", "in": "query", "description": "Case-insensitive OS platform name substring filter.", "schema": {"type": "string"}},
          {"name": "platform_version", "in": "query", "description": "Exact or prefix OS platform version filter.", "schema": {"type": "string"}},
          {"name": "eol_only", "in": "query", "description": "When true, restrict counts to end-of-life OS hosts.", "schema": {"type": "boolean"}},
          {"name": "group_by", "in": "query", "description": "Optional grouping dimension.", "schema": {"type": "string", "enum": ["platform_name", "platform_version", "account_id", "region", "status", "eol_status"]}},
          {"name": "limit", "in": "query", "description": "Maximum grouped buckets returned (1-200, default 50).", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}},
          {"name": "offset", "in": "query", "description": "Zero-based grouped bucket offset (0-10000, default 0).", "schema": {"type": "integer", "minimum": 0, "maximum": 10000, "default": 0}}
        ],
        "responses": {
          "200": {
            "description": "Bounded SSM host inventory OS/EOL summary",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["total_hosts", "eol_hosts", "support_ending_hosts", "supported_hosts", "unknown_eol_hosts", "by_status", "groups", "count", "total_groups", "limit", "offset", "truncated", "pagination"],
                  "properties": {
                    "total_hosts": {"type": "integer", "description": "Total matching SSM managed hosts within the bounded summary scan."},
                    "eol_hosts": {"type": "integer", "description": "Matching hosts classified end-of-life."},
                    "support_ending_hosts": {"type": "integer", "description": "Matching hosts within 180 days of OS end-of-life."},
                    "supported_hosts": {"type": "integer", "description": "Matching hosts within OS support window."},
                    "unknown_eol_hosts": {"type": "integer", "description": "Matching hosts whose OS platform/version could not be classified."},
                    "by_status": {"type": "object", "description": "Host counts keyed by read-time capture status.", "additionalProperties": {"type": "integer"}},
                    "group_by": {"type": "string", "description": "Applied grouping dimension when supplied."},
                    "groups": {
                      "type": "array",
                      "description": "Deterministic grouped host rollup buckets ordered by host_count DESC, eol_host_count DESC, key ASC.",
                      "items": {
                        "type": "object",
                        "description": "One SSM host inventory rollup group.",
                        "required": ["key", "host_count", "eol_host_count"],
                        "properties": {
                          "key": {"type": "string", "description": "Group key value (UNKNOWN when absent)."},
                          "host_count": {"type": "integer", "description": "Hosts in this group."},
                          "eol_host_count": {"type": "integer", "description": "End-of-life OS hosts in this group."}
                        }
                      }
                    },
                    "count": {"type": "integer", "description": "Number of grouped buckets returned in groups on this page."},
                    "total_groups": {"type": "integer", "description": "Total distinct grouped buckets before pagination."},
                    "limit": {"type": "integer", "description": "Applied group limit."},
                    "offset": {"type": "integer", "description": "Applied zero-based grouped bucket offset."},
                    "truncated": {"type": "boolean", "description": "True when host scan cap or group limit truncated results."},
                    "next_offset": {"type": "integer", "description": "Zero-based grouped bucket offset for the next page when truncated across groups."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata for grouped summary buckets."},
                    "malformed_facts": {"type": "integer", "description": "Count of undecodable admitted facts skipped during evaluation."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },`
