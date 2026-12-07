// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloud implements Postgres-backed lookup stores for AWS reducer
// joins spanning ingestion scopes:
//
//   - [RelationshipTargetStore] implements [cloudjoin.SiblingTargetLoader],
//     [cloudjoin.SiblingScopeLister], [cloudjoin.GlobalExposureTargetLoader],
//     and [cloudjoin.CloudflareWAFLoader] for same-(account_id, region) sibling
//     AWS target resolution, cheap readiness polling, committed aws-global
//     CloudFront/WAFv2 target loading, and active Cloudflare WAF ruleset
//     loading in aws_relationship_materialization across active sliced scopes.
//   - [ECSTfstateStore] implements [cloudjoin.ECSTfstateLookup] for bounded
//     active-generation terraform_state_resource reads in ecs_binding, using
//     [tfstatebackend.Resolver] when configured to resolve the owning
//     repository and flagging ambiguous owners (RepoAmbiguous = true) rather
//     than reading nonexistent repository keys on terraform_state_resource facts.
//
// Reads remain strictly bounded by (account_id, region), explicit defaults
// (2000 aws-global targets, 100 active Cloudflare scopes / 2000 Cloudflare WAF
// rulesets; `limit+1` fetch with `Truncated` result flags and WARN logging on
// overflow), or active scope generations, with a 30s per-store TTL cache on
// default-limit Cloudflare WAF ruleset reads (defensive copy, honors ctx.Err(),
// override via RelationshipTargetStore.CloudflareWAFCacheTTL). Queries stamp
// bounded db.WithQuerySummary read labels
// (aws_relationship_candidate_sibling_scopes,
// aws_relationship_load_sibling_targets,
// aws_relationship_load_global_exposure_targets,
// aws_relationship_load_cloudflare_waf_scopes,
// aws_relationship_load_cloudflare_waf_rulesets, and
// aws_ecs_list_tfstate_claims) on postgres.query spans, anchor on indexed
// predicates (ingestion_scopes_aws_account_region_idx,
// ingestion_scopes_source_idx, fact_records_scope_generation_idx,
// fact_records_aws_resource_target_keys_v1_idx, and
// fact_records_terraform_state_ecs_service_name_idx), and every query error
// fails closed rather than degrading silently to an empty snapshot.
package cloud
