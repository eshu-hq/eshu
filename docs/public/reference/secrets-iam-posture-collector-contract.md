<!-- capability-state: id=security.hardcoded_secrets state=general_availability issue=3018 -->
# Secrets, IAM Posture, and Hardcoded Secrets Contract

This page covers the **Secrets and IAM Posture** collector/reducer contract (AWS IAM, GCP IAM, Kubernetes RBAC, Vault metadata), the minimal read-only **Vault policy** for the extracted `vault_live` satellite, and the **Hardcoded Secrets Investigation** (`security.hardcoded_secrets`) read surface over indexed content.

## Secrets and IAM Posture Collector Contract

Answers which repository, service, workload, service account, IAM role, Vault role, policy, and secret metadata path form an access path — and where that path is risky, stale, missing, or unsupported — as explainable evidence rather than a flattened verdict. Source fact schemas, envelope builders, redaction-safe IRSA/Vault join anchors, and the initial reducer trust-chain read model are implemented; do not add Helm values, runtime rows, or graph labels unless the implementing PR wires and proves that runtime surface.

### Source Lanes, Scope, and Ownership

Collectors own observation, normalization, fail-closed redaction, scope/generation identity, and stable fact keys. Reducers own cross-source joins, freshness checks, posture observations, and any future graph promotion (requires a separate ADR).

| Source lane | Scope shape | Source fact kinds (`collector_kind=secrets_iam_posture`, `source_confidence=reported`) | Reducer-owned truth |
| --- | --- | --- | --- |
| AWS IAM | `aws_iam:<partition>:<account_id>` (+ regional ext for Pod Identity/Analyzer) | `aws_iam_principal`, `aws_iam_trust_policy`, `aws_iam_permission_policy`, `aws_iam_policy_attachment`, `aws_iam_permission_boundary`, `aws_iam_instance_profile`, `aws_iam_access_analyzer_finding`, `eks_pod_identity_association` | Cross-account/confused-deputy posture, IRSA/Pod Identity joins, permission boundaries (`ListRoles`/`ListPolicies` paginated follow-ups required). |
| GCP IAM | GCP CAI project/org scope | `gcp_iam_principal`, `gcp_iam_trust_policy` (`serviceAccountTokenCreator`, `serviceAccountUser`, `workloadIdentityUser`), `gcp_iam_permission_policy`, `k8s_gcp_workload_identity_binding` | GKE Workload Identity joins (`iam.gke.io/gcp-service-account` + `roles/iam.workloadIdentityUser`), Secret Manager `secretmanager.versions.access` paths. |
| Kubernetes RBAC | `k8s:<cluster_uid>` or `<cluster_arn>` (API fingerprint fallback) | `k8s_service_account`, `k8s_rbac_role`, `k8s_rbac_binding` (keeps `RoleBinding` separate from `ClusterRoleBinding`), `k8s_workload_identity_use`, `k8s_service_account_token_posture`, `eks_irsa_annotation` | Effective namespace vs. cluster binding interpretation, workload-to-SA joins. |
| Vault | `vault:<cluster_id>:<namespace>:<mount_path>` | `vault_auth_mount`, `vault_auth_role`, `vault_acl_policy`, `vault_identity_entity`, `vault_identity_alias`, `vault_kv_metadata`, `vault_secret_engine_mount` | Kubernetes auth role joins (`bound_service_account_join_keys`), Vault policy-to-KV metadata fingerprint joins. |
| All lanes | Scope-bound | `secrets_iam_coverage_warning` | Partial, permission-hidden, stale, unsupported, unsafe, or rate-limited source state (never treated as empty success). |

Reducer outputs (read models / reducer-owned facts, not source facts): `reducer_secrets_iam_identity_trust_chain`, `reducer_secrets_iam_privilege_posture_observation`, `reducer_secrets_iam_secret_access_path`, and `reducer_secrets_iam_posture_gap`.

### Redaction, Correlation, and Telemetry Rules

- **Hard prohibitions:** Never read or persist Vault KV `/data`, AWS Secrets Manager `GetSecretValue`, SSM decrypted params, Kubernetes Secret `.data`, Terraform sensitive values, credentials, tokens, JWTs, AppRole `secret_id`, private keys, raw policy documents, cleartext Vault paths/key names, or private URLs in facts, logs, metrics, status errors, or graph properties.
- **Default representation:** Keyed HMAC/fingerprint for Vault KV paths/keys, custom metadata keys, entity/alias IDs, auth roles, and non-allowlisted K8s subjects; canonical statement summaries for IAM policies; sanitized `scheme://host/path` URLs. Cleartext metadata requires explicit scoped opt-in recorded on the fact.
- **Reducer correlation:** Expands across active generations strictly via redaction-safe join anchors (never name coincidence). Wildcard web-identity subjects or wildcard Vault auth-role selectors produce `privilege_posture_observation` only, never exact chains. Unsupported layers (uncollected Vault Enterprise namespaces, Sentinel/RGP/EGP, uncollected SCPs, IAM simulation, admission controllers) return `unsupported_capability` or partial truth.
- **Telemetry:** Low-cardinality metrics under `eshu_dp_secrets_iam_*` (`scan_total`, `source_api_calls_total`, `source_redactions_total`, `facts_emitted_total`, `source_scope_freshness_seconds`, `partial_scope_total`, `reducer_trust_chains_total`, `posture_observations_total`) with bounded enum labels only.
- **Fixture & gate matrix:** Every PR must be fixture-testable without live credentials, covering pagination, exact vs. wildcard IRSA/Vault joins, confused-deputy trust, namespaced vs. cluster RBAC, `k8s_permission_hidden`, Vault metadata-only/redacted key names, stale cross-source generations, unsupported policy layers, and token-like payload rejection across facts, logs, metrics, status, and graph properties.

