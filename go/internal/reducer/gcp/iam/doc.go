// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package iam implements the gcp_iam_binding_read_model reducer domain
// (#12262): it projects one scope generation's gcp_iam_policy_observation
// facts into the gcp_iam_bindings_current Postgres read model.
//
// One observation is one row: one role on one Cloud Asset Inventory resource,
// optionally under one IAM condition. The GCP collector emits a shard's full
// IAM policy set per generation, so the write is a complete snapshot that
// prunes absent rows, unless the generation carries a gcp_collection_warning,
// a quarantined fact, or a skipped fact. A malformed observation is
// quarantined as input_invalid; a decodable observation with a blank identity
// or no fingerprinted member is skipped and counted. Personal ("user:" or
// "group:") member principals are dropped and counted before the write;
// members stay fingerprint-only.
//
// The domain writes no graph truth. It does not touch CloudResource nodes:
// IAM observations live in their own collector shard and carry no location,
// so they cannot name a CloudResource uid exactly. The secrets/IAM trust
// chain keeps reading the derived gcp_iam_principal,
// gcp_iam_permission_policy, and gcp_iam_trust_policy facts, never this raw
// observation.
package iam
