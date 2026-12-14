// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

// Documentation is the OpenAPI path fragment for the documentation reads.
// openapi.Spec concatenates it after Routes in the published document.
const Documentation = `
    "/api/v0/documentation/facts": {
      "get": {
        "tags": ["documentation"],
        "summary": "List collected documentation facts",
        "description": "Lists source-neutral documentation facts collected from systems such as Confluence. The route is bounded by limit/cursor and requires a scope, target, or source/document/section anchor. A 503 with Retry-After means a transient condition that is safe to retry: the documentation facts read hit a stale or timed-out PostgreSQL reader; this route has no configuration 503, so every 503 it answers carries Retry-After. No 5xx body carries backend error text. A reader-verdict 503 names capability documentation_facts.list in its error envelope.",
        "operationId": "listDocumentationFacts",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "fact_kind", "in": "query", "schema": {"type": "string", "enum": ["source", "document", "section", "link", "entity_mention", "claim_candidate", "semantic_observation", "documentation_observation", "semantic_documentation_observation", "documentation_source", "documentation_document", "documentation_section", "documentation_link", "documentation_entity_mention", "documentation_claim_candidate", "semantic.documentation_observation"]}},
          {"name": "scope_id", "in": "query", "schema": {"type": "string"}, "description": "Persisted documentation collector scope identifier"},
          {"name": "generation_id", "in": "query", "schema": {"type": "string"}, "description": "Persisted documentation collector generation identifier. When omitted, the read is bound to the active generation of the scope (of each scope, for anchor-only reads), so superseded generations are not returned as current facts. When set, that exact generation is read even if it is superseded; generation_binding and truth.freshness label it. generation_id alone is not an anchor."},
          {"name": "repo", "in": "query", "schema": {"type": "string"}, "description": "Repository target reference to match in documentation mention, claim, or finding payload refs"},
          {"name": "target_kind", "in": "query", "schema": {"type": "string"}, "description": "Target reference kind such as repository or service"},
          {"name": "target_id", "in": "query", "schema": {"type": "string"}, "description": "Canonical target reference id to match in documentation payload refs"},
          {"name": "service_id", "in": "query", "schema": {"type": "string"}, "description": "Service target reference id; shorthand for target_kind=service and target_id=<service_id>"},
          {"name": "source_id", "in": "query", "schema": {"type": "string"}},
          {"name": "document_id", "in": "query", "schema": {"type": "string"}},
          {"name": "section_id", "in": "query", "schema": {"type": "string"}},
          {"name": "source_system", "in": "query", "schema": {"type": "string"}, "description": "Optional documentation source system filter (for example confluence or git)."},
          {"name": "space_key", "in": "query", "schema": {"type": "string"}, "description": "Optional Confluence or documentation space key filter."},
          {"name": "document_class", "in": "query", "schema": {"type": "string"}, "description": "Optional documentation class filter (for example runbook, adr, architecture)."},
          {"name": "q", "in": "query", "schema": {"type": "string"}, "description": "Case-insensitive search over source display name, document title, section heading, section content, and documentation link target URI"},
          {"name": "updated_since", "in": "query", "schema": {"type": "string", "format": "date-time"}},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Non-negative integer offset returned as next_cursor. The cursor names no generation, so a cursor issued before a new generation activates pages over the newer active generation and can repeat or skip a row at the page boundary."}
        ],
        "responses": {
          "200": {
            "description": "Collected documentation facts",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "facts": {
                      "type": "array",
                      "description": "Documentation fact rows in the page. Owner: query.documentationFactsResponse.",
                      "items": {
                        "type": "object",
                        "description": "One documentation fact row. Owner: query.documentationFactsResponse over the Postgres documentation read model.",
                        "properties": {
                          "fact_id": {"type": "string", "description": "Durable fact identifier. Owner: query.documentationFactsResponse."},
                          "fact_kind": {"type": "string", "description": "Durable fact kind. Owner: query.documentationFactsResponse."},
                          "scope_id": {"type": "string", "description": "Scope the fact was observed in. Owner: query.documentationFactsResponse."},
                          "generation_id": {"type": "string", "description": "Generation the fact was observed at. Owner: query.documentationFactsResponse."},
                          "source_system": {"type": "string", "description": "Source system behind the fact. Owner: query.documentationFactsResponse."},
                          "source_uri": {"type": "string", "description": "Source URI behind the fact. Owner: query.documentationFactsResponse."},
                          "source_record_id": {"type": "string", "description": "Source record id behind the fact. Owner: query.documentationFactsResponse."},
                          "observed_at": {"type": "string", "format": "date-time", "description": "When the fact was observed. Owner: query.documentationFactsResponse."},
                          "payload": {"type": "object", "additionalProperties": true, "description": "Raw fact_records.payload surfaced verbatim; keys dispatch on fact_kind (source, document, section, link, entity_mention, claim_candidate, semantic_observation, documentation_observation, semantic_documentation_observation, and the documentation_* aliases). Owner: the Postgres documentation read model via query.documentationFactsResponse."}
                        },
                        "required": ["fact_id", "fact_kind", "scope_id", "generation_id", "source_system", "observed_at", "payload"]
                      }
                    },
                    "count": {"type": "integer", "description": "Number of facts returned in this bounded page; not the total population."},
                    "limit": {"type": "integer", "description": "Page bound the facts were cut to. Owner: query.documentationFactsResponse."},
                    "truncated": {"type": "boolean", "description": "True when more facts exist past this page. Owner: query.documentationFactsResponse."},
                    "missing_evidence": {"type": "boolean", "description": "True when the scoped request was valid but returned no documentation facts."},
                    "states": {"type": "array", "items": {"type": "string"}, "description": "Bounded read states: no_documentation_facts for an empty page, plus scope_not_found when no scope has the requested scope_id (a scope a scoped token is not granted reads the same), or no_active_generation when the scope exists but has no active generation (a default read never falls back to another generation)."},
                    "generation_binding": {"type": "object", "description": "Which generation this page was read from. mode is active when generation_id was omitted and explicit when it was set. generation_id is the bound generation, empty when the read spans the active generation of several scopes or the scope has no active generation. is_active mirrors is_active on GET /api/v0/freshness/generations. Owner: query.documentationGenerationBindingResponse.", "properties": {"mode": {"type": "string", "enum": ["active", "explicit"], "description": "Whether the read used the active generation or an explicit one. Owner: query.documentationGenerationBindingResponse."}, "generation_id": {"type": "string", "description": "Bound generation id; empty when the read spans generations. Owner: query.documentationGenerationBindingResponse."}, "is_active": {"type": "boolean", "description": "Whether the bound generation is active. Owner: query.documentationGenerationBindingResponse."}}, "required": ["mode", "generation_id", "is_active"]},
                    "next_cursor": {"type": "string", "description": "Cursor to pass as cursor when truncated is true."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical cursor pagination metadata emitted by query.documentationFactsResponse."}
                  },
                  "required": ["facts", "count", "limit", "truncated", "missing_evidence", "states", "generation_binding"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "501": {
            "description": "Documentation facts capability or Postgres documentation read model is unavailable",
            "content": {
              "application/json": {
                "schema": {"$ref": "#/components/schemas/ErrorResponse"}
              }
            }
          }
        }
      }
    },
    "/api/v0/documentation/findings": {
      "get": {
        "tags": ["documentation"],
        "summary": "List documentation truth findings",
        "description": "Lists read-only documentation truth findings from durable documentation finding facts for external updater actuators. Target-scoped requests also return bounded raw documentation facts and coverage metadata so empty findings are explainable. A 503 with Retry-After means a transient condition that is safe to retry: the documentation findings read hit a stale or timed-out PostgreSQL reader; this route has no configuration 503, so every 503 it answers carries Retry-After. No 5xx body carries backend error text. A reader-verdict 503 names capability documentation_findings.list in its error envelope.",
        "operationId": "listDocumentationFindings",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "finding_type", "in": "query", "schema": {"type": "string"}},
          {"name": "source_id", "in": "query", "schema": {"type": "string"}},
          {"name": "document_id", "in": "query", "schema": {"type": "string"}},
          {"name": "status", "in": "query", "schema": {"type": "string"}},
          {"name": "truth_level", "in": "query", "schema": {"type": "string"}},
          {"name": "freshness_state", "in": "query", "schema": {"type": "string"}},
          {"name": "source_system", "in": "query", "schema": {"type": "string"}, "description": "Optional documentation source system filter (for example confluence or git)."},
          {"name": "space_key", "in": "query", "schema": {"type": "string"}, "description": "Optional Confluence or documentation space key filter."},
          {"name": "document_class", "in": "query", "schema": {"type": "string"}, "description": "Optional documentation class filter (for example runbook, adr, architecture)."},
          {"name": "scope_id", "in": "query", "schema": {"type": "string"}, "description": "Persisted documentation verification scope identifier"},
          {"name": "generation_id", "in": "query", "schema": {"type": "string"}, "description": "Omit to read each scope's active generation; set to read that exact generation, including a superseded one. generation_binding and truth.freshness label the result."},
          {"name": "repo", "in": "query", "schema": {"type": "string"}, "description": "Repository metadata recorded on the documentation ingestion scope or repository target reference in documentation payload refs"},
          {"name": "target_kind", "in": "query", "schema": {"type": "string"}, "description": "Target reference kind such as repository or service"},
          {"name": "target_id", "in": "query", "schema": {"type": "string"}, "description": "Canonical target reference id to match in documentation payload refs"},
          {"name": "service_id", "in": "query", "schema": {"type": "string"}, "description": "Service target reference id; shorthand for target_kind=service and target_id=<service_id>"},
          {"name": "updated_since", "in": "query", "schema": {"type": "string", "format": "date-time"}},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Non-negative integer offset returned as next_cursor"}
        ],
        "responses": {
          "200": {
            "description": "Documentation findings",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "count": {"type": "integer", "description": "Rows returned on this page."},
                    "limit": {"type": "integer", "description": "Page size applied to this request."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata"},
                    "findings": {"type": "array", "items": {"type": "object", "additionalProperties": true, "description": "Stored documentation finding-fact row (finding_id, finding_type, status, source_id, document_id, summary, permissions) plus the computed access_disposition family (access_disposition, permission_denied, content_withheld) with truth/freshness labels preserved on withheld rows. Owner: query.documentationFindingsResponse over stored documentation finding facts."}, "description": "Each finding carries an access_disposition (visible|access_denied|partial|stale|missing) enforced from its bounded source_acl_state and per-caller read decision (#2164). A finding the caller cannot read is disclosed with access_disposition=access_denied, permission_denied=true, content_withheld=true, and its protected content stripped — it is NOT silently dropped, so a reader can distinguish 'no evidence' from 'evidence exists but is denied/partial/stale'. The freshness/truth labels (#2138) are preserved on a withheld finding and never collapsed into the permission error."},
                    "next_cursor": {"type": "string", "description": "Opaque cursor for the next page; absent when the page is complete. Owner: query.documentationFindingsResponse."},
                    "states": {"type": "array", "items": {"type": "string"}, "description": "An empty page reports no_documentation_findings and, when proven, scope_not_found or no_active_generation."},
                    "generation_binding": {"type": "object", "description": "Which generation this page was read from. Owner: query.documentationGenerationBindingResponse.", "properties": {"mode": {"type": "string", "enum": ["active", "explicit"], "description": "Whether the read used the active generation or an explicit one. Owner: query.documentationGenerationBindingResponse."}, "generation_id": {"type": "string", "description": "Bound generation id. Owner: query.documentationGenerationBindingResponse."}, "is_active": {"type": "boolean", "description": "Whether the bound generation is active. Owner: query.documentationGenerationBindingResponse."}}, "required": ["mode", "generation_id", "is_active"]},
                    "coverage": {"type": "object", "description": "Present on target-scoped requests; reports the selected target, target-matching findings returned for explicit targets, related raw fact count, fact-kind buckets, and truncation. Owner: querycontract.DocumentationTargetCoverage.", "properties": {"target": {"type": "object", "description": "What the readback is anchored to (repository, target_kind, target_id, service_id). Owner: querycontract.DocumentationTargetScope.", "properties": {"repository": {"type": "string", "description": "Anchored repository. Owner: querycontract.DocumentationTargetScope."}, "target_kind": {"type": "string", "description": "Anchored target kind. Owner: querycontract.DocumentationTargetScope."}, "target_id": {"type": "string", "description": "Anchored target id. Owner: querycontract.DocumentationTargetScope."}, "service_id": {"type": "string", "description": "Anchored service id. Owner: querycontract.DocumentationTargetScope."}}}, "findings_returned": {"type": "integer", "description": "Target-matching findings returned. Owner: querycontract.DocumentationTargetCoverage."}, "target_fact_count": {"type": "integer", "description": "Related raw fact count. Owner: querycontract.DocumentationTargetCoverage."}, "target_fact_kinds": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Fact-kind buckets for target facts. Owner: querycontract.DocumentationTargetCoverage."}, "source_only_count": {"type": "integer", "description": "Source-only fact count, present when the readback found any. Owner: querycontract.DocumentationTargetCoverage."}, "source_only_fact_kinds": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Fact-kind buckets for source-only facts. Owner: querycontract.DocumentationTargetCoverage."}, "truncated": {"type": "boolean", "description": "Whether the fact preview was cut at its limit. Owner: querycontract.DocumentationTargetCoverage."}}},
                    "related_facts": {"type": "array", "items": {"type": "object", "additionalProperties": true, "description": "Raw documentation fact row (fact_id, fact_kind, scope_id, generation_id, source_system, observed_at, fact-kind-dispatched payload). Owner: the Postgres documentation read model via query.documentationFindingsResponse."}, "description": "Bounded preview of raw documentation facts that reference the selected target scope."},
                    "missing_evidence": {"type": "array", "items": {"type": "object", "description": "One reason the readback came back thin. Owner: querycontract.DocumentationMissingEvidence.", "required": ["reason"], "properties": {"reason": {"type": "string", "description": "Why the readback is thin. Owner: querycontract.DocumentationMissingEvidence."}, "detail": {"type": "string", "description": "Detail for the reason. Owner: querycontract.DocumentationMissingEvidence."}}}, "description": "Reasons an empty target-scoped findings page is not the same as true documentation absence."}
                  },
                  "required": ["findings", "next_cursor", "states", "generation_binding"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "501": {
            "description": "Documentation evidence packet capability or Postgres documentation read model is unavailable",
            "content": {
              "application/json": {
                "schema": {"$ref": "#/components/schemas/ErrorResponse"}
              }
            }
          }
        }
      }
    },
    "/api/v0/documentation/findings/{finding_id}/evidence-packet": {
      "get": {
        "tags": ["documentation"],
        "summary": "Get documentation evidence packet",
        "description": "Returns the bounded evidence packet for one documentation truth finding. External updater services should snapshot this response before planning a diff. A 503 with Retry-After means a transient condition that is safe to retry: the evidence packet read hit a stale or timed-out PostgreSQL reader; this route has no configuration 503, so every 503 it answers carries Retry-After. No 5xx body carries backend error text. A reader-verdict 503 names capability documentation_evidence_packet.read in its error envelope.",
        "operationId": "getDocumentationEvidencePacket",
        "x-scoped-token-support": true,
        "parameters": [
          {
            "name": "finding_id",
            "in": "path",
            "required": true,
            "schema": {"type": "string"},
            "description": "Documentation finding ID returned by the findings list"
          }
        ],
        "responses": {
          "200": {
            "description": "Documentation evidence packet",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "packet_id": {"type": "string", "description": "Stored evidence packet id. Owner: query.ContentReader.DocumentationEvidencePacket."},
                    "packet_version": {"type": "string", "description": "Stored evidence packet version. Owner: query.ContentReader.DocumentationEvidencePacket."},
                    "generated_at": {"type": "string", "format": "date-time", "description": "When the packet was generated. Owner: query.ContentReader.DocumentationEvidencePacket."},
                    "finding": {"type": "object", "additionalProperties": true, "description": "Stored finding layer of the documentation evidence packet (finding identity and truth/freshness labels for packet_version). Owner: the stored documentation evidence packet read by query.ContentReader.DocumentationEvidencePacket."},
                    "document": {"type": "object", "additionalProperties": true, "description": "Stored document layer of the documentation evidence packet (source document identity and metadata for packet_version). Owner: the stored documentation evidence packet read by query.ContentReader.DocumentationEvidencePacket."},
                    "section": {"type": "object", "additionalProperties": true, "description": "Stored section layer of the documentation evidence packet (section identity and heading for packet_version). Owner: the stored documentation evidence packet read by query.ContentReader.DocumentationEvidencePacket."},
                    "bounded_excerpt": {"type": "object", "additionalProperties": true, "description": "Stored bounded excerpt layer of the documentation evidence packet (content window for packet_version). Owner: the stored documentation evidence packet read by query.ContentReader.DocumentationEvidencePacket."},
                    "linked_entities": {"type": "array", "description": "Stored linked-entity rows of the documentation evidence packet. Owner: the stored documentation evidence packet read by query.ContentReader.DocumentationEvidencePacket.", "items": {"type": "object", "additionalProperties": true, "description": "One linked entity (entity_type, entity_id). Owner: the stored documentation evidence packet."}},
                    "current_truth": {"type": "object", "additionalProperties": true, "description": "Stored current-truth layer of the documentation evidence packet for packet_version. Owner: the stored documentation evidence packet read by query.ContentReader.DocumentationEvidencePacket."},
                    "unified_evidence": {"type": "object", "description": "Canonical truth.Evidence projection of this finding (#3489, #3637): confidence, citation (entity_id + content_hash + byte_offset/byte_length when captured), and typed provenance, so documentation evidence describes proof with the same shape as relationship evidence and citation packets. byte_offset and byte_length are omitted when the byte window was not captured during extraction; callers must not fabricate a window when these fields are absent. Owner: querycontract truth.Evidence.", "properties": {
                      "kind": {"type": "string", "description": "Evidence kind. Owner: querycontract truth.Evidence."},
                      "confidence": {"type": "number", "minimum": 0, "maximum": 1, "description": "Evidence confidence. Owner: querycontract truth.Evidence."},
                      "citation": {"type": "object", "description": "Addressable citation into the underlying evidence. Owner: querycontract truth.Evidence citation.", "properties": {
                        "entity_id": {"type": "string", "description": "Cited entity id. Owner: querycontract truth.Evidence citation."},
                        "content_hash": {"type": "string", "description": "Content hash of the cited bytes. Owner: querycontract truth.Evidence citation."},
                        "byte_offset": {"type": "integer", "description": "Document-absolute byte offset of the first byte of the cited claim text. Present only when the byte window was captured during extraction; absent means the citation is valid via entity_id alone."},
                        "byte_length": {"type": "integer", "description": "Byte length of the cited claim text window. Present only alongside byte_offset; a zero or absent value means the byte window was not captured."}
                      }},
                      "provenance": {"type": "object", "description": "Typed evidence provenance. Owner: querycontract truth.Evidence provenance.", "properties": {
                        "basis": {"type": "string", "enum": ["source_content", "graph_projection", "assertion", "derived"], "description": "Provenance basis. Owner: querycontract truth.Evidence provenance."},
                        "rationale": {"type": "string", "description": "Provenance rationale. Owner: querycontract truth.Evidence provenance."},
                        "source": {"type": "string", "description": "Provenance source. Owner: querycontract truth.Evidence provenance."}
                      }}
                    }},
                    "evidence_refs": {"type": "array", "description": "Stored evidence-reference rows of the documentation evidence packet. Owner: the stored documentation evidence packet read by query.ContentReader.DocumentationEvidencePacket.", "items": {"type": "object", "additionalProperties": true, "description": "One evidence reference row. Owner: the stored documentation evidence packet."}},
                    "truth": {"type": "object", "additionalProperties": true, "description": "Stored truth layer of the documentation evidence packet for packet_version. Owner: the stored documentation evidence packet read by query.ContentReader.DocumentationEvidencePacket."},
                    "permissions": {"type": "object", "additionalProperties": true, "description": "Stored permissions layer of the documentation evidence packet: viewer_can_read_source plus denied_reason when the caller cannot read the source. Owner: the stored documentation evidence packet with the access decision applied by query.ContentReader.DocumentationEvidencePacket."},
                    "states": {"type": "object", "additionalProperties": true, "description": "Stored states layer of the documentation evidence packet: freshness_state plus permission_reason/permission_decision when access was decided. Owner: the stored documentation evidence packet with the access decision applied by query.ContentReader.DocumentationEvidencePacket."},
                    "source_acl_state": {"type": "string", "enum": ["allowed", "denied", "partial", "missing", "stale"], "description": "Optional bounded source-ACL-state observation from the collector, surfaced as a distinct access-posture axis separate from the binary permissions decision and from the states.freshness_state value (#2138). Represents partial/stale ACL the binary permissions object cannot. Omitted when the source asserted no bounded ACL claim."},
                    "access_disposition": {"type": "string", "enum": ["visible", "partial", "stale", "missing"], "description": "Bounded access disposition enforced by source_acl_state (#2164). visible: full packet body. partial: protected content (finding/document/section/bounded_excerpt/evidence_refs) withheld behind a partial marker, content_withheld=true. stale: permitted-but-stale, body intact. A denied posture never reaches this 200 body; it returns 403 permission_denied with no packet."},
                    "content_withheld": {"type": "boolean", "description": "Set true when the protected packet content was withheld because the access posture (partial) is not cleanly readable. Only bounded identity/state fields remain."},
                    "truncated": {"type": "boolean", "description": "Present and true when one or more oversized nested arrays in the evidence packet were capped at truncation_limit."},
                    "truncated_fields": {"type": "array", "items": {"type": "string"}, "description": "Sorted field paths of nested arrays that were truncated at truncation_limit; present only when truncated is true."},
                    "truncation_limit": {"type": "integer", "description": "Applied per-array item cap (50) when truncated is true."}
                  },
                  "required": ["packet_id", "packet_version"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "501": {
            "description": "Documentation evidence packet capability or Postgres documentation read model is unavailable",
            "content": {
              "application/json": {
                "schema": {"$ref": "#/components/schemas/ErrorResponse"}
              }
            }
          }
        }
      }
    },
    "/api/v0/documentation/evidence-packets/{packet_id}/freshness": {
      "get": {
        "tags": ["documentation"],
        "summary": "Check documentation evidence packet freshness",
        "description": "Checks whether a previously snapshotted documentation evidence packet is still current before an external updater publishes a diff. A 503 with Retry-After means a transient condition that is safe to retry: the packet freshness read hit a stale or timed-out PostgreSQL reader; this route has no configuration 503, so every 503 it answers carries Retry-After. No 5xx body carries backend error text. A reader-verdict 503 names capability documentation_evidence_packet.freshness in its error envelope.",
        "operationId": "checkDocumentationEvidencePacketFreshness",
        "x-scoped-token-support": true,
        "parameters": [
          {
            "name": "packet_id",
            "in": "path",
            "required": true,
            "schema": {"type": "string"},
            "description": "Evidence packet ID returned by getDocumentationEvidencePacket"
          },
          {
            "name": "packet_version",
            "in": "query",
            "required": false,
            "schema": {"type": "string"},
            "description": "Packet version held by the updater snapshot. When supplied, Eshu compares it with the latest packet version."
          }
        ],
        "responses": {
          "200": {
            "description": "Documentation evidence packet freshness",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "packet_id": {"type": "string", "description": "Stored evidence packet id. Owner: query.ContentReader.DocumentationEvidencePacketFreshness."},
                    "packet_version": {"type": "string", "description": "Stored evidence packet version. Owner: query.ContentReader.DocumentationEvidencePacketFreshness."},
                    "freshness_state": {"type": "string", "description": "Packet freshness state. Owner: query.ContentReader.DocumentationEvidencePacketFreshness."},
                    "latest_packet_version": {"type": "string", "description": "Latest stored packet version for the finding. Owner: query.ContentReader.DocumentationEvidencePacketFreshness."}
                  },
                  "required": ["packet_id", "packet_version", "freshness_state", "latest_packet_version"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "501": {
            "description": "Documentation evidence packet capability or Postgres documentation read model is unavailable",
            "content": {
              "application/json": {
                "schema": {"$ref": "#/components/schemas/ErrorResponse"}
              }
            }
          }
        }
      }
    },
    "/api/v0/documentation/search": {
      "get": {
        "tags": ["documentation"],
        "summary": "Search documentation facts and sections",
        "description": "Searches bounded, cursor-paged documentation documents and sections across canonical Confluence and Git documentation sources (documentation_source, documentation, and default-branch repository scopes; non-default-branch repository_ref snapshots require an explicit scope_id). Unscoped fleet text and metadata searches return deterministic scope-major order (dedicated documentation sources before repository scopes, ordered by scope_id DESC, and observed_at DESC, fact_id DESC within each scope); scope-bound, explicit-generation, and target-anchored reads order by observed_at DESC, fact_id DESC. Reuses the documentation repository and scope access filter for scoped tokens and binds to each scope's active generation unless generation_id is explicitly provided.",
        "operationId": "searchDocumentation",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "q", "in": "query", "schema": {"type": "string"}, "description": "Case-insensitive search query over source display name, document title, section heading, section content, and link targets."},
          {"name": "fact_kind", "in": "query", "schema": {"type": "string", "enum": ["source", "document", "section", "link", "entity_mention", "claim_candidate", "semantic_observation", "documentation_observation", "semantic_documentation_observation", "documentation_source", "documentation_document", "documentation_section", "documentation_link", "documentation_entity_mention", "documentation_claim_candidate", "semantic.documentation_observation"]}, "description": "Optional documentation fact kind filter."},
          {"name": "source_system", "in": "query", "schema": {"type": "string"}, "description": "Optional source system filter (for example confluence or git)."},
          {"name": "space_key", "in": "query", "schema": {"type": "string"}, "description": "Optional documentation space key filter."},
          {"name": "document_class", "in": "query", "schema": {"type": "string"}, "description": "Optional document class filter (for example runbook, adr)."},
          {"name": "scope_id", "in": "query", "schema": {"type": "string"}, "description": "Optional collector scope identifier."},
          {"name": "generation_id", "in": "query", "schema": {"type": "string"}, "description": "Optional explicit generation identifier."},
          {"name": "repo", "in": "query", "schema": {"type": "string"}, "description": "Optional repository reference filter."},
          {"name": "target_kind", "in": "query", "schema": {"type": "string"}, "description": "Optional target entity kind filter."},
          {"name": "target_id", "in": "query", "schema": {"type": "string"}, "description": "Optional target entity id filter."},
          {"name": "service_id", "in": "query", "schema": {"type": "string"}, "description": "Optional service target shorthand filter."},
          {"name": "source_id", "in": "query", "schema": {"type": "string"}, "description": "Optional documentation source id filter."},
          {"name": "document_id", "in": "query", "schema": {"type": "string"}, "description": "Optional documentation document id filter."},
          {"name": "section_id", "in": "query", "schema": {"type": "string"}, "description": "Optional documentation section id filter."},
          {"name": "updated_since", "in": "query", "schema": {"type": "string", "format": "date-time"}, "description": "Optional observation lower bound."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Continuation cursor returned in next_cursor when truncated is true."}
        ],
        "responses": {
          "200": {
            "description": "Bounded documentation search results",
            "content": {"application/json": {"schema": {"type": "object", "properties": {
              "results": {"type": "array", "description": "Documentation search hits emitted by query.documentationSearchResponse.", "items": {"type": "object", "description": "One documentation search hit. Owner: query.documentationSearchHit.", "properties": {
                "fact_id": {"type": "string", "description": "Durable fact identifier."},
                "fact_kind": {"type": "string", "description": "Durable fact kind."},
                "scope_id": {"type": "string", "description": "Scope identifier."},
                "generation_id": {"type": "string", "description": "Generation identifier."},
                "source_system": {"type": "string", "description": "Source system (for example confluence or git)."},
                "source_uri": {"type": "string", "description": "Source URI when present."},
                "observed_at": {"type": "string", "format": "date-time", "description": "Observation timestamp."},
                "source_id": {"type": "string", "description": "Documentation source id when present."},
                "document_id": {"type": "string", "description": "Documentation document id when present."},
                "section_id": {"type": "string", "description": "Documentation section id when present."},
                "title": {"type": "string", "description": "Document title when present."},
                "display_name": {"type": "string", "description": "Source display name when present."},
                "heading_text": {"type": "string", "description": "Section heading text when present."},
                "document_class": {"type": "string", "description": "Document class (for example runbook or adr) when present."},
                "space_key": {"type": "string", "description": "Documentation space key when present."},
                "snippet": {"type": "string", "description": "Bounded excerpt of section content (up to 400 bytes) when present."},
                "payload": {"type": "object", "additionalProperties": true, "description": "Backing documentation fact payload."}
              }, "required": ["fact_id", "fact_kind", "scope_id", "generation_id", "source_system"]}},
              "count": {"type": "integer", "description": "Hits returned in this page."},
              "limit": {"type": "integer", "description": "Applied page bound."},
              "truncated": {"type": "boolean", "description": "True when more hits exist past this page."},
              "missing_evidence": {"type": "boolean", "description": "True when the search returned no hits."},
              "states": {"type": "array", "items": {"type": "string"}, "description": "Bounded read states."},
              "generation_binding": {"type": "object", "description": "Generation binding metadata.", "properties": {"mode": {"type": "string", "enum": ["active", "explicit"], "description": "Binding mode."}, "generation_id": {"type": "string", "description": "Bound generation id."}, "is_active": {"type": "boolean", "description": "Whether the bound generation is active."}}, "required": ["mode", "generation_id", "is_active"]},
              "next_cursor": {"type": "string", "description": "Continuation cursor when truncated is true."},
              "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical cursor pagination metadata."}
            }, "required": ["results", "count", "limit", "truncated", "missing_evidence", "states", "generation_binding", "pagination"]}}}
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
