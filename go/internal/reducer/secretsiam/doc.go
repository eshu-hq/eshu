// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package secretsiam resolves who can reach which secret, and how, by joining
// AWS IAM, Kubernetes, GCP workload-identity and Vault source facts into
// reducer-owned read models, then projecting the exact ones into the canonical
// graph.
//
// The family owns two reducer domains. [SecretsIAMTrustChainHandler] serves
// reducercontract.DomainSecretsIAMTrustChain: it loads a bounded evidence
// packet, runs [BuildSecretsIAMTrustChainReadModels] over it, and publishes
// four durable fact kinds through a [SecretsIAMTrustChainWriter] —
// identity trust chains, privilege posture observations, secret access paths,
// and posture gaps — plus one Vault cloud bridge fact per exact bridge.
// [SecretsIAMGraphProjectionHandler] serves
// reducercontract.DomainSecretsIAMGraphProjection: it re-reads those derived
// facts, runs [ExtractSecretsIAMGraphRows] to turn the exact ones into four
// node families and five SECRETS_IAM_* edge types, and writes them through a
// [SecretsIAMGraphWriter]. That writer has six edge methods because
// SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE has two sources: a ServiceAccount
// and, for a Vault cloud bridge, a CloudResource.
//
// # Vault chains and cloud bridges
//
// A Vault Kubernetes auth role that binds a ServiceAccount join key exactly
// gives its workloads a chain with no AWS hop; an exact AWS chain to the same
// role takes precedence. A Vault AWS or GCP auth role that binds one principal
// exactly becomes a [SecretsIAMVaultCloudBridge] to that principal's
// CloudResource. Wildcard, uncollected, and ambiguous principals yield posture
// gaps, not edges. Secret access paths match ACL rules to KV entries by
// plaintext glob over the full KV v2 request path when both sides carry
// plaintext, and by fingerprint otherwise. A policy reaches its own and its
// child namespaces. Rules combine across the role's policies the way Vault
// compiles one ACL: the highest-priority path wins, and one path held by
// several policies unions their capabilities. A rule that governs only the
// KV v2 metadata endpoint never projects SECRETS_IAM_GRANTS_SECRET_READ, and
// a winning deny yields a gap and no path.
//
// # Partial is a first-class answer
//
// [SecretsIAMTrustChainState] has six values, not two. A chain that resolved
// only halfway is "partial", one whose evidence is a generation behind is
// "stale", one the collector could not read is "permission_hidden", and one
// whose identity layer this family does not model is "unsupported". Collapsing
// any of them into "unresolved" would report a missing answer where the honest
// answer is "the evidence says something, but not enough". Only
// [SecretsIAMTrustChainStateExact] rows are projected into the graph; the rest
// stay read models with a [SecretsIAMPostureGap] naming what was missing.
//
// # Two gates keep the graph honest
//
// Registration is the first gate: the reducer root registers the projection
// domain only when both a fact loader and a non-nil [SecretsIAMGraphWriter] are
// wired, so live graph writes stay off until a deployment opts in (ADR #1314
// §14).
//
// Cross-scope endpoint presence is the second. Before writing, the handler asks
// [gpphase.EndpointPresenceLookup] whether every KubernetesWorkload and
// CloudResource uid its edges reference, bridge edges included, is already
// committed. If any is missing it returns a retryable error classified
// [SecretsIAMEndpointNotReadyFailureClass], so the queue re-runs the intent
// once those endpoints commit rather than committing a projection with edges
// silently dropped (issue #1380). A nil lookup disables the gate.
//
// # Package boundary
//
// Imports point strictly downward: this package reaches [reducercontract],
// [factdecode], [factload], [factwrite], [gpphase], [payloadcore],
// [schemadecode], internal/clock, internal/facts, internal/graph/edgetype, internal/telemetry,
// internal/truth and the factschema SDK, and never the parent internal/reducer
// package. The reducer root keeps compatibility aliases in
// the secrets stanza of compat_projection.go so its own callers and the external packages naming
// these types compile unchanged; that direction is root importing this family,
// never the reverse. See README.md in this directory before adding an import.
//
// # Observability
//
// The trust-chain handler emits eshu_dp_secrets_iam_reducer_trust_chains_total
// (labeled by result and confidence) and
// eshu_dp_secrets_iam_posture_observations_total (labeled by risk_type and
// severity). The graph projection handler emits
// eshu_dp_secrets_iam_graph_nodes_written_total (node_type),
// eshu_dp_secrets_iam_graph_edges_written_total (edge_type) and
// eshu_dp_secrets_iam_graph_skipped_total (skip_reason), and, when a Tracer
// is set, wraps its work in the
// telemetry.SpanReducerSecretsIAMGraphProjection span. The trust-chain
// handler likewise wraps its work in telemetry.SpanReducerSecretsIAMTrustChain
// when a Tracer is set (production wires one), with one duration event per
// phase (load, build, write, vault_inventory, follow-up). When
// VaultInventory is set (#12262), the handler projects the generation's
// Vault structural facts into vault_inventory_current after the trust-chain
// write and before the follow-up; a projection error fails the intent.
// Facts rejected for a
// malformed payload increment the shared
// eshu_dp_reducer_input_invalid_facts_total counter instead, and the reducer
// executions that run either handler stay covered by
// eshu_dp_reducer_executions_total and eshu_dp_reducer_run_duration_seconds.
//
// The skipped counter is the one to watch first: a projection that writes
// nothing and skips everything is indistinguishable, in the written counters
// alone, from a projection with no work to do.
package secretsiam
