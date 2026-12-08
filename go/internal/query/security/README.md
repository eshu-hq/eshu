# Query Security Package (`go/internal/query/security`)

Serves graph-only security posture HTTP handlers mounted onto `APIRouter` and
exposed through `coreserve.NewCoreServeMux`.

## Route Contract

- **Route**: `GET /api/v0/security/toxic-combinations`
- **Capability**: `security.toxic_combinations.list`
  - `RequiredProfile`: `local-authoritative`
  - Truth ceiling (`LocalAuthoritative` / `LocalFullStack` / `Production`): `derived`
  - `LocalLightweight`: unsupported (`501 Not Implemented`)
- **Backend Dependency**: Graph-only (`querycontract.GraphQuery`); zero `sql.DB` or Postgres dependencies.

## Query Parameters

| Parameter | Type | Validation / Bounds | Default |
|---|---|---|---|
| `account` | `string` | Optional AWS account filter (`<= 128` chars, matches `f.account_id`) | unset |
| `environment` | `string` | Optional environment filter (`<= 128` chars, matches `f.environment`) | unset |
| `min_factors` | `int` | Optional integer `1..20` (`f.factor_count >= min_factors`) | unset |
| `severity` | `string` | Optional enum `critical\|high\|medium\|low` | unset (all severities) |
| `limit` | `int` | Integer `1..100` | `25` |
| `offset` | `int` | Integer `>= 0` | `0` |

Invalid query parameters return `400 Bad Request`.

## Indexed Cypher Anchors & Tenant Isolation

All Cypher queries anchor on indexed properties of `:ToxicCombinationFinding`
(zero `AllNodesScan`, zero `NodeByLabelScan`):

1. **Empty scoped grant** (`access.Empty()`): short-circuits with `findings: []`,
   `TruthBasisNoBackendRead`, `ReasonEmptyGrantNoBackendRead`, zero graph calls.
2. **Scoped caller** (`access.Scoped()`): anchors on `f.scope_id IN $allowed_scope_ids`
   (`toxic_combination_finding_scope_id` index), populated from the full grant
   union `ownership.GrantIDs(access)` (`AllowedScopeIDs` ∪ `AllowedRepositoryIDs`)
   so repo-only and AWS-scope tokens filter consistently without empty-list
   fallbacks.
3. **Unscoped caller with `account`**: anchors on `f.account_id = $account`
   (`toxic_combination_finding_account_id` index).
4. **Unscoped caller without `account`**: anchors on `f.severity IN $severities`
   (`toxic_combination_finding_severity` index over `[$severity]` or the closed enum).

Results sort deterministically by `f.risk_score DESC, f.factor_count DESC, f.uid ASC`
and over-fetch `limit + 1` rows to populate `truncated`.

## Convergence & Cross-Domain Semantics

- **Phase 3 materialized findings** (`GET /api/v0/security/toxic-combinations`):
  written by `DomainAWSRelationshipMaterialization` per EC2-owning scope from
  committed sibling-domain Neo4j state (`CAN_PERFORM_BROAD`, `SecurityGroupRule`,
  `SSMHost*`, `AdvisoryGroup`/`RuntimeDeclaration`) with zero cross-domain write
  races and zero new migrations. Sibling domains that arrive later converge on
  subsequent EC2 generations/replays; absent optional signals are always
  surfaced in `omitted_collectors` -> `truth.omissions` rather than treated as
  safe.
- **Real-time triage** (`POST /api/v0/impact/host-blast-radius`): queries live
  committed Neo4j edges directly across all six triage sections in real time.

## Truth Omissions & Response Size Budget

When returned findings carry `omitted_collectors` (such as `ssm`, `code_or_iac`,
or `wafv2_or_cloudflare`), `truth.omissions` includes sorted `TruthOmission`
entries describing each missing optional signal. Serialized envelopes stay
strictly below `256 KiB`.