## Vault Secrets/IAM Read-Only Permissions

The extracted `vault_live` satellite (`eshu-hq/eshu-collector-vault-live`) implements all seven Vault fact families using a short-lived read-only token from `token_env` and a redaction key for deterministic HMAC markers. Its client exposes **no** value-reading method (enforced by structural test). Never grant `read` on `<kv_mount>/data/*`.

Minimal read-only Vault HCL policy (`vault policy write eshu-secrets-iam-readonly secrets-iam-readonly.hcl`):

```hcl
path "sys/auth"                { capabilities = ["read", "list"] }
path "auth/+/role"             { capabilities = ["list"] }
path "auth/+/role/+"           { capabilities = ["read"] }
path "sys/policies/acl"        { capabilities = ["list"] }
path "sys/policies/acl/+"      { capabilities = ["read"] }
path "identity/entity/id"      { capabilities = ["list"] }
path "identity/entity/id/+"    { capabilities = ["read"] }
path "identity/entity-alias/id"   { capabilities = ["list"] }
path "identity/entity-alias/id/+" { capabilities = ["read"] }
path "sys/mounts"              { capabilities = ["read", "list"] }

# KV v2 METADATA ONLY — repeat per allowed <kv_mount>; NEVER grant <kv_mount>/data/*
path "<kv_mount>/metadata"     { capabilities = ["list"] }
path "<kv_mount>/metadata/*"   { capabilities = ["read", "list"] }
path "<kv_mount>/config"       { capabilities = ["read"] }
```

## Hardcoded Secrets Investigation (`security.hardcoded_secrets`)

`investigate_hardcoded_secrets` (HTTP `POST /api/v0/code/security/secrets/investigate`) is a `general_availability` read-only investigation over Eshu's Postgres content index. Every matched line is redacted in the handler before serialization (`redaction: "secret_values_replaced_with_redacted_marker"`): assignment literals keep key + operator with `[REDACTED]` value; standalone shapes (`AKIA...`, `sk_live_...`, `xox...`, PEM private-key headers) become `[REDACTED]`. Raw secret values never leave the handler.

### Finding Kinds, Confidence, Severity, and Suppression

Matched in priority order:

| `finding_kind` | Pattern | `confidence` | `severity` |
| --- | --- | --- | --- |
| `aws_access_key` | AWS access key literal (`AKIA...`) | `high` | `critical` |
| `private_key` | PEM private-key block header (`-----BEGIN ... PRIVATE KEY-----`) | `high` | `critical` |
| `slack_token` | Slack-style token (`xox...`) | `high` | `critical` |
| `api_token` | `api_key` / `apikey` / `token` assignment literal | `medium` | `high` |
| `password_literal` | `password` / `passwd` / `pwd` assignment literal | `medium` | `high` |
| `secret_literal` | `secret` / `client_secret` / `private_key` / `authorization` assignment literal | `medium` | `high` |

Findings matching `_test.`, `/testdata/`, `/fixtures/`, or `/examples/` (`test_or_fixture_path`) or containing `example`, `dummy`, `placeholder`, or `changeme` (`placeholder_literal`) are flagged `suppressed: true` with `suppression_notes` and excluded by default (`include_suppressed = false`, in which case `coverage.suppressed_count` is `0` because suppressed rows are filtered out before counting; pass `include_suppressed = true` to inspect them).

### Storage, Side-Table Rebuilds, and API Schema

- **Side table (`content_file_secret_lines`, migration 138):** Maintained via Postgres triggers on `content_files` and read as an ordered primary-key scan stopping at `limit` (Go definitions are test-bound to the SQL derivation function `eshu_secret_line_findings`).
- **Rebuild fallback:** During `eshu-bootstrap-index` bulk load or migration 235 re-derivation (`content_file_secret_lines_state.state != 'ready'`), reads fall back to `legacy_scan` over `content_files` (same findings and order, labeled in `coverage.read_path` and `truth.reason`) until `bootstrap-index` finalizes or the reducer rebuilds and publishes the table (~28s per 100k files).
- **Request inputs:** Optional `repo_id`, `language`, `finding_kinds[]` (unknown values rejected; empty searches all), `include_suppressed` (`false` default), `limit` (`25` default, clamped to `200`), `offset` (`0..10000`).
- **Response fields:** `findings[]` (`rank`, `repo_id`, `relative_path`, `language`, `line_number`, `finding_kind`, `confidence`, `severity`, `redacted_excerpt`, `suppressed`, `suppression_notes`, `source_handle`), `recommended_next_calls` (`build_evidence_citation_packet`, or `investigate_code_topic` when empty), `count`, `limit`, `offset`, `truncated`, `source_backend` (`postgres_content_store`), and `coverage`.

## Related Docs

- [Security Intelligence](security-intelligence.md)
- [Service Runtimes](../deployment/service-runtimes.md)
- [Bootstrap Runtime Services](../deployment/service-runtimes-bootstrap.md)
- [Collector and Reducer Readiness](collector-reducer-readiness.md)
- [Fact Envelope Reference](fact-envelope-reference.md)
