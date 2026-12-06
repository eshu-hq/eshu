// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloud implements Postgres-backed lookup stores for AWS reducer
// joins spanning ingestion scopes:
//
//   - [RelationshipTargetStore] implements [cloudjoin.SiblingTargetLoader] for
//     same-(account_id, region) sibling AWS target resolution in
//     aws_relationship_materialization across active service-sliced scopes.
//   - [ECSTfstateStore] implements [cloudjoin.ECSTfstateLookup] for bounded
//     active-generation terraform_state_resource reads in ecs_binding.
//
// Reads remain strictly bounded by (account_id, region) or explicit service
// names and active scope generations, and every query error fails closed
// rather than degrading silently to an empty snapshot.
package cloud
