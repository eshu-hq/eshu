// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package kubernetes implements the Postgres write store for the live
// Kubernetes object read model (kubernetes_live_objects_current, migration
// 466). The kubernetes_namespace_materialization reducer domain projects
// every kubernetes_live object fact of one cluster scope generation through
// Store.ReplaceClusterGeneration, which holds a cluster-keyed advisory lock
// for one transaction, skips a superseded generation, upserts rows under
// the generation-aware fencing guard (within one generation:
// fencing_token, then observed_at; across generations: observed_at, then
// fencing_token, then generation_id bytewise), removes tombstoned objects
// under the same guard, and prunes absent rows bounded by the same order
// (every absent row for a complete snapshot, or only rows whose kind is in
// GenerationWrite.PruneKinds for a partial snapshot; a partial snapshot with
// empty PruneKinds never prunes); an empty snapshot takes its fence from
// generation_commit_fences, or, without one, prunes by its watermark alone
// only when it is the scope's recorded active generation.
//
// No column holds Secret or ConfigMap data values or object annotations;
// callers must pass metadata only.
//
// Store.ReplaceClusterOwnership persists the reducer-derived owning
// repository per live object (kubernetes_live_object_ownership_current,
// migration 558, #13488) and propagates owning_repo_id into
// kubernetes_live_objects_current (#13679): one transaction taking
// lockOwnershipClusterSQL then lockClusterSQL (acyclic with
// ReplaceClusterGeneration, which takes only lockClusterSQL), the same
// superseded-generation skip, a batched UNNEST upsert and desired-set
// (complete) or observed-set (non-complete) retract on the ownership table,
// followed by a batched IS DISTINCT FROM update and stale-owner clear on
// kubernetes_live_objects_current. ReplaceClusterGeneration left-joins
// kubernetes_live_object_ownership_current and preserves non-empty
// owning_repo_id on conflict so subsequent object refreshes never clobber
// reducer-derived ownership with empty strings.
//
// CrossScopeStore is the read-only lookup the kubernetes topology bridges use
// (#12231, #13458, #13461): active aws_resource facts by target key or exact
// ARN (probing fact_records_aws_resource_target_keys_v1_idx), active ELB and
// ELBv2 facts by load balancer hostname folded by NormalizeLoadBalancerHost
// (the scanners keep the AWS DNSName's case), active DNS records by name or
// alias target, and active kubernetes_live.gitops_application facts by
// application name or normalized external destination_server URL (when
// carrying an explicit destination cluster identity), each restricted to an
// active generation of its scope. It writes nothing.
package kubernetes
