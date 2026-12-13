// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package supplychain writes the #12258 supply-chain graph to Neo4j: the
// SBOMDocument, Attestation, CIRun, CIDeployment, and SecurityAlert nodes the
// reducer graphmodel builders produce, their owned edges, and the advisory
// group's direct AFFECTED_BY_IMAGE and AFFECTED_BY_WORKLOAD links.
//
// [Writer] implements graphmodel.Writer and advisorygroup.ImpactWriter. Every
// write is idempotent and fenced:
//
//   - Nodes are MERGEd on id alone (a unique id constraint per label) and
//     updated only when the row's fence is not older than the stored one and
//     its content hash differs, so a replay sets zero properties and an
//     outranked write changes nothing. The fence is generation-aware
//     (#12769): the lease token orders one generation's writes (it restarts
//     at 1 every generation), and observed_at, then the token, then the
//     greater generation_id order writes of different generations. Every
//     fenced row binds generation_id, fencing_token, and observed_at_ns.
//   - Edges are MERGEd on their endpoint pair (CONTAINS_COMPONENT also on
//     document_id) only after the node carries the row's fence. Anchors are
//     MATCHed by exact identity and never created; an absent anchor writes no
//     edge. A PackageVersion matched more than once is ambiguous and writes
//     no edge. An image digest is seeked on :ContainerImage and on a
//     multi-arch :ContainerImageIndex, one explicit statement per label.
//   - Stale edges are retracted per node against the node's desired set. A
//     tombstone DETACH DELETEs the node.
//
// Properties are checked against a closed per-label allowlist before any
// statement runs. It is the metadata-only fence for SecurityAlert: no
// secret value, snippet, SARIF message, or free-text comment key is declared.
//
// Statements run one at a time, because the retracts complement a keep
// parameter and must not ride a grouped transaction retry. The node update
// and node delete statements return the count of fence-rejected rows; when
// the executor implements sourcecypher.CountedWriteExecutor they run through
// ExecuteCountedWrite and the sum is graphmodel.WriteStats.FenceRejected,
// otherwise (or on sourcecypher.ErrCountedWriteUnsupported) they run through
// Execute and the count stays 0.
// Driver errors are wrapped with sourcecypher.WrapRetryableNeo4jError.
package supplychain
