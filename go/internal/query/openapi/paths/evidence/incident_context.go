// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

// IncidentContext is the OpenAPI path fragment documenting the
// `/api/v0/incidents/{incident_id}/context` route. openapi.Spec concatenates
// it into the published document; keep it in lockstep with the handlers and
// docs/public/reference/http-api.md.
const IncidentContext = `
    "/api/v0/incidents/{incident_id}/context": {
      "get": {
        "tags": ["incidents"],
        "summary": "Get incident context",
        "description": "Returns a bounded incident context packet from active incident source facts. The response includes provider incident state, timeline events, intended/applied/live PagerDuty routing evidence, fallback change candidates, explicit evidence-path slots, missing evidence for unproven hops, deployable/image/runtime artifact evidence only when explicit service-catalog and reducer-owned runtime facts prove those links, build/commit evidence only when reducer-owned CI/CD run correlations match the selected image digest or reference, and PR/work-item enrichment only when provider PR evidence or Jira work-item evidence proves those hops.",
        "operationId": "getIncidentContext",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "incident_id", "in": "path", "required": true, "schema": {"type": "string"}},
          {"name": "provider", "in": "query", "schema": {"type": "string", "default": "pagerduty"}},
          {"name": "scope_id", "in": "query", "schema": {"type": "string"}, "description": "Optional provider scope disambiguator."},
          {"name": "service_id", "in": "query", "schema": {"type": "string"}, "description": "Optional provider service id used to bound fallback change candidates."},
          {"name": "since", "in": "query", "schema": {"type": "string", "format": "date-time"}},
          {"name": "until", "in": "query", "schema": {"type": "string", "format": "date-time"}},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 100, "default": 25}},
          {"name": "offset", "in": "query", "schema": {"type": "integer", "minimum": 0, "maximum": 10000, "default": 0}, "description": "Zero-based offset applied to timeline and related_changes slices (0-10000, default 0)."}
        ],
        "responses": {
          "200": {
            "description": "Incident context packet",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "query": {
                      "type": "object",
                      "description": "Normalized query echoed in the response. Owner: query/incident/model IncidentContextQuery.",
                      "properties": {
                        "provider": {"type": "string", "description": "Incident provider, lowercased (default pagerduty). Owner: query/incident/model NormalizeFilter."},
                        "provider_incident_id": {"type": "string", "description": "Requested provider incident id. Owner: query/incident/model IncidentContextQuery."},
                        "scope_id": {"type": "string", "description": "Optional provider scope disambiguator, present only when supplied. Owner: query/incident/model IncidentContextQuery."},
                        "service_id": {"type": "string", "description": "Optional provider service id bound, present only when supplied. Owner: query/incident/model IncidentContextQuery."},
                        "since": {"type": "string", "description": "Optional RFC3339 lower bound for fallback change candidates, present only when supplied. Owner: query/incident/model IncidentContextQuery."},
                        "until": {"type": "string", "description": "Optional RFC3339 upper bound for fallback change candidates, present only when supplied. Owner: query/incident/model IncidentContextQuery."},
                        "limit": {"type": "integer", "description": "Effective timeline and change-candidate bound. Owner: query/incident/model IncidentContextQuery."},
                        "offset": {"type": "integer", "description": "Effective zero-based offset for timeline and related_changes. Owner: query/incident/model IncidentContextQuery."}
                      }
                    },
                    "incident": {
                      "type": "object",
                      "description": "Provider-reported incident anchor. Owner: query/incident/model IncidentContextIncident.",
                      "properties": {
                        "provider": {"type": "string", "description": "Incident provider. Owner: query/incident/model IncidentContextIncident."},
                        "provider_incident_id": {"type": "string", "description": "Provider incident id. Owner: query/incident/model IncidentContextIncident."},
                        "scope_id": {"type": "string", "description": "Provider scope the anchor was read from, present only when known. Owner: query/incident/model IncidentContextIncident."},
                        "incident_number": {"type": "integer", "description": "Provider incident number, present only when the provider reports one. Owner: query/incident/model IncidentContextIncident."},
                        "title": {"type": "string", "description": "Provider incident title, present only when reported. Owner: query/incident/model IncidentContextIncident."},
                        "status": {"type": "string", "description": "Provider incident status, present only when reported. Owner: query/incident/model IncidentContextIncident."},
                        "urgency": {"type": "string", "description": "Provider urgency, present only when reported. Owner: query/incident/model IncidentContextIncident."},
                        "priority": {"type": "object", "description": "Provider priority reference. Owner: query/incident/model IncidentContextIncident.", "properties": {
                          "id": {"type": "string", "description": "Reference id. Owner: query/incident/model IncidentContextReference."},
                          "type": {"type": "string", "description": "Reference type. Owner: query/incident/model IncidentContextReference."},
                          "summary": {"type": "string", "description": "Reference summary. Owner: query/incident/model IncidentContextReference."},
                          "url": {"type": "string", "description": "Reference URL. Owner: query/incident/model IncidentContextReference."}
                        }},
                        "service": {"type": "object", "description": "Affected provider service reference, present only when the record reports one. Owner: query/incident/model IncidentContextIncident.", "properties": {
                          "id": {"type": "string", "description": "Reference id. Owner: query/incident/model IncidentContextReference."},
                          "type": {"type": "string", "description": "Reference type. Owner: query/incident/model IncidentContextReference."},
                          "summary": {"type": "string", "description": "Reference summary. Owner: query/incident/model IncidentContextReference."},
                          "url": {"type": "string", "description": "Reference URL. Owner: query/incident/model IncidentContextReference."}
                        }},
                        "escalation_policy": {"type": "object", "description": "Provider escalation-policy reference, present only when reported. Owner: query/incident/model IncidentContextIncident.", "properties": {
                          "id": {"type": "string", "description": "Reference id. Owner: query/incident/model IncidentContextReference."},
                          "type": {"type": "string", "description": "Reference type. Owner: query/incident/model IncidentContextReference."},
                          "summary": {"type": "string", "description": "Reference summary. Owner: query/incident/model IncidentContextReference."},
                          "url": {"type": "string", "description": "Reference URL. Owner: query/incident/model IncidentContextReference."}
                        }},
                        "teams": {"type": "array", "items": {"type": "object", "description": "One provider team reference. Owner: query/incident/model IncidentContextReference.", "properties": {
                          "id": {"type": "string", "description": "Reference id. Owner: query/incident/model IncidentContextReference."},
                          "type": {"type": "string", "description": "Reference type. Owner: query/incident/model IncidentContextReference."},
                          "summary": {"type": "string", "description": "Reference summary. Owner: query/incident/model IncidentContextReference."},
                          "url": {"type": "string", "description": "Reference URL. Owner: query/incident/model IncidentContextReference."}
                        }}, "description": "Provider team references, present only when reported. Owner: query/incident/model IncidentContextIncident."},
                        "assignments": {"type": "array", "items": {"type": "object", "description": "One provider assignment reference. Owner: query/incident/model IncidentContextReference.", "properties": {
                          "id": {"type": "string", "description": "Reference id. Owner: query/incident/model IncidentContextReference."},
                          "type": {"type": "string", "description": "Reference type. Owner: query/incident/model IncidentContextReference."},
                          "summary": {"type": "string", "description": "Reference summary. Owner: query/incident/model IncidentContextReference."},
                          "url": {"type": "string", "description": "Reference URL. Owner: query/incident/model IncidentContextReference."}
                        }}, "description": "Provider assignment references, present only when reported. Owner: query/incident/model IncidentContextIncident."},
                        "created_at": {"type": "string", "description": "Provider-reported creation time, present only when reported. Owner: query/incident/model IncidentContextIncident."},
                        "updated_at": {"type": "string", "description": "Provider-reported update time, present only when reported. Owner: query/incident/model IncidentContextIncident."},
                        "resolved_at": {"type": "string", "description": "Provider-reported resolution time, present only when reported. Owner: query/incident/model IncidentContextIncident."},
                        "source_url": {"type": "string", "description": "Sanitized provider source URL, present only when reported. Owner: query/incident/model IncidentContextIncident."},
                        "evidence_fact_id": {"type": "string", "description": "Durable fact id behind the anchor, present only when read from a fact. Owner: query/incident/model IncidentContextIncident."},
                        "source_confidence": {"type": "string", "description": "Source confidence of the anchor read, present only when recorded. Owner: query/incident/model IncidentContextIncident."},
                        "observed_at": {"type": "string", "description": "Observation time of the anchor read, present only when recorded. Owner: query/incident/model IncidentContextIncident."}
                      }
                    },
                    "timeline": {
                      "type": "array",
                      "description": "Provider-reported incident events in source order; empty when the read model holds none. Owner: query/incident/model BuildIncidentContextResponse.",
                      "items": {
                        "type": "object",
                        "description": "One provider-reported incident event. Owner: query/incident/model IncidentContextTimelineEvent.",
                        "properties": {
                          "event_id": {"type": "string", "description": "Provider event id, always present. Owner: query/incident/model IncidentContextTimelineEvent."},
                          "event_type": {"type": "string", "description": "Provider event type, present only when reported. Owner: query/incident/model IncidentContextTimelineEvent."},
                          "actor": {"type": "object", "description": "Event actor reference, present only when reported. Owner: query/incident/model IncidentContextTimelineEvent.", "properties": {
                            "id": {"type": "string", "description": "Reference id. Owner: query/incident/model IncidentContextReference."},
                            "type": {"type": "string", "description": "Reference type. Owner: query/incident/model IncidentContextReference."},
                            "summary": {"type": "string", "description": "Reference summary. Owner: query/incident/model IncidentContextReference."},
                            "url": {"type": "string", "description": "Reference URL. Owner: query/incident/model IncidentContextReference."}
                          }},
                          "channel": {"type": "string", "description": "Event channel, present only when reported. Owner: query/incident/model IncidentContextTimelineEvent."},
                          "summary": {"type": "string", "description": "Event summary, present only when reported. Owner: query/incident/model IncidentContextTimelineEvent."},
                          "created_at": {"type": "string", "description": "Event time, present only when reported. Owner: query/incident/model IncidentContextTimelineEvent."},
                          "source_url": {"type": "string", "description": "Sanitized event source URL, present only when reported. Owner: query/incident/model IncidentContextTimelineEvent."},
                          "evidence_fact_id": {"type": "string", "description": "Durable fact id behind the event, present only when read from a fact. Owner: query/incident/model IncidentContextTimelineEvent."},
                          "source_confidence": {"type": "string", "description": "Source confidence of the event read, present only when recorded. Owner: query/incident/model IncidentContextTimelineEvent."},
                          "observed_at": {"type": "string", "description": "Observation time of the event read, present only when recorded. Owner: query/incident/model IncidentContextTimelineEvent."}
                        }
                      }
                    },
                    "related_changes": {
                      "type": "array",
                      "description": "Fallback change candidates matched by service and time window unless a later reducer promotes stronger evidence. Owner: query/incident/model BuildIncidentContextResponse, which defaults an empty truth_label to fallback with the PagerDuty service/time-window candidate note.",
                      "items": {
                        "type": "object",
                        "description": "One fallback change candidate. Owner: query/incident/model IncidentContextChangeCandidate.",
                        "properties": {
                          "change_id": {"type": "string", "description": "Candidate change id, always present. Owner: query/incident/model IncidentContextChangeCandidate."},
                          "summary": {"type": "string", "description": "Candidate summary, present only when known. Owner: query/incident/model IncidentContextChangeCandidate."},
                          "source": {"type": "string", "description": "Candidate source (for example CI/CD), present only when known. Owner: query/incident/model IncidentContextChangeCandidate."},
                          "services": {"type": "array", "items": {"type": "object", "description": "One service reference. Owner: query/incident/model IncidentContextReference.", "properties": {
                            "id": {"type": "string", "description": "Reference id. Owner: query/incident/model IncidentContextReference."},
                            "type": {"type": "string", "description": "Reference type. Owner: query/incident/model IncidentContextReference."},
                            "summary": {"type": "string", "description": "Reference summary. Owner: query/incident/model IncidentContextReference."},
                            "url": {"type": "string", "description": "Reference URL. Owner: query/incident/model IncidentContextReference."}
                          }}, "description": "Service references for the candidate, present only when known. Owner: query/incident/model IncidentContextChangeCandidate."},
                          "links": {"type": "array", "items": {"type": "object", "description": "One sanitized provider link. Owner: query/incident/model IncidentContextLink.", "properties": {
                            "href": {"type": "string", "description": "Sanitized link target. Owner: query/incident/model IncidentContextLink."},
                            "text": {"type": "string", "description": "Link text. Owner: query/incident/model IncidentContextLink."}
                          }}, "description": "Sanitized provider links, present only when reported. Owner: query/incident/model IncidentContextChangeCandidate."},
                          "timestamp": {"type": "string", "description": "Candidate time, present only when known. Owner: query/incident/model IncidentContextChangeCandidate."},
                          "source_url": {"type": "string", "description": "Sanitized candidate source URL, present only when reported. Owner: query/incident/model IncidentContextChangeCandidate."},
                          "truth_label": {"type": "string", "description": "Candidate truth label, always present (empty store labels default to fallback). Owner: query/incident/model BuildIncidentContextResponse."},
                          "explanation": {"type": "string", "description": "Why the candidate was selected, always present. Owner: query/incident/model BuildIncidentContextResponse."},
                          "evidence_fact_id": {"type": "string", "description": "Durable fact id behind the candidate, present only when read from a fact. Owner: query/incident/model IncidentContextChangeCandidate."},
                          "source_confidence": {"type": "string", "description": "Source confidence of the candidate read, present only when recorded. Owner: query/incident/model IncidentContextChangeCandidate."},
                          "observed_at": {"type": "string", "description": "Observation time of the candidate read, present only when recorded. Owner: query/incident/model IncidentContextChangeCandidate."}
                        }
                      }
                    },
                    "evidence_path": {
                      "type": "array",
                      "description": "Ordered incident to service/routing/deployable/runtime/image/build/commit/PR/work-item slots with exact, derived, fallback, drifted, ambiguous, permission_hidden, unresolved, stale, rejected, or missing truth labels. Owner: query/incident/model BuildIncidentContextResponse, which fills every expected slot (MissingEdge) and orders them per incidentEvidenceSlotOrder.",
                      "items": {
                        "type": "object",
                        "description": "One evidence-path slot edge. Owner: query/incident/model IncidentContextEvidenceEdge.",
                        "properties": {
                          "slot": {"type": "string", "description": "Evidence-path slot (incident, service, intended_routing, applied_routing, live_routing, deployable, runtime_artifact, image, build_deploy, commit, pull_request, work_item). Owner: query/incident/model IncidentEvidenceSlot.", "enum": ["incident", "service", "intended_routing", "applied_routing", "live_routing", "deployable", "runtime_artifact", "image", "build_deploy", "commit", "pull_request", "work_item"]},
                          "truth_label": {"type": "string", "description": "Edge truth label, always present (normalize derives it from candidates, evidence, or value when blank). Owner: query/incident/model normalizeIncidentContextEdge.", "enum": ["exact", "derived", "fallback", "drifted", "ambiguous", "unresolved", "stale", "rejected", "permission_hidden", "missing"]},
                          "explanation": {"type": "string", "description": "Why the edge carries its label, always present (missing slots use the per-slot documented explanation). Owner: query/incident/model normalizeIncidentContextEdge."},
                          "value": {"type": "object", "additionalProperties": {"type": "string"}, "description": "Slot-scoped string attributes, present only on evidenced edges; keys are the slot attribute names (for example provider and provider_incident_id on the incident slot, service_id, service_name, and service_url on the service slot). Owner: query/incident/model IncidentContextEvidenceEdge.Value."},
                          "evidence": {"type": "array", "items": {"type": "object", "description": "One evidence reference. Owner: query/incident/model IncidentContextEvidenceRef.", "properties": {
                            "fact_id": {"type": "string", "description": "Durable fact id, present only when the ref points at a fact. Owner: query/incident/model IncidentContextEvidenceRef."},
                            "record_id": {"type": "string", "description": "Source record id, present only when recorded. Owner: query/incident/model IncidentContextEvidenceRef."},
                            "source": {"type": "string", "description": "Evidence source, present only when known. Owner: query/incident/model IncidentContextEvidenceRef."},
                            "kind": {"type": "string", "description": "Evidence kind (for example incident.record), present only when known. Owner: query/incident/model IncidentContextEvidenceRef."},
                            "url": {"type": "string", "description": "Sanitized evidence URL, present only when reported. Owner: query/incident/model IncidentContextEvidenceRef."},
                            "confidence": {"type": "string", "description": "Evidence confidence, present only when recorded. Owner: query/incident/model IncidentContextEvidenceRef."},
                            "observed_at": {"type": "string", "description": "Observation time, present only when recorded. Owner: query/incident/model IncidentContextEvidenceRef."}
                          }}, "description": "Source or reducer facts behind the edge, present only on evidenced edges. Owner: query/incident/model IncidentContextEvidenceEdge."},
                          "candidates": {"type": "array", "items": {"type": "object", "description": "One ambiguous evidence candidate. Owner: query/incident/model IncidentContextEvidenceCandidate.", "properties": {
                            "id": {"type": "string", "description": "Candidate id, present only when known. Owner: query/incident/model IncidentContextEvidenceCandidate."},
                            "label": {"type": "string", "description": "Candidate label, present only when known. Owner: query/incident/model IncidentContextEvidenceCandidate."},
                            "url": {"type": "string", "description": "Sanitized candidate URL, present only when reported. Owner: query/incident/model IncidentContextEvidenceCandidate."},
                            "reason": {"type": "string", "description": "Why the candidate is ambiguous, present only when recorded. Owner: query/incident/model IncidentContextEvidenceCandidate."}
                          }}, "description": "Ambiguous evidence candidates, present only on ambiguous edges. Owner: query/incident/model IncidentContextEvidenceEdge."}
                        }
                      }
                    },
                    "missing_evidence": {
                      "type": "array",
                      "description": "One entry per evidence-path edge whose truth label is missing, unresolved, stale, permission_hidden, or rejected. Owner: query/incident/model BuildIncidentContextResponse.",
                      "items": {
                        "type": "object",
                        "description": "One missing-evidence entry. Owner: query/incident/model IncidentMissingEvidence.",
                        "properties": {
                          "slot": {"type": "string", "description": "Evidence-path slot with no usable evidence. Owner: query/incident/model IncidentMissingEvidence."},
                          "reason": {"type": "string", "description": "The edge explanation for the unusable slot. Owner: query/incident/model IncidentMissingEvidence."}
                        }
                      }
                    },
                    "ambiguous_evidence": {
                      "type": "array",
                      "description": "Evidence-path edges whose truth label is ambiguous, in path order. Owner: query/incident/model BuildIncidentContextResponse.",
                      "items": {
                        "type": "object",
                        "description": "One ambiguous evidence edge. Owner: query/incident/model BuildIncidentContextResponse.",
                        "properties": {
                          "slot": {"type": "string", "description": "Evidence-path slot. Owner: query/incident/model IncidentEvidenceSlot.", "enum": ["incident", "service", "intended_routing", "applied_routing", "live_routing", "deployable", "runtime_artifact", "image", "build_deploy", "commit", "pull_request", "work_item"]},
                          "truth_label": {"type": "string", "description": "Always ambiguous on these rows. Owner: query/incident/model BuildIncidentContextResponse.", "enum": ["ambiguous"]},
                          "explanation": {"type": "string", "description": "Why the edge is ambiguous. Owner: query/incident/model normalizeIncidentContextEdge."},
                          "value": {"type": "object", "additionalProperties": {"type": "string"}, "description": "Slot-scoped string attributes, present only on evidenced edges. Owner: query/incident/model IncidentContextEvidenceEdge.Value."},
                          "evidence": {"type": "array", "items": {"type": "object", "description": "One evidence reference. Owner: query/incident/model IncidentContextEvidenceRef.", "properties": {
                            "fact_id": {"type": "string", "description": "Durable fact id, present only when the ref points at a fact. Owner: query/incident/model IncidentContextEvidenceRef."},
                            "record_id": {"type": "string", "description": "Source record id, present only when recorded. Owner: query/incident/model IncidentContextEvidenceRef."},
                            "source": {"type": "string", "description": "Evidence source, present only when known. Owner: query/incident/model IncidentContextEvidenceRef."},
                            "kind": {"type": "string", "description": "Evidence kind, present only when known. Owner: query/incident/model IncidentContextEvidenceRef."},
                            "url": {"type": "string", "description": "Sanitized evidence URL, present only when reported. Owner: query/incident/model IncidentContextEvidenceRef."},
                            "confidence": {"type": "string", "description": "Evidence confidence, present only when recorded. Owner: query/incident/model IncidentContextEvidenceRef."},
                            "observed_at": {"type": "string", "description": "Observation time, present only when recorded. Owner: query/incident/model IncidentContextEvidenceRef."}
                          }}, "description": "Source or reducer facts behind the edge. Owner: query/incident/model IncidentContextEvidenceEdge."},
                          "candidates": {"type": "array", "items": {"type": "object", "description": "One ambiguous evidence candidate. Owner: query/incident/model IncidentContextEvidenceCandidate.", "properties": {
                            "id": {"type": "string", "description": "Candidate id, present only when known. Owner: query/incident/model IncidentContextEvidenceCandidate."},
                            "label": {"type": "string", "description": "Candidate label, present only when known. Owner: query/incident/model IncidentContextEvidenceCandidate."},
                            "url": {"type": "string", "description": "Sanitized candidate URL, present only when reported. Owner: query/incident/model IncidentContextEvidenceCandidate."},
                            "reason": {"type": "string", "description": "Why the candidate is ambiguous, present only when recorded. Owner: query/incident/model IncidentContextEvidenceCandidate."}
                          }}, "description": "Ambiguous evidence candidates. Owner: query/incident/model IncidentContextEvidenceEdge."}
                        }
                      }
                    },
                    "offset": {"type": "integer", "description": "Applied zero-based offset across timeline and related_changes. Owner: query/incident/model BuildIncidentContextResponse."},
                    "truncated": {"type": "boolean", "description": "Echo of the snapshot truncation flag. Owner: query/incident/model BuildIncidentContextResponse."},
                    "next_offset": {"type": "integer", "description": "Zero-based offset for the next timeline/related_changes page when truncated, present only when truncated. Owner: query/incident/model BuildIncidentContextResponse."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata for timeline and related_changes. Owner: query/incident/model BuildIncidentContextResponse."},
                    "answer_metadata": {
                      "type": "object",
                      "description": "Normalized additive answer metadata with schema_version, evidence_handles, missing_evidence, limitations, truncated, coverage, partial_reasons, and recommended_next_calls. Owner: query/incident/model incidentContextAnswerMetadata.",
                      "properties": {
                        "schema_version": {"type": "string", "description": "Answer metadata wire version. Owner: query/querycontract/answer BuildAnswerMetadata."},
                        "evidence_handles": {"type": "array", "items": {"type": "object", "description": "One fact handle behind an evidenced path edge. Owner: query/incident/model incidentContextAnswerMetadata.", "properties": {
                          "kind": {"type": "string", "description": "Handle kind, always fact on this route. Owner: query/incident/model incidentContextAnswerMetadata."},
                          "evidence_family": {"type": "string", "description": "Evidence-path slot the handle came from. Owner: query/incident/model incidentContextAnswerMetadata."},
                          "entity_id": {"type": "string", "description": "Fact id of the handle. Owner: query/incident/model incidentContextAnswerMetadata."},
                          "reason": {"type": "string", "description": "Edge explanation for the handle. Owner: query/incident/model incidentContextAnswerMetadata."}
                        }}, "description": "Fact handles behind evidenced path edges (edges without a fact id contribute none). Owner: query/incident/model incidentContextAnswerMetadata."},
                        "missing_evidence": {"type": "array", "items": {"type": "object", "description": "One slot/reason row mirroring the top-level missing_evidence. Owner: query/incident/model incidentContextAnswerMetadata.", "properties": {
                          "slot": {"type": "string", "description": "Evidence-path slot with no usable evidence. Owner: query/incident/model incidentContextAnswerMetadata."},
                          "reason": {"type": "string", "description": "The edge explanation for the unusable slot. Owner: query/incident/model incidentContextAnswerMetadata."}
                        }}, "description": "Slot/reason rows mirroring the top-level missing_evidence. Owner: query/incident/model incidentContextAnswerMetadata."},
                        "limitations": {"type": "array", "items": {"type": "object", "additionalProperties": true, "description": "Open limitation attribute map (rows carry kind and reason; see answerMetadataLimitations). Owner: query/querycontract/answer BuildAnswerMetadata over []map[string]any."}, "description": "Bounded limitation rows, empty on this route unless the companion derives one. Owner: query/querycontract/answer BuildAnswerMetadata."},
                        "truncated": {"type": "boolean", "description": "Route-level truncation companion. Owner: query/querycontract/answer BuildAnswerMetadata."},
                        "coverage": {
                          "type": "object",
                          "description": "Route coverage for query_shape incident_context_evidence_path. Owner: query/incident/model incidentContextAnswerMetadata.",
                          "properties": {
                            "query_shape": {"type": "string", "description": "Always incident_context_evidence_path on this route. Owner: query/incident/model incidentContextAnswerMetadata."},
                            "evidence_path_slots": {"type": "integer", "description": "Evidence-path slots in the packet. Owner: query/incident/model incidentContextAnswerMetadata."},
                            "missing_evidence": {"type": "integer", "description": "Missing-evidence rows in the packet. Owner: query/incident/model incidentContextAnswerMetadata."},
                            "ambiguous_evidence": {"type": "integer", "description": "Ambiguous-evidence rows in the packet. Owner: query/incident/model incidentContextAnswerMetadata."},
                            "related_change_count": {"type": "integer", "description": "Related change candidates in the packet. Owner: query/incident/model incidentContextAnswerMetadata."},
                            "truncated": {"type": "boolean", "description": "Snapshot truncation flag. Owner: query/incident/model incidentContextAnswerMetadata."}
                          }
                        },
                        "partial_reasons": {"type": "array", "items": {"type": "string"}, "description": "Partial-answer reasons, empty when the packet is complete. Owner: query/querycontract/answer BuildAnswerMetadata."},
                        "recommended_next_calls": {"type": "array", "items": {"type": "object", "additionalProperties": true, "description": "Open next-call attribute map (rows carry tool, route, and reason; see answerMetadataNextCalls). Owner: query/querycontract/answer BuildAnswerMetadata over []map[string]any."}, "description": "Recommended follow-up calls, empty on this route. Owner: query/querycontract/answer BuildAnswerMetadata."}
                      }
                    },
                    "observability": {
                      "type": "object",
                      "description": "Optional bounded observability context bound to the incident's PagerDuty service or triggering rule (assets.ObservabilityEnricher over observability_assets_current and #12236 topology edges), filtered by the caller's grant. Present when bound or the read failed; a failed read keeps the packet.",
                      "properties": {
                        "status": {"type": "string", "enum": ["attached", "no_binding", "not_granted", "unavailable", "read_failed"], "description": "Enrichment status emitted as assets.EnrichmentSectionStatus."},
                        "source": {"type": "string", "description": "Read model the assets come from, observability_assets_current."},
                        "dashboards": {"type": "array", "description": "Bound dashboards, at most limit.", "items": {"type": "object", "description": "One observability dashboard row (assets.AssetRow).", "additionalProperties": true}},
                        "alert_rules": {"type": "array", "description": "Bound alert rules and active alerts, at most limit.", "items": {"type": "object", "description": "One observability rule or active alert row (assets.AssetRow).", "additionalProperties": true}},
                        "firing_alert_count": {"type": "integer", "description": "Count of active firing alerts across the returned rules."},
                        "observed_calls": {"type": "array", "description": "Bounded OBSERVED_CALLS edges linked to the incident's PagerDuty service.", "items": {"type": "object", "description": "One runtime service call edge (assets.ObservedCall).", "additionalProperties": true}},
                        "count": {"type": "integer", "description": "Total attached items."},
                        "limit": {"type": "integer", "description": "Asset bound for the section."},
                        "truncated": {"type": "boolean", "description": "True when more bound, granted items exist than limit."},
                        "binding_truncated": {"type": "boolean", "description": "True when the graph binding hit its asset bound."}
                      },
                      "required": ["status", "source", "dashboards", "alert_rules", "firing_alert_count", "observed_calls", "count", "limit", "truncated", "binding_truncated"]
                    },
                    "pagerduty_context": {
                      "type": "object",
                      "description": "Optional bounded PagerDuty service, escalation policy, sanitized on-call schedule, and recent incident context bound to the incident's service_id or escalation_policy_id (incident.FleetEnricher over pagerduty_entities_current and incidents_current), filtered by the caller's grant. On-call responders expose display names and user IDs only.",
                      "properties": {
                        "status": {"type": "string", "enum": ["attached", "no_binding", "not_granted", "unavailable", "read_failed"], "description": "Enrichment status emitted as incident.FleetEnrichmentStatus."},
                        "source": {"type": "string", "description": "Read models the items come from, pagerduty_entities_current,incidents_current."},
                        "services": {"type": "array", "description": "Bound PagerDuty services.", "items": {"type": "object", "description": "One projected PagerDuty service row (incident.FleetPagerDutyServiceRow).", "additionalProperties": true}},
                        "escalation_policies": {"type": "array", "description": "Bound PagerDuty escalation policies.", "items": {"type": "object", "description": "One projected escalation policy row (incident.FleetEscalationPolicyRow).", "additionalProperties": true}},
                        "current_on_calls": {"type": "array", "description": "Bound sanitized on-call schedules (display names and user IDs only).", "items": {"type": "object", "description": "One sanitized on-call schedule row (incident.FleetOnCallScheduleRow).", "additionalProperties": true}},
                        "recent_incidents": {"type": "array", "description": "Recent incidents affecting the bound services or escalation policies.", "items": {"type": "object", "description": "One current-state incident row (incident.FleetIncidentRow).", "additionalProperties": true}},
                        "count": {"type": "integer", "description": "Total attached items."},
                        "limit": {"type": "integer", "description": "Per-list item bound for the section."},
                        "truncated": {"type": "boolean", "description": "True when any bound list exceeded limit."},
                        "binding_truncated": {"type": "boolean", "description": "True when the graph binding hit its entity bound."}
                      },
                      "required": ["status", "source", "services", "escalation_policies", "current_on_calls", "recent_incidents", "count", "limit", "truncated", "binding_truncated"]
                    },
                    "linked_security_findings": {
                      "type": "array",
                      "description": "Bounded cloud security findings that triggered this incident through (:Incident)-[:TRIGGERED_BY_FINDING]->(:CloudSecurityFinding), at most ten, ordered by finding uid. Present only when at least one finding links; a failed graph read keeps the response and omits the section.",
                      "items": {"type": "object", "description": "One linked finding (incident/model IncidentContextLinkedFinding).", "properties": {"finding_uid": {"type": "string", "description": "Canonical CloudSecurityFinding node UID."}, "finding_id": {"type": "string", "description": "Provider-native finding identifier."}, "title": {"type": "string", "description": "Bounded finding title."}, "severity_label": {"type": "string", "description": "Normalized severity label."}, "source_service": {"type": "string", "description": "Security feed that reported the finding."}, "account_id": {"type": "string", "description": "Cloud account identifier."}, "region": {"type": "string", "description": "Cloud region."}, "finding_type": {"type": "string", "description": "Provider finding type."}, "resolution_method": {"type": "string", "enum": ["finding_id_exact", "finding_arn_exact", "account_type_time_window"], "description": "How the edge was proved."}, "source_confidence": {"type": "string", "enum": ["exact", "derived"], "description": "Exact key proof or bounded derivation."}}}
                    }
                  },
                  "required": ["query", "incident", "timeline", "related_changes", "evidence_path", "missing_evidence", "ambiguous_evidence", "offset", "truncated", "pagination", "answer_metadata"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "409": {"description": "Incident id matched multiple active provider scopes; retry with scope_id."},
          "503": {"description": "A 503 with Retry-After means a transient condition that is safe to retry: the incident context read or the scoped-token authorization read hit a stale or timed-out PostgreSQL reader; a 503 without Retry-After means a configuration state: the Postgres incident source fact read model is not configured on this API instance. No 5xx body carries backend error text. A reader-verdict 503 names capability incident.context.read in its error envelope.", "headers": {"Retry-After": {"description": "Seconds to wait before retrying. Present only on the reader-verdict 503.", "schema": {"type": "integer", "minimum": 1}}}, "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ErrorResponse"}}}}
        }
      }
    },
`
