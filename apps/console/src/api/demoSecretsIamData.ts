// api/demoSecretsIamData.ts
// Synthetic demo fixtures for /api/v0/secrets-iam/* routes. All account IDs,
// join keys, fingerprints, and scopes are synthetic.

export interface DemoTrustChainRow {
  readonly chain_id: string;
  readonly confidence: string;
  readonly evidence_fact_ids: readonly string[];
  readonly iam_role_fingerprint: string;
  readonly missing_evidence: readonly string[];
  readonly scope_id: string;
  readonly service_account_join_key: string;
  readonly source_generations: readonly string[];
  readonly source_scopes: readonly string[];
  readonly state: string;
  readonly vault_mount_join_key: string;
  readonly vault_policy_join_keys: readonly string[];
  readonly vault_role_join_key: string;
  readonly workload_kind: string;
  readonly workload_object_id: string;
}

export interface DemoAccessPathRow {
  readonly capabilities: readonly string[];
  readonly chain_id: string;
  readonly confidence: string;
  readonly evidence_fact_ids: readonly string[];
  readonly kv_path_fingerprint: string;
  readonly path_id: string;
  readonly scope_id: string;
  readonly state: string;
  readonly vault_mount_join_key: string;
  readonly vault_policy_join_key: string;
}

export interface DemoPrivilegeRow {
  readonly confidence: string;
  readonly evidence_fact_ids: readonly string[];
  readonly observation_id: string;
  readonly reason: string;
  readonly risk_type: string;
  readonly scope_id: string;
  readonly severity: string;
  readonly state: string;
  readonly subject_fingerprint: string;
}

export interface DemoGapRow {
  readonly evidence_fact_ids: readonly string[];
  readonly gap_id: string;
  readonly gap_type: string;
  readonly missing_evidence: readonly string[];
  readonly reason: string;
  readonly scope_id: string;
  readonly service_account_join_key: string;
  readonly state: string;
  readonly unsupported_layers: readonly string[];
}

export const DEMO_TRUST_CHAINS: readonly DemoTrustChainRow[] = [
  {
    chain_id: "chain:001",
    confidence: "high",
    evidence_fact_ids: [
      "fact:k8s:sa:checkout",
      "fact:iam:role:checkout",
      "fact:vault:role:checkout",
    ],
    iam_role_fingerprint: "iam-role:sha256:checkout-prod",
    missing_evidence: [],
    scope_id: "scope-prod",
    service_account_join_key: "k8s:prod/checkout:checkout-sa",
    source_generations: ["gen:2026-01-15:01"],
    source_scopes: ["scope-prod"],
    state: "exact",
    vault_mount_join_key: "vault:auth/kubernetes-prod",
    vault_policy_join_keys: ["vault:policy/checkout-kv-read", "vault:policy/shared-certs"],
    vault_role_join_key: "vault:role/checkout-prod",
    workload_kind: "Deployment",
    workload_object_id: "workload:checkout-service",
  },
  {
    chain_id: "chain:002",
    confidence: "medium",
    evidence_fact_ids: ["fact:k8s:sa:payments", "fact:iam:role:payments"],
    iam_role_fingerprint: "iam-role:sha256:payments-prod",
    missing_evidence: ["vault_auth_role_binding"],
    scope_id: "scope-prod",
    service_account_join_key: "k8s:prod/payments:payments-sa",
    source_generations: ["gen:2026-01-15:01"],
    source_scopes: ["scope-prod"],
    state: "partial",
    vault_mount_join_key: "vault:auth/kubernetes-prod",
    vault_policy_join_keys: ["vault:policy/payments-kv-read"],
    vault_role_join_key: "vault:role/payments-prod",
    workload_kind: "Deployment",
    workload_object_id: "workload:payments-api",
  },
  {
    chain_id: "chain:003",
    confidence: "low",
    evidence_fact_ids: ["fact:k8s:sa:ledger"],
    iam_role_fingerprint: "iam-role:sha256:ledger-prod",
    missing_evidence: ["iam_trust_policy_statement"],
    scope_id: "scope-prod",
    service_account_join_key: "k8s:prod/ledger:ledger-sa",
    source_generations: ["gen:2026-01-15:01"],
    source_scopes: ["scope-prod"],
    state: "permission_hidden",
    vault_mount_join_key: "",
    vault_policy_join_keys: [],
    vault_role_join_key: "",
    workload_kind: "StatefulSet",
    workload_object_id: "workload:ledger-service",
  },
];

