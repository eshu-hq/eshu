// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package document writes the #12263 documentation document graph to Neo4j:
// DocumentationDocument nodes and the (:AlertRule)-[:DOCUMENTED_IN] bridge
// into them. [Writer] implements the reducer/documentation/graphmodel Writer
// port.
//
// A DocumentationDocument is MERGEd on uid alone. The
// documentation_document_uid_unique constraint backs that MERGE. Properties
// and the fence are stamped on create. A later write resyncs them only when
// its fence is not older (the generation-aware order of #12769) and its
// content hash differs, so a replay sets nothing.
//
// The bridge runs only when the stored node carries the row's exact fence.
// It never creates an AlertRule. It merges only when one document holds the
// URL, and the retract runs first, so a document that became ambiguous loses
// its edges. Both statements touch only edges that carry this writer's
// evidence_source, never the observability topology writer's DOCUMENTED_IN
// edges. Node updates, node deletes, and the complete-generation sweep
// report fence-rejected rows through sourcecypher.CountedWriteExecutor.
//
// A document without a URL stores source_url as null, and the twin lookups
// run only for a document with a URL. [AlertRuleBridgeStatements] builds the
// AlertRule side of the bridge: a retract and a merge keyed on the AlertRule
// uid. The observability topology writer runs them after its AlertRule
// upserts, so the edge converges whichever endpoint is written last. Both
// merges stamp the edge from the document node, so either order writes the
// same edge.
package document
