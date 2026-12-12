// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// secretsIAMTrustChainExpansionIndexName is the partial index backing the
// secrets/IAM trust-chain cross-scope expansion read (#12614).
const secretsIAMTrustChainExpansionIndexName = "fact_records_secrets_iam_trust_chain_idx"

// secretsIAMTrustChainFactRecordReadIndexesSQL serves the expansion query in
// secrets_iam_trust_chain_evidence_loader.go. Secrets/IAM facts are a few
// thousand rows inside a tens-of-millions-row fact_records table, so the
// partial predicate keeps the index tiny while the (observed_at, fact_id)
// key matches the query's ORDER BY and keyset cursor, letting a page start
// from this index instead of driving a nested loop over every active
// generation through fact_records_scope_generation_keyset_idx with the kind
// and payload predicates demoted to heap filters. scope_id and
// generation_id ride along so the seed-generation exclusion and the
// active-generation EXISTS probe can be evaluated before any heap fetch for
// rows they reject. The kind list must stay byte-identical to
// secretsIAMTrustChainExpansionFactKinds, the query's literal IN list, and
// migration 495, which builds the index concurrently on existing
// deployments; drift in any one of them makes the index unusable.
const secretsIAMTrustChainFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_secrets_iam_trust_chain_idx
    ON fact_records (observed_at ASC, fact_id ASC)
    INCLUDE (scope_id, generation_id)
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
`
