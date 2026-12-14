# internal/storage/cypher/edge/writer/document

Neo4j writer for the documentation document graph (#12263). The builder
lives in `internal/reducer/documentation/graphmodel`. This package turns
its `Write` into batched `UNWIND` statements.

## Statements

`WriteDocumentGraph` runs these statements one at a time:

1. `NodeCreateCypher`: MERGE `DocumentationDocument {uid}`, stamp on create.
2. `NodeUpdateCypher`: fenced resync when the content hash differs. Counted.
3. `AlertRuleRetractCypher`: delete this writer's `DOCUMENTED_IN` edges
   that no longer hold. The URL changed, the document lost its URL, or a
   second document carries the same URL.
4. `AlertRuleMergeCypher`: MERGE `(AlertRule)-[:DOCUMENTED_IN]->(document)`
   on an exact `runbook_url` match when one document holds the URL.
5. `WorkItemRetractCypher`: delete this bridge's `REFERENCES_WORK_ITEM` edges
   whose WorkItem key is no longer in `referenced_work_item_keys` or became
   ambiguous.
6. `WorkItemMergeCypher`: MERGE `(document)-[:REFERENCES_WORK_ITEM]->(WorkItem)`
   for each key in `referenced_work_item_keys` matching exactly one WorkItem.
7. `NodeDeleteCypher`: fenced `DETACH DELETE` of tombstones. Counted.
8. `NodeSweepCypher`: fenced `DETACH DELETE` of the scope's documents
   missing from a complete generation's keep list. Counted.

The sweep uses a keep parameter in its complement, so it must not run
inside a grouped transaction retry.

A document without a canonical URI stores `source_url` as null, never `""`.
The twin lookups run only for a document with a URL, so a URL-less document
clears only its own bridge edges and never collects every other URL-less
document (#12263 M5). A node written before this change with `""` is
rewritten to null on its next projection, because the content hash differs.

## AlertRule Side Of The Bridge

The bridge must also converge when the AlertRule changes and the document
does not (#12263 ruling F2a). `AlertRuleBridgeStatements` builds two
statements per AlertRule uid. The observability topology writer
(`WriteObservabilityTopology`) runs them right after its AlertRule node
upserts, for delta and complete generations alike:

1. `AlertRuleSourceRetractCypher`: delete this bridge's `DOCUMENTED_IN`
   edges from the rule whose document no longer holds the rule's
   `runbook_url` alone. The URLs differ, the rule or the document has no
   URL, or a second document carries the URL.
2. `AlertRuleSourceMergeCypher`: MERGE the edge to the one document whose
   `source_url` equals the rule's `runbook_url`. Two holders write nothing.

Both merges stamp the edge from the document node through one shared
clause (`alertRuleBridgeOnCreate`). The document-first and rule-first
orders therefore write one identical edge.

These statements compare stored values, so they are not absence retracts.
A delta generation runs them because its upsert has just SET the rule's
full property set.

### URL Symmetry

The join is exact equality between `AlertRule.runbook_url` and
`DocumentationDocument.source_url`. The observability reducer stores the
rule side sanitized: scheme, host, and path only, with no userinfo, query,
or fragment (`sanitizedRunbookURL` in `reducer/obscoverage`). The document
side stores the trimmed canonical URI unchanged. The document side
deliberately does not apply that sanitizer:

- A sanitized URL never carries a query or fragment. Equality therefore
  holds only when the document URI is already in sanitized form, so the
  raw document side cannot add a false match.
- Sanitizing the document side would merge distinct documents onto one
  key. The git docs collector names non-GitHub documents
  `<remote>#<path>`, and wiki pages often differ only by a query such as
  `?pageId=`. One such document would then bind every rule whose runbook
  names the bare page.

Residual mismatch, all fail-closed except the last:

- A document URI that differs from the rule's sanitized URL only by
  scheme case, host case, path escaping, or an empty trailing `?` or `#`
  writes no edge. The sanitizer lower-cases the scheme but keeps the host
  case.
- A document URI with a query or fragment never matches a rule.
- The rule side drops a runbook's query and fragment before storing it.
  A runbook `https://wiki/x?pageId=2` therefore matches a document whose
  canonical URI is exactly `https://wiki/x`. The rule writer cannot tell
  that drop apart, so this residual false-positive risk belongs to
  `reducer/obscoverage`.

### Concurrency

Each statement runs in its own transaction. A rule-side merge that read a
document's old URL can commit after that document's retract. The stale
edge then lives until the next projection of either the rule or the
document, which runs both retracts again. Both MERGE statements MERGE the
relationship between bound nodes. They never create an endpoint.

## WorkItem Side Of The Bridge

`WorkItemBridgeStatements` mirrors `AlertRuleBridgeStatements` for
`(:DocumentationDocument)-[:REFERENCES_WORK_ITEM]->(:WorkItem)`. The work item
writer (`WriteWorkItemGraph`) runs `WorkItemSourceRetractCypher` then
`WorkItemSourceMergeCypher` after upserts so the edge converges whichever of
the document and the WorkItem lands last, sharing `workItemBridgeOnCreate`.
`WorkItemSourceMergeCypher` queries the synchronous keyword FULLTEXT index
`documentation_document_referenced_work_item_keys_ft` (quoting and escaping
`w.work_item_key` for Lucene) and post-filters with exact list membership in
`referenced_work_item_keys`, avoiding a `DocumentationDocument` label scan.

## Anchors And Indexes

| Lookup | Backing schema |
| --- | --- |
| `DocumentationDocument {uid}` | `documentation_document_uid_unique` constraint |
| `DocumentationDocument {source_url}` | `documentation_document_source_url` index |
| `DocumentationDocument {scope_id}` | `documentation_document_scope_id` index |
| `DocumentationDocument {referenced_work_item_keys}` | `documentation_document_referenced_work_item_keys_ft` FULLTEXT index (Neo4j-only, keyword analyzer, `eventually_consistent: false`) |
| `AlertRule {runbook_url}` | `alert_rule_runbook_url` index |
| `AlertRule {uid}` | `alert_rule_uid_unique` constraint |
| `WorkItem {uid}` | `work_item_uid_unique` constraint |
| `WorkItem {work_item_key}` | `work_item_key` index |

## Fencing

Fences compare with the generation-aware predicate of #12769. The work item
and supply-chain writers use the same predicate. The bridge statements
require the stored node to carry the row's exact fence (`fenceIsWinner`),
so an outranked write leaves the bridge alone.

No-Regression Evidence: every statement anchors on the
`DocumentationDocument` uid constraint, or seeks through an indexed
`source_url`, `scope_id`, or `runbook_url`. Input cardinality is one row
per document in the generation, batched by `sourcecypher.DefaultBatchSize`.
The largest fan-out is the AlertRules that share one runbook URL. This
change was not measured against a live Neo4j (NOT_CHECKED).

No-Regression Evidence: the AlertRule-side statements anchor on the
`alert_rule_uid_unique` constraint (`AlertRule {uid}`) and seek documents
through the `documentation_document_source_url` index. Each row expands
the rule's own `DOCUMENTED_IN` edges, at most one under the
single-holder guard, plus the documents that share one URL. The twin
lookups no longer run for a URL-less document, which removes the
per-row scan of every URL-less document. Input cardinality is one row per
upserted AlertRule. NOT measured live: the coordinator's EXPLAIN/PROFILE on
Neo4j is pending (NOT_CHECKED).

Observability Evidence: the writer reports counts through
`sourcecypher.WriteCountsCollector`. The projector emits
`eshu_dp_graph_bridge_writes_total` and the completion log.

No-Observability-Change: the AlertRule-side statements run inside the
observability topology projection. They are covered by that domain's
existing `eshu_dp_reducer_executions_total`,
`eshu_dp_reducer_run_duration_seconds`, and the
`observability topology materialization completed` log. Each statement
carries this writer's `documentation_document_graph` phase and an
`AlertRule` entity label. Its summary ends in
`edge_retract DOCUMENTED_IN alert_rule_source` or
`edge_merge DOCUMENTED_IN alert_rule_source`. The executor's timeout and
retry diagnostics print that summary, so they tell the bridge apart from
the topology writes. NOT measured live (NOT_CHECKED).
