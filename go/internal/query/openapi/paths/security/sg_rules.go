// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const sgRulesRoutes = `
    "/api/v0/cloud/security-groups/rules": {
      "get": {
        "tags": ["security"],
        "summary": "List structured AWS security-group rules with public-exposure classification",
        "description": "Queries materialized aws_ec2_security_group CloudResource nodes, SecurityGroupRule nodes, and CidrBlock/PrefixList/peer security-group endpoints anchored on the indexed cloud_resource_type property with scoped grant isolation. Private CIDRs are redacted; only public CIDRs are returned raw.",
        "operationId": "listSecurityGroupRules",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud account ID filter."},
          {"name": "region", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional cloud region filter."},
          {"name": "vpc_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional VPC ID filter resolved via the security-group-in-VPC edge."},
          {"name": "security_group_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional security group ID or UID filter."},
          {"name": "security_group_name", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional security group name filter."},
          {"name": "direction", "in": "query", "required": false, "schema": {"type": "string", "enum": ["ingress", "egress"]}, "description": "Optional rule direction filter."},
          {"name": "protocol", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 32}, "description": "Optional IP protocol filter."},
          {"name": "port", "in": "query", "required": false, "schema": {"type": "integer", "minimum": 0, "maximum": 65535}, "description": "Optional port matched against the rule port range or all-ports rules."},
          {"name": "peer_kind", "in": "query", "required": false, "schema": {"type": "string", "enum": ["cidr", "security_group", "prefix_list"]}, "description": "Optional peer kind filter."},
          {"name": "public_only", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "When true, return only publicly exposed CIDR rules."},
          {"name": "is_public", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "Optional public-exposure filter."},
          {"name": "exposure_class", "in": "query", "required": false, "schema": {"type": "string", "enum": ["public_any", "public_specific", "rfc1918", "link_local", "private_other", "unknown"]}, "description": "Optional CIDR exposure class filter."},
          {"name": "cidr_scope", "in": "query", "required": false, "schema": {"type": "string", "enum": ["public_any", "public_specific", "rfc1918", "link_local", "private_other", "unknown"]}, "description": "Alias for exposure_class."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}, "description": "Maximum rules returned per page (1-200, default 50)."},
          {"name": "cursor", "in": "query", "required": false, "schema": {"type": "string"}, "description": "Optional opaque keyset pagination cursor (next_cursor from a prior page)."}
        ],
        "responses": {
          "200": {
            "description": "Security-group rules page",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["rules", "count", "total_matched", "limit", "truncated", "filters"],
                  "properties": {
                    "rules": {"type": "array", "description": "Structured security-group rules in deterministic order.", "items": {"type": "object", "description": "One security-group rule and resolved peer.", "additionalProperties": true}},
                    "count": {"type": "integer", "description": "Number of rules returned on this page."},
                    "total_matched": {"type": "integer", "description": "Total matching rules across the bounded fetch window."},
                    "limit": {"type": "integer", "description": "Applied page limit."},
                    "next_cursor": {"type": "string", "description": "Next opaque keyset pagination cursor when truncated."},
                    "truncated": {"type": "boolean", "description": "True when additional matching rules exist or the fetch cap was hit."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical keyset cursor pagination metadata."},
                    "filters": {"type": "object", "description": "Echoed query filters.", "additionalProperties": true},
                    "scoped": {"type": "boolean", "description": "True for scoped-token responses."}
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
