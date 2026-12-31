// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package drift owns the Postgres delta-overlay readers, runtime trigger,
// provider-neutral multi-cloud drift evidence loader, and active drift-finding
// stores for Eshu's Terraform config-vs-state and multi-cloud runtime drift
// domains. It is a leaf of storage/postgres and never imports the parent
// postgres package.
//
// [TerraformDriftOverlay] implements tfstatebackend.TerraformBackendQuery,
// tfstatebackend.BatchTerraformBackendQuery,
// tfstatebackend.StateKeyBackendQuery, and coretfstate.BackendFactReader over
// facts/overlay repeatable-read snapshots, merging base-full generations under
// delta-active repository scopes, and exposes LoadDriftConfig for overlaid
// config-resource reads with fail-closed anchor-generation verification.
//
// [ConfigStateDriftRuntimeTrigger] enqueues idempotent config_state_drift
// intents on state_snapshot activation and evaluates fingerprint-gated
// repository Terraform config changes to flag in-flight items, reopen
// succeeded items, or enqueue missing state_snapshot drift work in one
// lock-ordered transaction (#5593, #12217).
//
// [PostgresMultiCloudRuntimeDriftEvidenceLoader] joins observed AWS, GCP, and
// Azure inventory facts, active Terraform state rows keyed on canonical
// cloud_resource_uid, and owning Terraform config snapshots.
// [MultiCloudRuntimeDriftFindingStore] (including cross-provider aggregate
// reads) and [TerraformConfigStateDriftFindingStore] serve bounded
// active-generation drift finding readbacks.
package drift
