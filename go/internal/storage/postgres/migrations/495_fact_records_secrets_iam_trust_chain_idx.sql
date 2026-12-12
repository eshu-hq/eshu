-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12614: partial index for the secrets/IAM trust-chain cross-scope
-- expansion read (listActiveSecretsIAMTrustChainFactsQuery in
-- storage/postgres/secrets_iam_trust_chain_evidence_loader.go). On the QA
-- read replica (fact_records 566 GB, about 48.8M rows) one 500-row first
-- page of that query exceeded a 120-second statement timeout: EXPLAIN
-- showed a nested loop over about 9.4k active generations, each an index
-- scan on fact_records_scope_generation_keyset_idx with only
-- (scope_id, generation_id) as the index condition, while fact_kind and
-- the 14 JSONB anchor predicates were heap filters, because no index was
-- keyed on or filtered to the secrets/IAM kinds. This partial index
-- covers only the 18 secrets/IAM kinds below with is_tombstone = FALSE, a
-- small fraction of fact_records (no full retained-row count across all
-- scopes and generations was measured), so an ordered scan over it
-- replaces the per-generation sweep. The (observed_at, fact_id) key matches the
-- query's ORDER BY and keyset cursor. The index carries no INCLUDE
-- columns, because the query selects payload, so no index-only scan is
-- possible and extra columns would only widen every entry.
--
-- The kind list must stay byte-identical to the query's literal IN list,
-- secretsIAMTrustChainExpansionFactKinds, and the Go bootstrap DDL
-- (secretsIAMTrustChainFactRecordReadIndexesSQL): a parameterized kind
-- filter cannot prove a partial-index predicate under a generic plan.
-- This file must remain one concurrent statement: a concurrent index
-- build cannot run inside a transaction block, and the migration
-- coordinator executes sole concurrent-index definitions in autocommit
-- mode so fact writers keep running during the build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_secrets_iam_trust_chain_idx
    ON fact_records (observed_at ASC, fact_id ASC)
    WHERE fact_kind IN (
        'aws_iam_principal',
        'aws_iam_trust_policy',
        'aws_iam_permission_policy',
        'aws_iam_policy_attachment',
        'aws_iam_permission_boundary',
        'gcp_iam_principal',
        'gcp_iam_trust_policy',
        'gcp_iam_permission_policy',
        'k8s_service_account',
        'k8s_workload_identity_use',
        'k8s_gcp_workload_identity_binding',
        'k8s_service_account_token_posture',
        'eks_irsa_annotation',
        'eks_pod_identity_association',
        'vault_auth_role',
        'vault_acl_policy',
        'vault_kv_metadata',
        'secrets_iam_coverage_warning'
    )
      AND is_tombstone = FALSE;
