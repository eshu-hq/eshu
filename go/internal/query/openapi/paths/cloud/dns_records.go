// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

// DNSRecords documents the materialized multi-cloud DNS record readback route.
// It serves bounded, keyset-paginated active-generation rows from
// dns_records_current across AWS Route53 (raw), GCP Cloud DNS (fingerprinted),
// Azure DNS (fingerprinted), and Cloudflare DNS (raw or redacted), with optional
// exact target CloudResource UID and zone CloudResource UID resolution.
const DNSRecords = `
    "/api/v0/cloud/dns-records": {
      "get": {
        "summary": "List materialized multi-cloud DNS records (bounded, filterable, keyset-paginated)",
        "operationId": "listCloudDNSRecords",
        "x-scoped-token-support": true,
        "description": "Reads active-generation DNS records materialized into dns_records_current by DomainDNSRecordMaterialization. Filterable by provider, account_id, hosted_zone_id, hosted_zone_name, record_name, record_type, target, and owning_repo_id. local_lightweight returns unsupported_capability. Scoped tokens intersect rows with granted scopes and owning repositories; a scoped caller with empty grants receives an empty page without querying Postgres (TruthBasisNoBackendRead).",
        "parameters": [
          {"name": "provider", "in": "query", "description": "Filter by cloud provider: aws, gcp, azure, or cloudflare.", "schema": {"type": "string", "enum": ["aws", "gcp", "azure", "cloudflare"]}},
          {"name": "account_id", "in": "query", "description": "Filter by AWS or Cloudflare account id, GCP project id, or Azure subscription id.", "schema": {"type": "string"}},
          {"name": "hosted_zone_id", "in": "query", "description": "Filter by exact provider hosted or managed zone identifier.", "schema": {"type": "string"}},
          {"name": "hosted_zone_name", "in": "query", "description": "Filter by normalized hosted zone DNS name.", "schema": {"type": "string"}},
          {"name": "record_name", "in": "query", "description": "Filter by normalized record DNS name.", "schema": {"type": "string"}},
          {"name": "record_type", "in": "query", "description": "Filter by DNS record type (case-insensitive, e.g. A, AAAA, CNAME, TXT).", "schema": {"type": "string"}},
          {"name": "target", "in": "query", "description": "Filter by record target value, alias DNS name, or resolved target_cloud_resource_uid.", "schema": {"type": "string"}},
          {"name": "owning_repo_id", "in": "query", "description": "Filter by resolved owning repository identifier.", "schema": {"type": "string"}},
          {"name": "limit", "in": "query", "description": "Maximum number of records per page.", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}},
          {"name": "cursor", "in": "query", "description": "Opaque continuation cursor returned in next_cursor of the previous truncated page.", "schema": {"type": "string"}}
        ],
        "responses": {
          "200": {
            "description": "Bounded multi-cloud DNS records page ordered by normalized_record_name, record_type, hosted_zone_id, record_uid",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "records": {
                      "type": "array",
                      "description": "Page of materialized DNS record views emitted by clouddns.ListResponse.Records.",
                      "items": {
                        "type": "object",
                        "description": "One materialized DNS record row emitted by clouddns.Record.",
                        "properties": {
                          "record_uid": {"type": "string", "description": "Canonical deterministic DNS record UID emitted by clouddns.Record.RecordUID."},
                          "provider": {"type": "string", "enum": ["aws", "gcp", "azure", "cloudflare"], "description": "Cloud provider emitted by clouddns.Record.Provider."},
                          "scope_id": {"type": "string", "description": "Canonical ingestion scope ID emitted by clouddns.Record.ScopeID."},
                          "generation_id": {"type": "string", "description": "Active generation ID emitted by clouddns.Record.GenerationID."},
                          "account_id": {"type": "string", "description": "Provider account, project, or subscription ID emitted by clouddns.Record.AccountID."},
                          "region": {"type": "string", "description": "Cloud region emitted by clouddns.Record.Region."},
                          "hosted_zone_id": {"type": "string", "description": "Provider zone identifier emitted by clouddns.Record.HostedZoneID."},
                          "hosted_zone_name": {"type": "string", "description": "Provider zone DNS name emitted by clouddns.Record.HostedZoneName."},
                          "record_name": {"type": "string", "description": "Raw or fingerprinted DNS record name emitted by clouddns.Record.RecordName."},
                          "normalized_record_name": {"type": "string", "description": "Normalized DNS record name emitted by clouddns.Record.NormalizedRecordName."},
                          "record_type": {"type": "string", "description": "DNS record type emitted by clouddns.Record.RecordType."},
                          "ttl": {"type": "integer", "description": "Optional record TTL in seconds emitted by clouddns.Record.TTL."},
                          "targets": {"type": "array", "items": {"type": "string"}, "description": "Normalized or fingerprinted target values emitted by clouddns.Record.Targets."},
                          "alias_target_dns_name": {"type": "string", "description": "Optional alias target DNS name emitted by clouddns.Record.AliasTargetDNSName."},
                          "alias_target_hosted_zone_id": {"type": "string", "description": "Optional alias target hosted zone ID emitted by clouddns.Record.AliasTargetHostedZoneID."},
                          "target_cloud_resource_uid": {"type": "string", "description": "Exact uniquely resolved CloudResource target UID emitted by clouddns.Record.TargetCloudResourceUID; omitted when unresolved or ambiguous."},
                          "zone_cloud_resource_uid": {"type": "string", "description": "Exact resolved CloudResource zone UID emitted by clouddns.Record.ZoneCloudResourceUID."},
                          "is_fingerprinted": {"type": "boolean", "description": "True when GCP, Azure, or redacted Cloudflare collector payloads emitted HMAC fingerprints/redacted targets (target_redacted) rather than plaintext DNS names/targets, emitted by clouddns.Record.IsFingerprinted."},
                          "owning_repo_id": {"type": "string", "description": "Optional resolved owning repository ID emitted by clouddns.Record.OwningRepoID."},
                          "updated_at": {"type": "string", "format": "date-time", "description": "Row materialization timestamp emitted by clouddns.Record.UpdatedAt."}
                        },
                        "required": ["record_uid", "provider", "scope_id", "generation_id", "account_id", "hosted_zone_id", "record_name", "normalized_record_name", "record_type", "targets", "is_fingerprinted", "updated_at"]
                      }
                    },
                    "count": {"type": "integer", "description": "Number of records returned on this page emitted by clouddns.ListResponse.Count."},
                    "limit": {"type": "integer", "description": "Applied page size limit emitted by clouddns.ListResponse.Limit."},
                    "truncated": {"type": "boolean", "description": "True when additional rows match after this page emitted by clouddns.ListResponse.Truncated."},
                    "next_cursor": {"type": "string", "description": "Opaque keyset continuation cursor present when truncated is true, emitted by clouddns.ListResponse.NextCursor."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by clouddns.ListResponse.Pagination."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "501": {"description": "Capability unsupported by the active query profile"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
`
