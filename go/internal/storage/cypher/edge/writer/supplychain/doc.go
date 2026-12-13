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
//     outranked write changes nothing.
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
// Statements run one at a time through Execute, because the retracts
// complement a keep parameter and must not ride a grouped transaction retry.
// Driver errors are wrapped with sourcecypher.WrapRetryableNeo4jError.
package supplychain
