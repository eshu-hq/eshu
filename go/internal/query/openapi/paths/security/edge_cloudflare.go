// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const edgeCloudflareRoutes = `
    "/api/v0/security/edge/cloudflare": {
      "get": {
        "tags": ["security"],
        "summary": "List Cloudflare edge DNS, WAF, Access app, and origin-bypass posture",
        "description": "Reads materialized Cloudflare CloudResource nodes (DNS records, zones, WAF rulesets, and Access apps), exposing proxied state, origin_bypass_state, origin_bypass_risk, origin_bypass_reason, matched_origin_uid, and downstream toxic host count via EXPOSED_VIA and ToxicCombinationFinding joins. Anchors on the indexed cloud_resource_type property with scoped grant isolation.",
        "operationId": "listCloudflareEdgePosture",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional Cloudflare account ID filter."},
          {"name": "proxied", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "Optional filter on Cloudflare DNS record proxied state."},
          {"name": "origin_bypass_risk", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "Optional filter on origin_bypass_risk boolean."},
          {"name": "origin_bypass_state", "in": "query", "required": false, "schema": {"type": "string", "enum": ["bypass_risk", "protected", "unknown"]}, "description": "Optional filter on origin_bypass_state."},
          {"name": "q", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional case-insensitive substring search on DNS record name, resource_id, or UID."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 25, "minimum": 1, "maximum": 100}, "description": "Maximum records returned per page for the active section (1-100, default 25)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000}, "description": "Zero-based pagination offset for dns_records or the selected section."},
          {"name": "section", "in": "query", "required": false, "schema": {"type": "string", "enum": ["all", "dns_records", "zones", "waf_rulesets", "access_apps"], "default": "all"}, "description": "Target Cloudflare inventory section to paginate with limit and offset (default all)."},
          {"name": "zones_offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000}, "description": "Optional independent zero-based offset for zones."},
          {"name": "waf_rulesets_offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000}, "description": "Optional independent zero-based offset for waf_rulesets."},
          {"name": "access_apps_offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000}, "description": "Optional independent zero-based offset for access_apps."}
        ],
        "responses": {
          "200": {
            "description": "Cloudflare edge and origin-bypass posture page",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["dns_records", "zones", "waf_rulesets", "access_apps", "summary", "count", "limit", "offset", "truncated", "filters"],
                  "properties": {
                    "dns_records": {
                      "type": "array",
                      "description": "Cloudflare DNS records with origin-bypass posture and downstream toxic host count.",
                      "items": {
                        "type": "object",
                        "description": "One Cloudflare DNS record posture entry.",
                        "required": ["uid", "proxied", "origin_bypass_risk", "downstream_toxic_host_count"],
                        "properties": {
                          "uid": {"type": "string", "description": "Canonical CloudResource UID."},
                          "resource_id": {"type": "string", "description": "Cloudflare DNS record ID."},
                          "name": {"type": "string", "description": "DNS record hostname."},
                          "account_id": {"type": "string", "description": "Cloudflare account ID."},
                          "state": {"type": "string", "description": "Resource state."},
                          "proxied": {"type": "boolean", "description": "True when traffic is proxied through Cloudflare edge."},
                          "origin_bypass_state": {"type": "string", "description": "Origin bypass evaluation state (bypass_risk, protected, unknown)."},
                          "origin_bypass_risk": {"type": "boolean", "description": "True when the origin can be bypassed directly over the internet."},
                          "origin_bypass_reason": {"type": "string", "description": "Machine-readable explanation of the origin bypass evaluation."},
                          "matched_origin_uid": {"type": "string", "description": "Matched downstream cloud origin CloudResource UID."},
                          "downstream_toxic_host_count": {"type": "integer", "description": "Distinct downstream toxic hosts reachable behind this matched origin."}
                        }
                      }
                    },
                    "zones": {"type": "array", "description": "Observed Cloudflare zones.", "items": {"type": "object", "description": "One observed Cloudflare zone resource.", "additionalProperties": true}},
                    "waf_rulesets": {
                      "type": "array",
                      "description": "Observed Cloudflare WAF rulesets with zone/phase/rule detail hydrated from the scope-admitted CloudResource node (stamped by the reducer from the active cloudflare_waf_ruleset fact named by source_fact_id).",
                      "items": {
                        "type": "object",
                        "description": "One observed Cloudflare WAF ruleset resource.",
                        "properties": {
                          "uid": {"type": "string", "description": "Canonical CloudResource UID."},
                          "resource_id": {"type": "string", "description": "Cloudflare ruleset ID."},
                          "resource_type": {"type": "string", "description": "cloudflare_waf_ruleset."},
                          "name": {"type": "string", "description": "Ruleset display name."},
                          "account_id": {"type": "string", "description": "Cloudflare account ID."},
                          "state": {"type": "string", "description": "Ruleset state (enabled, disabled, or phase when no toggle was reported)."},
                          "source_fact_id": {"type": "string", "description": "Active cloudflare_waf_ruleset fact that materialized this node."},
                          "zone_id": {"type": "string", "description": "Parent zone ID for zone-scoped rulesets."},
                          "zone_name": {"type": "string", "description": "Parent zone (domain) name for zone-scoped rulesets."},
                          "zone_uid": {"type": "string", "description": "Parent cloudflare_zone CloudResource UID (IN_ZONE target)."},
                          "phase": {"type": "string", "description": "Cloudflare ruleset execution phase, for example http_request_firewall_managed or http_ratelimit."},
                          "kind": {"type": "string", "description": "Cloudflare ruleset kind, for example zone, managed, or custom."},
                          "rule_count": {"type": "integer", "description": "Total rules in the ruleset when the collector fact reported it."},
                          "enabled_rule_count": {"type": "integer", "description": "Enabled rules in the ruleset when the collector fact reported it."},
                          "action_counts": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Rule counts keyed by Cloudflare rule action."},
                          "managed_ruleset_refs": {"type": "array", "items": {"type": "string"}, "description": "Managed ruleset identifiers executed by rules in this ruleset."},
                          "rule_summaries": {
                            "type": "array",
                            "description": "Bounded per-rule summaries (capped at 64 rules per ruleset); raw rule expressions are never served, only the collector-retained expression_fingerprint.",
                            "items": {
                              "type": "object",
                              "description": "One rule summary inside the WAF ruleset.",
                              "required": ["rule_id", "action", "enabled"],
                              "properties": {
                                "rule_id": {"type": "string", "description": "Cloudflare rule identifier within the ruleset."},
                                "ref": {"type": "string", "description": "Stable rule reference string when reported."},
                                "action": {"type": "string", "description": "Cloudflare rule action, for example block, log, or execute."},
                                "enabled": {"type": "boolean", "description": "True when the rule is active."},
                                "description": {"type": "string", "description": "Human-readable rule description when reported."},
                                "category": {"type": "string", "description": "Rule category or managed group label when reported."},
                                "expression_fingerprint": {"type": "string", "description": "Opaque hash of the rule filter expression; the raw expression is never served."}
                              }
                            }
                          },
                          "rule_summaries_truncated": {"type": "boolean", "description": "True when rule_summaries were capped at 64 rules (see rule_count for total rules)."}
                        }
                      }
                    },
                    "access_apps": {"type": "array", "description": "Observed Cloudflare Access applications.", "items": {"type": "object", "description": "One observed Cloudflare Access application resource.", "additionalProperties": true}},
                    "summary": {
                      "type": "object",
                      "description": "Aggregate Cloudflare edge posture counts.",
                      "required": ["total_dns_records", "proxied_records", "origin_bypass_risks", "protected_records", "zones_count", "waf_rulesets_count", "access_apps_count", "downstream_toxic_hosts"],
                      "properties": {
                        "total_dns_records": {"type": "integer", "description": "Total matching DNS records."},
                        "proxied_records": {"type": "integer", "description": "Matching proxied DNS records."},
                        "origin_bypass_risks": {"type": "integer", "description": "Matching DNS records with origin_bypass_risk=true."},
                        "protected_records": {"type": "integer", "description": "Matching DNS records with origin_bypass_state=protected."},
                        "zones_count": {"type": "integer", "description": "Observed Cloudflare zones."},
                        "waf_rulesets_count": {"type": "integer", "description": "Observed Cloudflare WAF rulesets."},
                        "access_apps_count": {"type": "integer", "description": "Observed Cloudflare Access applications."},
                        "downstream_toxic_hosts": {"type": "integer", "description": "Distinct toxic hosts exposed behind matched origins on this page."}
                      }
                    },
                    "count": {"type": "integer", "description": "Number of DNS records returned on this page."},
                    "limit": {"type": "integer", "description": "Applied page limit."},
                    "offset": {"type": "integer", "description": "Applied pagination offset for the primary/selected section."},
                    "next_offset": {"type": "integer", "description": "Next zero-based pagination offset for the primary/selected section when truncated is true."},
                    "truncated": {"type": "boolean", "description": "True when additional records exist beyond this page for the primary/selected section."},
                    "section": {"type": "string", "enum": ["all", "dns_records", "zones", "waf_rulesets", "access_apps"], "description": "Echoed active pagination section when supplied."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset pagination metadata for the primary/selected section."},
                    "section_pagination": {
                      "type": "object",
                      "description": "Per-section pagination metadata for dns_records, zones, waf_rulesets, and access_apps.",
                      "additionalProperties": {
                        "type": "object",
                        "description": "Pagination state for one Cloudflare inventory section.",
                        "required": ["count", "limit", "offset", "truncated", "pagination"],
                        "properties": {
                          "count": {"type": "integer", "description": "Items returned in this section."},
                          "limit": {"type": "integer", "description": "Applied section page limit."},
                          "offset": {"type": "integer", "description": "Applied section offset."},
                          "next_offset": {"type": "integer", "description": "Next section offset when truncated is true."},
                          "truncated": {"type": "boolean", "description": "True when additional items exist in this section."},
                          "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset pagination metadata for this section."}
                        }
                      }
                    },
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
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"}
        }
      }
    },
`