export const DEMO_ACCESS_PATHS: readonly DemoAccessPathRow[] = [
  {
    capabilities: ["read", "list"],
    chain_id: "chain:001",
    confidence: "high",
    evidence_fact_ids: ["fact:vault:policy:checkout", "fact:vault:kv:checkout"],
    kv_path_fingerprint: "kv:sha256:secret/data/checkout/*",
    path_id: "path:001",
    scope_id: "scope-prod",
    state: "exact",
    vault_mount_join_key: "vault:auth/kubernetes-prod",
    vault_policy_join_key: "vault:policy/checkout-kv-read",
  },
  {
    capabilities: ["read"],
    chain_id: "chain:001",
    confidence: "high",
    evidence_fact_ids: ["fact:vault:policy:certs", "fact:vault:kv:certs"],
    kv_path_fingerprint: "kv:sha256:pki/data/shared-tls",
    path_id: "path:002",
    scope_id: "scope-prod",
    state: "exact",
    vault_mount_join_key: "vault:auth/kubernetes-prod",
    vault_policy_join_key: "vault:policy/shared-certs",
  },
  {
    capabilities: ["read", "update"],
    chain_id: "chain:002",
    confidence: "medium",
    evidence_fact_ids: ["fact:vault:policy:payments"],
    kv_path_fingerprint: "kv:sha256:secret/data/payments/stripe",
    path_id: "path:003",
    scope_id: "scope-prod",
    state: "partial",
    vault_mount_join_key: "vault:auth/kubernetes-prod",
    vault_policy_join_key: "vault:policy/payments-kv-read",
  },
];

export const DEMO_PRIVILEGE_OBSERVATIONS: readonly DemoPrivilegeRow[] = [
  {
    confidence: "high",
    evidence_fact_ids: ["fact:iam:policy:payments-wildcard"],
    observation_id: "obs:001",
    reason: "IAM role grants wildcard kms:Decrypt across all keys in account 111111111111.",
    risk_type: "wildcard_action",
    scope_id: "scope-prod",
    severity: "high",
    state: "exact",
    subject_fingerprint: "iam-role:sha256:payments-prod",
  },
  {
    confidence: "medium",
    evidence_fact_ids: ["fact:vault:policy:payments-write"],
    observation_id: "obs:002",
    reason: "Vault policy allows update capability on runtime secret prefix.",
    risk_type: "broad_secret_write",
    scope_id: "scope-prod",
    severity: "medium",
    state: "partial",
    subject_fingerprint: "vault:policy/payments-kv-read",
  },
];

export const DEMO_POSTURE_GAPS: readonly DemoGapRow[] = [
  {
    evidence_fact_ids: ["fact:gap:payments:001"],
    gap_id: "gap:001",
    gap_type: "missing_evidence",
    missing_evidence: ["vault_auth_role_binding"],
    reason: "Kubernetes auth role binding was not observed in the active Vault generation.",
    scope_id: "scope-prod",
    service_account_join_key: "k8s:prod/payments:payments-sa",
    state: "unresolved",
    unsupported_layers: [],
  },
  {
    evidence_fact_ids: ["fact:gap:ledger:002"],
    gap_id: "gap:002",
    gap_type: "permission_hidden",
    missing_evidence: ["iam_trust_policy_statement"],
    reason: "Collector lacked iam:GetRole permission on ledger role in account 111111111111.",
    scope_id: "scope-prod",
    service_account_join_key: "k8s:prod/ledger:ledger-sa",
    state: "permission_hidden",
    unsupported_layers: ["vault_auth_mount"],
  },
];

export const DEMO_S3_GRANT_POSTURE = {
  total_grants: 4,
  public_grants: 1,
  cross_account_grants: 2,
  service_principal_grants: 1,
  grants_by_outcome: [
    { bucket: "allow_cross_account", count: 2 },
    { bucket: "allow_public", count: 1 },
    { bucket: "allow_service", count: 1 },
  ],
  grants_by_resolution_mode: [
    { bucket: "exact_bucket_policy", count: 3 },
    { bucket: "partial_condition", count: 1 },
  ],
} as const;
