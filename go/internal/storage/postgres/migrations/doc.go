// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package migrations owns the embedded Postgres bootstrap SQL files and the
// ordered Definition list root's postgres package applies.
//
// It carries the //go:embed *.sql directive so this directory stays the
// single source of truth for both the embedded bytes and the ordering logic
// (#6693 decision D2). Root's schema.go keeps postgres.Definition and
// postgres.BootstrapDefinitions as a type alias and thin forwarder so every
// external caller keeps compiling unchanged. It also exports single-source
// Wave 2A (v1.0 squash, Option A) collapsed the pre-squash sequence into
// 001_baseline.sql (full + a committed deferred variant body),
// 002_baseline_public_only.sql (PublicOnly authority baseline), and
// 003_kubernetes_live_object_ownership_current.sql (renamed 558, verbatim),
// followed by post-baseline additive migrations (004+, starting with
// 004_security_alert_reconciliations_current.sql,
// 005_dns_records_current_provider_keyset_idx.sql,
// 006_security_alert_reconciliations_current_backfill.sql,
// 007_harden_security_definer_search_path.sql,
// 008_fact_records_active_fact_kind_idx_parent.sql, concurrent leaf builds
// 009-016, 017_fact_records_active_fact_kind_idx_attach.sql,
// 018_fact_records_active_fact_kind_idx_drop_v1.sql,
// 019_fact_records_active_fact_kind_idx_v2_parent.sql, concurrent v2 leaf
// builds 020-027, 028_fact_records_active_fact_kind_idx_v2_attach.sql,
// 029_relationship_reference_salt_gitfs_nonempty.sql,
// 030_shared_projection_intents_projection_epoch.sql,
// 031_shared_projection_intents_repo_dep_epoch_idx.sql,
// 032_relationship_reference_structured_iac_nonempty.sql,
// 033_rule_pack_registry.sql, and
// 034_fact_domain_family_canonical_cloud_incident.sql).
// Regenerate with scripts/generate-postgres-v1-baseline.sh; never hand-edit
// a shipped baseline. It also exports single-source
// index-expression helpers (CloudResourceOwnerSearchTextSQL,
// CloudResourceOwnerSearchPartialWhere, CloudResourceOwnerSearchPartialWhereSQL,
// ContentFilesSourceOnlyPredicateSQL, ContentEntitiesNonLockfilePredicateSQL,
// CloudResourceOwnerAttrsPartialWhere, CloudResourceOwnerAttrsPartialWhereSQL,
// CloudResourceOwnerAttrsTextSQL) shared between migration shape tests and
// query builders.
package migrations
