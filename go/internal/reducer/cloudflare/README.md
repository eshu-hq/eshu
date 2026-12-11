# internal/reducer/cloudflare

`reducer/cloudflare` implements `DomainCloudflareResourceMaterialization`, binding
all eight `cloudflare_*` fact kinds through typed `schemadecode` wrappers,
materializing `:CloudResource` nodes (`provider = "cloudflare"`), correlating
proxied DNS targets against active-generation AWS/GCP origin candidates into
`FRONTED_BY` / `ROUTES_TO` Neo4j edges, and evaluating origin-bypass posture.

## Exported Surface

- `MaterializationDomainDefinition` — additive domain contract for
  `DomainCloudflareResourceMaterialization` (including `AWSResourceMaterialization`
  and `GCPResourceMaterialization` cross-scope completion dependencies).
- `OriginCandidateLookup` & `CloudflareGraphWriter` — Postgres origin-candidate
  read port (`pgcloudflare.OriginCandidateSet`) and Cypher graph writer port.
- `Handler` — idempotent generation-scoped reducer handler (`Handle`) with
  `CloudResourceNodeRetracter` node retraction and same-generation refresh/wake
  edge retraction.
- `EvaluateOriginBypassPosture` & `ResolveOriginCandidates` — pure origin
  correlation and origin-bypass evaluation entry points (`OriginPostureReason*`).

## Invariants

- Every materialized `:CloudResource` row (zones, DNS records, WAF rulesets,
  Zero Trust tunnels, Access apps, Logpush jobs) emits the shared
  `cloudinventory` canonical `cloud_resource:<sha256>` UID and preserves
  `payloadcore.SourceOrderKeyField` (`"source_order_key"`) so
  `graphowner.CloudResourceGatedWriter` advances `winning_row` across
  generations, `LiveAdmissionCloudUIDs` protects sibling-admitted nodes, and
  disappeared UIDs retract across generations via
  `factload.RetractDeadCloudResourceNodes`.
- Edge-secret header extraction requires `phase = "http_request_late_transform"`
  and a header-setting `action` (`"rewrite"`, `"set"`, `"add"`), never `"remove"`,
  `"delete"`, or empty actions; ALB header matching requires `field = "http-header"`,
  non-empty Cloudflare `edgeSecretHeaders`, and concrete non-wildcard header values.
  Because collector zero-secret redaction retains header names in
  `ModifiedHeaderNames` while stripping header values, an ALB whose forwarding rules
  all enforce one matching header name without unguarded default forwards fails closed
  to `origin_bypass_state = "unknown"`, `origin_bypass_risk = false`, and reason
  `edge_header_name_enforced_value_unverified` (`protected` is reserved for verified
  origin-IP restrictions).
- CIDR protection checks full prefix containment against canonical private, loopback,
  link-local, ULA, and Cloudflare IPv4/IPv6 ranges rather than base IP checks alone;
  unexpanded AWS managed `prefix_list` SG rules fail closed to `unknown`
  (`origin_security_group_unresolved_prefix_list`) unless another rule already
  proves open internet exposure.
- Unproxied (`proxied = false`) and redacted (`target_redacted = true`) DNS
  records never emit `FRONTED_BY` or origin `ROUTES_TO` edges.
- Shared or ambiguous IP/hostname matches refuse edge emission cleanly
  (`ambiguous_origin_match`) rather than fabricating cross-cloud edges.
- Step 1 origin-candidate query truncation (`CandidatesTruncated`) fails closed
  on both edges (`FRONTED_BY`/`ROUTES_TO`, empty `matched_origin_uid`) and bypass
  posture (`unknown`/`origin_evidence_truncated`); Step 2 listener/rule/SG
  truncation (`SecurityEvidenceTruncated`) writes the uniquely matched origin
  edges while failing closed on bypass posture; missing security-group/listener
  evidence produces conservative `unknown` posture (`origin_bypass_risk = false`),
  and non-ALB/ELB origins report `origin_bypass_check_not_applicable_to_origin_type`.
- Retries and any same-generation requeue (`AttemptCount > 1` or non-empty
  `RequeueReason`, covering `completion_wake`, `cross_scope_replay`,
  `admin_reopen`, `maintenance_reopen`, and `recovery_redrive`) retract
  same-generation `FRONTED_BY`/`ROUTES_TO` edges before re-writing so externally
  removed or moved AWS/GCP origins leave no stale same-generation edges.
- WAF ruleset rows project `zone_id`, `zone_name`, `zone_uid`, `phase`, `ruleset_kind`,
  `rule_count`, `enabled_rule_count`, `managed_ruleset_refs`, and JSON-encoded
  `action_counts_json` / `rule_summaries_json` (bounded per-rule metadata from
  the collector fact; raw rule expressions are never stored) onto the
  `cloudflare_waf_ruleset` `:CloudResource` node, with absent values clearing
  stale properties on superseding generations. A zone-scoped ruleset also
  emits an `IN_ZONE` edge to its parent `cloudflare_zone` node, derived from
  the same `(account_id, zone_id)` identity as the zone node itself.

## Verification

```bash
GOTOOLCHAIN=go1.26.12 go -C go test -race -count=1 ./internal/reducer/cloudflare/...
```
