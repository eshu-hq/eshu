# Replatforming Source-State Taxonomy and Plan Contract

Replatforming plans answer "what would it take to bring this scope under IaC management?" as a **read-only planning artifact** — observing, comparing, and staging without executing migrations. Per-item evidence uses one provider-neutral source-state taxonomy across AWS, GCP, and Azure while top-level responses follow [Truth Label Protocol](truth-label-protocol.md) and collectors retain [provider-specific facts](multi-cloud-collector-contract.md).

Implementation: `go/internal/query/iac/replatforming_source_state.go`, `replatforming_plan_contract.go`, `replatforming_plan_contract_validate.go`, and `replatforming_waves.go`.

!!! note "Cloud coverage is AWS-first"
    AWS runtime drift and source-state evidence behind `compose_replatforming_plan` is `implemented` (production-promoted). Azure and GCP equivalents are `gated` (`aws_resource_materialization` is the only promoted hashed conflict family today). See [Collector and Reducer Readiness](collector-reducer-readiness.md#readiness-vocabulary) and [Roadmap](../roadmap.md#cloud-posture-production-readiness).

## Source-State Taxonomy

| State | Meaning |
| --- | --- |
| `exact` | Provider evidence and reducer-owned canonical identity agree (for AWS: Terraform-managed across cloud, state, and config). |
| `derived` | Deterministic correlation exists, but not full direct provider-plus-config proof. |
| `partial` | Collector read only part of the configured scope or content family. |
| `ambiguous` | Multiple deterministic ownership signals conflict; must not promote to one owner. |
| `stale` | Latest accepted evidence exceeds the configured freshness window. |
| `unavailable` | Source configured but unreachable, unauthorized, or rate-limited. |
| `unsupported` | Provider, tier, API, resource family, or relationship type does not expose this evidence. |
| `unknown` | Coverage/permission gaps leave evidence unproven (fail-safe default for unrecognized input). |
| `rejected` | A safety gate rejected promotion; always wins over evidence-derived state. |

Reads must never collapse `partial`, `stale`, `unavailable`, `unsupported`, `ambiguous`, or `unknown` into silent fallback truth.

### Provider Mappings

- **AWS management status:** `managed_by_terraform` -> `exact`; `terraform_state_only`, `terraform_config_only`, `cloud_only`, `managed_by_other_iac` -> `derived`; `ambiguous_management` -> `ambiguous`; `stale_iac_candidate` -> `stale`; `unknown_management` or unrecognized -> `unknown`. Any safety-gate rejection overrides to `rejected`.
- **Multi-cloud (GCP/Azure):** `exact`, `derived`, `partial`, `stale`, `unavailable`, `unsupported` map by identity; unrecognized -> `unknown`. Providers retain `gcp_*` and `azure_*` facts.

## Plan and Migration Packet Contract (`contract_version: v1`)

- **Requested scope (`scope.kind`):** Exactly one primary anchor — `account`, `region`, `service`, `workload`, `repository`, `environment`, or `resource` — with optional narrowing fields.
- **Source layers:** Every item records its `declared_iac`, `applied_terraform_state`, `observed_provider_runtime`, and `missing_evidence` layers (each carrying a source-state value) so gaps are never misread as agreement.
- **Migration packet item:** Carries `item_id`, `provider`, `resource_type`, `stable_id`, `source_state`, provider `management_status` and `finding_kind`, `confidence`, `freshness`, `safety_gate`, `source_layers`, `owner_candidates`, optional `import_candidate`, and optional `wave_id` / `blast_radius_group`.
- **Owner candidates:** Never fabricated into a single owner. Multiple candidates of the same kind must each carry `ambiguity_reasons`; an `ambiguous` item cannot present reason-free ownership (enforced by validator).
- **Import candidates:** Either `ready` (must include a Terraform import block) or `refused` (must include `refusal_reasons` and no import block; validator rejects violations).

### Deterministic Waves and Blast-Radius Groups

Staging (`replatforming_waves.go`) is a deterministic planning hint derived strictly from evidence already in the plan (dependency path footprint, missing-evidence count, safety gate / source state, and import readiness) with sorted item IDs:

| `wave.id` | `order` | Holds |
| --- | --- | --- |
| `wave-1-early-safe` | 1 | Import-ready, low-blast-radius, non-gated items. |
| `wave-2-review` | 2 | Non-gated items needing review (refused import, weaker evidence, or larger blast radius). |
| `wave-3-blocked` | 3 (always last) | Safety-gated, `rejected`, or `ambiguous` items waiting for stronger evidence or human decision. |

Empty waves are dropped (`order` stays contiguous from 1); each wave includes a `rationale`. Blast-radius groups emit in ascending severity: `none` (weight 0), `low` (1–2), `medium` (3–5), `high` (6+) based on `dependency_paths + missing_evidence`, plus `blocked` (independent of footprint whenever safety-gated, rejected, or ambiguous). Serving routes also return bounded `wave_summaries` and `blast_radius_summaries`.

## Profile Gating, Truth Authority, and Non-Goals

- **Profile gating:** `replatforming.plan.readiness` (`specs/capability-matrix/replatforming.v1.yaml`) returns `unsupported_capability` on lightweight local profiles.
- **Truth rollup:** `source_state.TruthLevel()` maps `exact` -> `exact`, `derived`/`partial` -> `derived`, and all uncertain/unavailable/gated states -> `fallback`. Plan rollup takes the most conservative item truth and clamps to the capability's profile maximum (tests fail if `replatforming.plan.readiness` rises to `exact`).
- **Non-goals:** Never runs Terraform or migrations, never imports resources or mutates cloud state, never writes user repos, never promotes provider observations without reducer evidence, and excludes raw tags, secrets, state locators, private URLs, provider payloads, and credential names.
