# Hosted Retention, Deletion, and Redaction Policy

Hosted governance uses this policy contract to decide what can be retained, redacted, hashed, tombstoned, or deleted across data classes and surfaces (`go/internal/security/redact.HostedGovernanceRegistry`). It preserves Eshu's facts-first model: source facts record observations, tombstones and stale states record removal, reducers own retraction, and read surfaces expose bounded deletion states rather than false negatives.

## Retention and Deletion Invariants

- **No fabricated truth:** Removed objects report `deleted`, `retention_expired`, `source_acl_revoked`, `tombstone_only`, or `graph_rebuild_required` until reducer repair and graph rebuild prove the new state.
- **Sensitive material first:** Delete raw content, prompts, provider responses, credentials, private URLs, source payloads, and direct personal identifiers first; retain durable correctness metadata (stable hashes, source/credential-source classes, policy revision hashes, generation IDs, reason codes, counts, timestamps, redaction markers) only when policy allows.
- **Scoped retention and backup replay:** Evaluate deadlines per data class and scope; backup restores must replay deletion, tombstone, and retention-expiry markers before becoming queryable.

## Data Class Matrix

| Data class | Retention posture | Deletion behavior |
| --- | --- | --- |
| Raw source content | Minimum indexing window only unless private operator policy allows longer. | Delete or overwrite with redaction marker before graph/read-model repair. |
| Redacted excerpts | Retain only with redaction version, source class, freshness, and policy revision. | Delete when policy disallows; keep tombstone reason. |
| Fact payloads | Metadata facts may remain; sensitive fields redacted/hashed/dropped by schema. | Write tombstones or retention-expired markers; do not erase history silently. |
| Semantic observations / hints | Optional non-canonical evidence with policy, prompt version, profile class, freshness, redaction metadata. | Mark stale on source change/delete; delete hints when ACL, retention, or profile policy disallows. |
| Provider prompts & responses | Never retained in hosted shared artifacts (nor error bodies, request IDs, credential URLs). | Delete immediately; retain only safe hashes or reason classes. |
| Provider metadata | Low-cardinality provider kind, profile/credential-source class, policy/budget state, redaction version. | Remove handles on profile removal unless audit allows hashed profile IDs. |
| Governance audit events | Redacted events (actor class/hash, decision, reason, policy revision, timestamp). | Expire event bodies after audit window; keep aggregate counts if allowed. |
| Graph projections | Reducer-owned derived state (not the source of retention truth). | Retract or rebuild from active facts + tombstones. |
| Status rows & backups | Bounded counts/reason codes; private operator backup policy. | Report progress without raw IDs/payloads; replay deletion markers on restore. |

## Deletion and Offboarding Triggers

| Trigger | Required behavior |
| --- | --- |
| Tenant / workspace offboarding | Stop claims, deny scoped reads, disable provider/extension egress, write offboarding marker, delete sensitive/semantic payloads, run reducer repair and graph rebuild. |
| Repository removal | Stop ingestion/claims, tombstone active repo facts, delete raw content/read-model payloads, return stale/deleted until graph repair completes. |
| Source document removal / ACL revocation | Keep deletion distinct from ACL revocation (`source_acl_revoked` never infers deletion); stop reads/provider work and preserve only policy-allowed repair metadata. |
| Provider profile / extension / collector removal | Stop new claims/work, mark pending/prior semantic evidence stale, reap stale claims; do not delete source facts solely on collector removal. |

### Collector Deselection Observation Sweep

Git collector deselection surfaces as `not_selected` freshness and never triggers repository removal. Expired `repository_selection_observations` rows read `unknown` immediately and are deleted after a 7-day grace past their liveness window on shard 0 (<= 500 rows/batch, <= 10,000 rows/cycle, after any non-store-error cycle including truncated listings). Active selectors advance `repository_selectors.last_cycle_at` on every cycle (including guard-tripped cycles); `not_listed` rows are reclaimed only once their selector's marker is missing or older than liveness + 7-day grace (abandoned selector) so the mass-miss guard preserves exclusion history across short outages. Never touches live rows, `ingestion_scopes`, facts, or the graph. Metrics: `eshu_dp_collector_repository_selection_observations_deleted_total` and `eshu_dp_collector_repository_selection_not_listed_reclaimed_total`.

## Tombstones, Transition Order, and Status Readbacks

Tombstones carry only safe fields: fact kind/source class, stable hash/generation ID, policy revision hash, reason (`source_deleted`, `retention_expired`, `source_acl_revoked`, `offboarded`), timestamps, and repair/rebuild status. API/MCP reads return a bounded stale/deleted envelope with next checks (`check_deletion_status`, `wait_for_reducer_repair`, `request_reindex`).

Transition order: (1) stop new governed work, (2) delete/redact sensitive payloads, (3) write tombstones/expiry markers, (4) reopen consuming reducer domains, (5) rebuild graph/read models, (6) mark complete only when queue, reducer, and graph agree.

Status exposes only bounded fields — `retention_mode` (`metadata_only`, `configured`, `disabled`, `not_configured`, `stale`, `invalid`), `deletion_state` (`not_requested`, `pending`, `running`, `blocked`, `repairing_graph`, `complete`, `failed`), aggregate counts, policy revision hash, oldest pending age, last completed timestamp, and reason codes (`retention_policy_missing`, `deletion_policy_missing`, `source_acl_revoked`, `source_deleted`, `retention_expired`, `graph_rebuild_required`, `backup_retention_pending`, `audit_retention_expired`):

```bash
export ESHU_SERVICE_URL=https://eshu.example.com
curl -fsS -H "Authorization: Bearer $ESHU_API_KEY" "$ESHU_SERVICE_URL/api/v0/status/governance"
```

Public-safe retention proof gate: `scripts/verify/hosted-governance-retention-proof.sh` (validates bounded readback and summary hygiene; does not claim runtime deletion enforcement).

## Hosted Redaction Registry (`HostedGovernanceRegistry`)

`go/internal/security/redact.HostedGovernanceRegistry` defines the shared negative-leakage contract across all hosted surfaces. Source-specific packages keep their own schema-aware redaction rules and tests.

- **Forbidden raw classes (every surface):** raw tokens, provider keys, prompts/provider payloads, private URLs, secret values, direct personal identifiers, private source identifiers.
- **Safe bounded classes:** `credential source kind`, `source class`, `actor class`, `reason code`, `policy state`, `collector kind` (all surfaces). Logs, graph properties, and docs examples also allow `provider profile id`, `tenant/workspace id`, and `redaction marker`. Facts, status errors, API/MCP bodies, console surfaces, audit events, and onboarding artifacts additionally allow `credential reference`. **Metric labels** deliberately exclude credential references, provider profile IDs, tenant/workspace IDs, and redaction markers to prevent high-cardinality leakage.
- **Canary proof:** Use `Registry.AssertNoForbiddenCanary(surface, payload)` in unit tests (reports surface and leaked class without echoing raw values), and verify operator proof bundles with:

```bash
scripts/verify/hosted-governance-negative-leakage-proof.sh \
  --manifest leakage-proof.json \
  --output-json leakage-proof.summary.json \
  --output-markdown leakage-proof.summary.md
```

When adding a surface or class, update `go/internal/security/redact/registry.go`, `go/internal/security/redact/registry_test.go`, and this page in the same PR.
