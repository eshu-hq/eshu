// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package readmodel persists gcp_iam_bindings_current, the #12262
// current-state read model of GCP IAM policy bindings created by migration
// 502.
//
// One row is one gcp_iam_policy_observation fact: one role on one Cloud
// Asset Inventory resource, optionally under one IAM condition. Rows are keyed
// by (scope_id, binding_key); [KeyFor] derives binding_key from the
// collector's stable-key inputs, so the same role with and without a
// condition is two rows. [Store.Replace] applies one scope generation inside a
// single transaction under the scope's gcp_iam_bindings_current advisory lock
// (package fenced): bindings upsert under the #12769 generation-aware fence,
// tombstones delete under the same fence, and a complete snapshot prunes the
// rows it no longer lists only when its fence strictly outranks them. A write
// whose generation is no longer the scope's active generation changes nothing
// and reports [Result.Superseded].
//
// Members are stored only as the collector's class and fingerprint pairs.
// member_principals holds only non-personal plaintext principals; the store
// rejects a write carrying a "user:" or "group:" principal ([PersonalPrincipal]).
// Decoding fact payloads and calling this writer belong to the reducer
// gcp_iam_binding_read_model projector; this package must not import reducer,
// projector, or query packages.
package readmodel
