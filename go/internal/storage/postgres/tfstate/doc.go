// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package tfstate reads Terraform-state backend facts and drift evidence
// for collectors, the reducer, and the AWS runtime-drift consumer. It owns
// two read surfaces over ingestion_scopes, scope_generations, and
// fact_records:
//
//   - Backend facts: TerraformStateBackendFactReader (S3, local, and
//     Terragrunt candidates plus filter/interpolation enrichment),
//     PostgresTerraformBackendQuery (single and batched canonical backend rows),
//     TerraformStatePriorSnapshotReader,
//     TerraformStateGitReadinessChecker, repo_config_fingerprint helpers
//     (SummarizeRepoTerraformConfig, ActiveRepoTerraformConfigForOverlayQuery),
//     and repo_config_targets helpers (EvaluateRepoReopenTargets,
//     PersistRepoReopenFingerprintInTx).
//   - Drift evidence: PostgresDriftEvidenceLoader.LoadDriftEvidence joins
//     config (terraform_resources), state (terraform_state_resources), and
//     prior-config addresses into per-address drift rows, and
//     LoadExternalModuleCalls preserves external module metadata
//     (external_registry, external_git, external_archive, cross_repo_local).
//   - Cross-stack correlation evidence: CrossStackStore loads bounded,
//     keyset-paginated active mode='data' reads, module-prefixed physical-anchor
//     matches, data.terraform_remote_state backend resolutions (state attributes
//     or literal-only repo HCL fallback), and candidate-address-filtered,
//     keyset-paginated unredacted tag observations with snapshot lineage
//     recovered from active terraform_state_snapshot facts for
//     reducer/cloud/tfstate Phase 2.
//   - Remote-state index: PostgresTerraformBackendQuery.LoadTerraformRemoteStateIndex
//     (#12701) scans active, non-tombstoned file facts holding a
//     terraform_remote_state data source (served by the migration-496 partial
//     index fact_records_terraform_remote_state_readers_idx), then resolves
//     owners for only the read keys through the canonical backend rows. The
//     deferred relationship backfill calls it once per pass, and keys its
//     same-generation retraction (#12724) on each read's observed reader
//     scope and generation, so a read must carry them to ever be retracted.
//
// Terraform-state fact reads prune List partitions with
// (domain_family = 'code' OR domain_family IS NULL) on git file/repository
// scans and 'cloud_infra' on terraform_state_candidate and
// terraform_state_snapshot scans (#13038). Cross-stack correlation and
// drift-evidence fact_records reads also prune by domain_family (#13119):
// cloud_infra for terraform_state_* scans and code for git file scans.
// Canonical backend generation
// discovery is scoped to collector_kind = 'git'. The six backend-context
// readers (including ActiveTerraformBackendFactsByFilterQuery) detoast fact
// payloads once in their outer projection with
// CROSS JOIN LATERAL (SELECT <alias>.payload #> '{}' AS payload OFFSET 0)
// plus jsonb_to_record; every WHERE payload predicate still names the fact
// alias directly so the migration 273, 276, and 496 partial-index
// predicates keep matching.
//
// The loader takes only db.Queryer and fails closed on a nil DB. Three
// loader methods stay exported because the root AWS runtime-drift consumer
// (still in package postgres until its own move) calls them directly:
// UnresolvedRecorder, BuildModulePrefixMap, and LoadConfigByAddress.
// CoerceJSONString stays exported because the root aws, cloud, and identity
// families call it through the root compat forwarder.
//
// Caller invariants: pass a bounded db.Queryer; the SQL constants in
// backend_queries.go, cross_stack_lookup_sql.go, and drift_evidence_sql.go
// are the shipped statements — predicate or column changes need their own issue
// with EXPLAIN proof per eshu-postgres-rigor. flattenStateAttributes must
// stay byte-identical in behavior to the parser's ctyValueToDriftString
// (pinned by drift_evidence_cross_package_encoding_test.go).
// Every canonical-backends read also records
// eshu_dp_terraform_backend_canonical_read_duration_seconds with the closed
// (read, caller, outcome) labels: set Caller to a TerraformBackendCaller*
// constant at the wiring site (anything else reports unknown).
// This package must not import the parent postgres package.
package tfstate
