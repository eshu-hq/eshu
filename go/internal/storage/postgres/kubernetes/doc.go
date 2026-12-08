// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package kubernetes implements the Postgres write store for the live
// Kubernetes object read model (kubernetes_live_objects_current, migration
// 466). The kubernetes_namespace_materialization reducer domain projects
// every kubernetes_live object fact of one cluster scope generation through
// Store.ReplaceClusterGeneration, which holds a cluster-keyed advisory lock
// for one transaction, skips a superseded generation, upserts rows under a
// monotonic fencing guard, removes tombstoned objects under the same guard,
// and prunes absent rows only for a complete snapshot, bounded by the same
// (fencing_token, observed_at) order; an empty snapshot takes its fence from
// generation_commit_fences, or, without one, prunes by its watermark alone
// only when it is the scope's recorded active generation.
//
// No column holds Secret or ConfigMap data values or object annotations;
// callers must pass metadata only.
package kubernetes
