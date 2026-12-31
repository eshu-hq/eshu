// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package evidence owns the Postgres evidence loaders and global liveness
// probes for the shared multi-cloud inventory admission and cloud resource
// retraction paths. It is a leaf of storage/postgres and never imports the
// parent postgres package.
//
// [PostgresCloudInventoryEvidenceLoader] reads bounded provider inventory
// source facts (AWS, GCP, Azure, and Cloudflare) for one scope generation,
// filters attributes through closed per-provider allowlists, resolves required
// AWS/Azure account and subscription identities through the typed factschema
// seam, and optionally enriches observed resources with exact active
// terraform_state_resource matches and resolved Terraform config declarations
// so management_origin folds declared > applied > observed.
//
// [PostgresCloudTagEvidenceLoader], [PostgresCloudIdentityPolicyEvidenceLoader],
// and [PostgresCloudResourceChangeEvidenceLoader] serve bounded additive tag
// fingerprint, Azure identity/policy fingerprint, and Azure resource-change
// evidence loads for one scope generation. Tag observations decode through
// sdk/go/factschema via factschema_decode_tag.go.
//
// [RequireCloudAdmissionDrainedForScope], [LiveAdmissionCloudUIDsForScope],
// and [LiveEC2PostureUIDs] enforce the scoped admission-drain fence and
// cross-scope live-check probes before dead CloudResource or EC2 instance
// graph nodes are retracted.
package evidence
