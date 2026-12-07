// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloud implements Postgres-backed lookup stores for AWS reducer
// joins spanning ingestion scopes:
//
//   - [RelationshipTargetStore] implements [cloudjoin.SiblingTargetLoader] and
//     [cloudjoin.SiblingScopeLister] for same-(account_id, region) sibling AWS
//     target resolution and cheap readiness polling in
//     aws_relationship_materialization across active service-sliced scopes.
//   - [ECSTfstateStore] implements [cloudjoin.ECSTfstateLookup] for bounded
//     active-generation terraform_state_resource reads in ecs_binding, using
//     [tfstatebackend.Resolver] when configured to resolve the owning
//     repository and flagging ambiguous owners (RepoAmbiguous = true) rather
//     than reading nonexistent repository keys on terraform_state_resource facts.
//
// Reads remain strictly bounded by (account_id, region) or explicit service
// names and active scope generations, anchor on indexed predicates
// (ingestion_scopes_aws_account_region_idx,
// fact_records_aws_resource_target_keys_v1_idx, and
// fact_records_terraform_state_ecs_service_name_idx), and every query error
// fails closed rather than degrading silently to an empty snapshot.
package cloud
