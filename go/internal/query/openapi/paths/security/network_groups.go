// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const networkGroupsRoutes = `
    "/api/v0/security/network/security-groups": {
      "get": {
        "tags": ["security"],
        "summary": "List AWS EC2 security group ingress/egress posture and risk flags",
        "description": "Evaluates materialized aws_ec2_security_group CloudResource nodes, SecurityGroupRule nodes, CidrBlock/PrefixList/SecurityGroup endpoints, and ENI attachments with risk classification (public_non_web, public_all_egress, ssh, db_ports, unused) and expandable ingress/egress rules. Anchors on the indexed cloud_resource_type property with scoped grant isolation.",
        "operationId": "listSecurityGroupsPosture",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud account ID filter."},
          {"name": "region", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional cloud region filter."},
          {"name": "risk", "in": "query", "required": false, "schema": {"type": "string", "enum": ["public_non_web", "public_all_egress", "ssh", "db_ports", "unused"]}, "description": "Optional risk flag filter."},
          {"name": "q", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional case-insensitive substring search across security group name, resource_id, or UID."},
          {"name": "include_rules", "in": "query", "required": false, "schema": {"type": "boolean", "default": true}, "description": "Include expandable ingress_rules and egress_rules arrays (default true)."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 25, "minimum": 1, "maximum": 100}, "description": "Maximum security groups returned per page (1-100, default 25)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0}, "description": "Zero-based pagination offset."}
        ],
        "responses": {
          "200": {
            "description": "Security groups posture page",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["security_groups", "count", "total_matched", "limit", "offset", "truncated", "filters"],
                  "properties": {
                    "security_groups": {
                      "type": "array",
                      "description": "AWS EC2 security groups ordered by risk flag count and internet ingress exposure descending.",
                      "items": {
                        "type": "object",
                        "description": "Security group posture, ENI attachments, and expandable rules.",
                        "required": ["uid", "risk_flags", "ingress_rule_count", "egress_rule_count", "internet_ingress_count", "internet_egress_count", "attached_eni_count", "attachments"],
                        "properties": {
                          "uid": {"type": "string", "description": "Canonical CloudResource UID."},
                          "arn": {"type": "string", "description": "AWS security group ARN."},
                          "resource_id": {"type": "string", "description": "Security group ID (sg-*)."},
                          "name": {"type": "string", "description": "Security group name."},
                          "account_id": {"type": "string", "description": "AWS account ID."},
                          "account_name": {"type": "string", "description": "Hydrated AWS Organizations account display name when observed."},
                          "region": {"type": "string", "description": "AWS region."},
                          "risk_flags": {"type": "array", "description": "Active risk classifications (public_non_web, public_all_egress, ssh, db_ports, unused).", "items": {"type": "string"}},
                          "ingress_rule_count": {"type": "integer", "description": "Total materialized ingress rules."},
                          "egress_rule_count": {"type": "integer", "description": "Total materialized egress rules."},
                          "internet_ingress_count": {"type": "integer", "description": "Ingress rules allowing internet CIDRs."},
                          "internet_egress_count": {"type": "integer", "description": "Egress rules allowing internet CIDRs."},
                          "attached_eni_count": {"type": "integer", "description": "Count of attached network interfaces."},
                          "attachments": {
                            "type": "array",
                            "description": "Bounded list of attached ENIs and their target resources.",
                            "items": {
                              "type": "object",
                              "description": "One ENI attachment.",
                              "required": ["eni_uid"],
                              "properties": {
                                "eni_uid": {"type": "string", "description": "ENI CloudResource UID."},
                                "eni_id": {"type": "string", "description": "AWS ENI ID."},
                                "resource_uid": {"type": "string", "description": "Attached resource UID."},
                                "resource_id": {"type": "string", "description": "Attached resource ID."},
                                "resource_type": {"type": "string", "description": "Attached resource type."},
                                "resource_name": {"type": "string", "description": "Attached resource display name."}
                              }
                            }
                          },
                          "ingress_rules": {"type": "array", "description": "Expandable ingress rules when include_rules=true.", "items": {"type": "object", "description": "One security group ingress rule and resolved endpoint.", "additionalProperties": true}},
                          "egress_rules": {"type": "array", "description": "Expandable egress rules when include_rules=true.", "items": {"type": "object", "description": "One security group egress rule and resolved endpoint.", "additionalProperties": true}}
                        }
                      }
                    },
                    "count": {"type": "integer", "description": "Number of security groups returned on this page."},
                    "total_matched": {"type": "integer", "description": "Total matching security groups across the bounded fetch window."},
                    "limit": {"type": "integer", "description": "Applied page limit."},
                    "offset": {"type": "integer", "description": "Applied pagination offset."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next zero-based pagination offset when truncated is true; null when complete or past the maximum offset."},
                    "truncated": {"type": "boolean", "description": "True when additional matching security groups exist."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset pagination metadata for security group posture."},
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
