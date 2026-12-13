// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package graphmodel builds the #12258 supply-chain graph projection: the
// SBOMDocument, Attestation, CIRun, CIDeployment, and SecurityAlert nodes and
// the edges each one owns.
//
// The builders are pure. [BuildSBOMAttestationGraph], [BuildCICDGraph], and
// [BuildSecurityAlertGraph] read only the facts of one scope generation (and,
// for a run-less CI/CD delta, the rebuilt run snapshot) and return a [Write]:
// the full desired state of every node the generation names, plus a
// [Deletion] for every tombstoned one. Each node carries its fact's [Fence]
// (generation, lease fencing token, observed_at) so the writer can refuse an
// older write after a newer one. The order is generation-aware (#12769): the
// lease token orders writes of one generation only, because it restarts at 1
// every generation; across generations observed_at decides, then the token,
// then the bytewise greater generation, so a newer generation's first lease
// replaces an older generation that retried and two generations with the
// same (observed_at, token) never both win.
//
// Edges name their anchor by exact identity only: a full sha256 image digest,
// a Repository id, an exact package_id (and version), an Environment name, or
// an AdvisoryGroup id. Fail closed: disagreeing evidence for one node at the
// same fence drops the disputed edge, and a tag, short, or host subject never
// anchors an image edge. [BuildStats] counts what was withheld. An image
// digest anchor names a single-platform ContainerImage or a multi-arch
// ContainerImageIndex; the writer seeks both. An SBOM component without a
// package_id falls back to the canonical id of its purl. A SecurityAlert's
// FLAGS_REPOSITORY anchor is the canonical repository id its
// [RepositoryResolver] returns; an unresolved or ambiguous repository writes
// no edge.
//
// SecurityAlert nodes carry metadata only. Properties are copied by name from
// the typed contracts, which declare no secret value, snippet, SARIF message,
// or free-text comment; the writer's per-label allowlist is the final fence.
//
// A [Projector] runs a builder and the [Writer] port inside an existing
// reducer handler. It emits eshu_dp_supply_chain_graph_writes_total{family,
// outcome} (outcome fence_rejected counts node updates and deletions a
// stored fence outranked), the span attributes supply_chain.fence_rejected
// and supply_chain.fence_rejection_reason, and the log "supply chain graph
// projection completed": INFO, or WARN with fence_rejection_reason
// stale_fence when any write was fence-rejected.
package graphmodel
