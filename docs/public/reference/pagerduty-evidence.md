# PagerDuty and Incident Media Evidence Contracts

This page defines the evidence contracts for **PagerDuty incident-routing** (from Terraform declarations and state to live PagerDuty observations) and **incident media evidence** (postmortem transcripts, OCR regions, architecture/runbook diagrams, and incident review exports).

## PagerDuty Incident-Routing Evidence

Answers which PagerDuty service, escalation policy, team, integration, event orchestration, or AWS alerting route (SNS, Lambda, SSM, EventBridge, CloudWatch) connects to an incident, keeping configuration routing distinct from observed `incident.record`, `incident.lifecycle_event`, and `change.record` facts.

### Evidence Classes, Precedence, and Identity

Every PagerDuty routing fact declares one `source_class`, `source_kind`, `source_instance_id`, `scope_id`, `generation_id`, `observed_at`, `freshness_state` (`current`, `stale`, `partial`, `unknown`), `provenance`, `redaction_version`, and `outcome`:

| Source class | Source | Precedence and freshness signal |
| --- | --- | --- |
| `declared` | Terraform source, modules, tfvars, declared AWS routes | Evaluated 1st when current (repo revision, file path, module/tfvars, generation). Stale declarations never overwrite current state/live observations. |
| `applied` | Terraform state (`applied_pagerduty_resource`, `applied_alert_route`) | Evaluated 2nd (state snapshot digest, backend, workspace, serial, lineage). Confirms, contradicts, or fills gaps. |
| `observed` | Live PagerDuty API (`observed_pagerduty_service`, `observed_pagerduty_integration`, opt-in `config_validation_enabled`) + incident/change facts | Evaluated 3rd (fetch time, provider updated timestamp, rate-limit/permission coverage); supports no-IaC teams and drift detection. Webhooks are freshness triggers only. |

Declared families: `incident_routing.declared_pagerduty_{service,escalation_policy,team,integration,event_orchestration}`, `incident_routing.declared_alert_route`. Applied: `incident_routing.applied_{pagerduty_resource,alert_route}`. Observed: `incident_routing.observed_pagerduty_{service,integration}`. Any class: `incident_routing.coverage_warning`.

### Outcomes and Counting Anchors

Closed outcome vocabulary: `declared`, `applied`, `observed`, `drifted`, `stale`, `permission_hidden`, `unsupported`, `rejected`, `exact`, `derived`, `ambiguous`, `missing` (missing Jira/Terraform is valid for no-IaC incidents).

- **Counting anchors (incident-context read):** Only decodable anchors count. One readable incident beside an unreadable row returns the incident; zero readable rows return not found; two or more readable anchors return `ambiguous` (disambiguate with `scope_id`). Exception: a scoped caller omitting `scope_id` receives not found if any matched row fails decode (to avoid returning an out-of-grant survivor). A full bounded probe with one decoded anchor reports `ambiguous` because another readable anchor may sit past the limit.

### Redaction, Readiness, and Graph Materialization

- **Redaction:** Never persist or label tokens, OAuth/webhook secrets, routing/integration keys, credential-bearing URLs, payloads, responder emails/phones/names/schedules, raw incident titles, SSM/Lambda values, or real tenant/account/service names in synthetic fixtures. Fingerprint tenant-private names.
- **Readiness & satellite cutover:** PagerDuty collection runs from its extracted satellite (`eshu-hq/eshu-collector-pagerduty`; the in-tree command and binary were removed). Terraform-state applied routing, Terraform-source `PagerDutyDeclaration` rows, and optional live service/integration facts feed incident-context readbacks (intended/applied/live slots).
- **Conservative graph materialization:** Reducer writes `IncidentRoutingEvidence` nodes and `HAS_INTENDED_ROUTING` / `HAS_APPLIED_ROUTING` / `HAS_LIVE_ROUTING` edges only when all three slots converge to `exact`, or when live service evidence is `exact` with no IaC routing. Drifted, stale, permission-hidden, ambiguous, unresolved, rejected, derived, and missing rows stay provenance-only. Broader live config classes and alert-route-to-service comparison remain staged follow-ups; Helm component-extension wiring stays opt-in.

## Incident Media Evidence Contract

Incident media evidence covers postmortem recordings, transcripts, screenshots, architecture/runbook diagrams, and incident-review exports. **This contract governs correlation only** — media-derived content is documentation evidence, never canonical graph truth (`media artifact -> bounded extraction -> documentation facts -> mention candidates -> reducer comparison -> query truth label`). Missing OCR, transcription, vision, or semantic providers produce unavailable/unsupported/missing-evidence status, never fallback mentions or guessed edges.

### Source Classes and Correlation States

| Source class | Admissible output |
| --- | --- |
| `transcript_chunk`, `ocr_region`, `diagram_label`, `incident_export_text` | Documentation section, `documentation_entity_mention` / `documentation_claim_candidate` (ambiguous subjects stay `ambiguous` or `unmatched`), anchors, and warning classes. |

Optional governed `semantic.documentation_observation` rows remain separate provenance over already-extracted, policy-allowed sections and never emit deterministic mentions or claim candidates.

Correlation states: `exact`, `corroborated`, `ambiguous`, `unmatched`, `stale`, `redacted`, `unsupported`, `rejected`. Only `exact` and `corroborated` may appear beside an existing graph entity, and still as documentation evidence unless deterministic facts admit a canonical edge.

### No-Fabrication, Redaction, ACL, and Verification Rules

- **No fabrication:** Media evidence must never create/overwrite `Service`, `Repository`, `Workload`, `CloudResource`, `Deployment`, or `Incident` nodes, canonical edges, or root-cause/severity/ownership/health conclusions.
- **ACL and redaction:** All media facts inherit source artifact ACLs (enforced on every read). Prefer stable source IDs, content hashes, redaction/policy state, confidence buckets, relative anchors (page/region/element/time range), and warning counts. Never persist raw media bytes, frames, pixels, audio, provider prompts/responses, credential handles, attendee lists, meeting names, real incident titles, raw URLs, or local paths.
- **Proof boundary:** Initial proof lives in `go/tools/internal/doctruth/extractor_incident_media_test.go`. Implementation PRs require synthetic fixtures covering exact match, ambiguous same-label services, redacted secrets in screenshots, diagram-to-cloud provenance, stale postmortems, unsupported/no-provider states, permission-denied hiding, and provenance-only semantic observations, plus collector-authoring, performance, telemetry, and security gates.
