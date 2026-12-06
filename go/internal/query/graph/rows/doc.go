// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package rows shapes graph-driver result rows and Cypher projection
// fragments that a handler-family subpackage needs but that cannot live in
// querycontract.
//
// GraphNode, GraphRelationship, GraphPath, GraphNodeFromValue, GraphNodeSlice,
// GraphRelationshipFromValue, GraphPathFromValue, GraphPathNodeProps,
// RouteToCallerEntityFromChain, and their shared helpers decode Neo4j driver
// node, relationship, and path values into driver-neutral shapes or plain
// property maps. querycontract does not import a graph driver -- it must
// stay dependency-neutral so any package can import it -- so this seam exists
// as the driver-aware home a handler family reaches instead. The package
// itself is one of the named exceptions to internal/query's
// query-no-graph-driver depguard rule (go/.golangci.yml), keeping handler
// family packages (codequery, codequery/visualization, impact) free of
// production graph-driver imports.
//
// GraphSemanticMetadataProjection lives here too, for a different reason: it
// returns a bare Cypher RETURN-clause fragment (a column projection list, no
// MATCH/RETURN of its own), and querycontract/README.md's Cypher-fragment
// carve-out is narrow and deliberate -- only the authorization seam
// (RepositoryAccessFilter's predicate builders and the inline-map grant
// primitives) may emit query text there. A field-projection fragment is not
// part of that seam, so it stays out of querycontract and rides along here
// instead of gaining a leaf of its own.
package rows
