// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package document

import (
	"github.com/eshu-hq/eshu/go/internal/graph"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// fenceNewerOrEqual admits a row whose fence is not older than the stored
// node's, under the generation-aware order of #12769 (graphmodel.Fence.After):
// the same generation compares the fencing token, then observed_at; different
// generations compare observed_at, then the token, then the greater
// generation_id. It is the supply-chain writer's predicate verbatim.
const fenceNewerOrEqual = `((coalesce(n.generation_id, '') = row.generation_id AND (row.fencing_token > n.fencing_token OR (row.fencing_token = n.fencing_token AND row.observed_at_ns >= n.observed_at_ns))) OR (coalesce(n.generation_id, '') <> row.generation_id AND (row.observed_at_ns > n.observed_at_ns OR (row.observed_at_ns = n.observed_at_ns AND (row.fencing_token > n.fencing_token OR (row.fencing_token = n.fencing_token AND row.generation_id > coalesce(n.generation_id, '')))))))`

// fenceIsWinner admits a row only when the stored node carries exactly its
// fence, that is, after the node statements accepted it. Bridge writes and
// retracts of an outranked row are skipped.
const fenceIsWinner = `coalesce(n.generation_id, '') = row.generation_id AND n.fencing_token = row.fencing_token AND n.observed_at_ns = row.observed_at_ns`

// fenceRejectedReturn returns, as the counted-write column, how many matched
// rows the stored fence outranked. An aggregate with no grouping key returns
// one row even when nothing matched.
const fenceRejectedReturn = `
RETURN count(CASE WHEN admitted THEN null ELSE 1 END) AS ` + sourcecypher.MatchedCountColumn

// NodeCreateCypher MERGEs a DocumentationDocument on uid alone (the
// documentation_document uid uniqueness constraint) and stamps the
// properties and fence only on create, so a replay on a matched node sets
// nothing.
const NodeCreateCypher = `UNWIND $rows AS row
MERGE (n:DocumentationDocument {uid: row.uid})
ON CREATE SET n += row.props, n.source_url = row.source_url, n.fencing_token = row.fencing_token, n.observed_at_ns = row.observed_at_ns, n.content_hash = row.content_hash, n.scope_id = row.scope_id, n.generation_id = row.generation_id, n.evidence_source = row.evidence_source`

// NodeUpdateCypher resyncs a matched DocumentationDocument when the row's
// fence is not older and its content hash differs; a replay sets zero
// properties. It returns the fence-rejected count.
const NodeUpdateCypher = `UNWIND $rows AS row
MATCH (n:DocumentationDocument {uid: row.uid})
WITH n, row, ` + fenceNewerOrEqual + ` AS admitted
FOREACH (_ IN CASE WHEN admitted AND coalesce(n.content_hash, '') <> row.content_hash THEN [1] ELSE [] END |
  SET n += row.props, n.source_url = row.source_url, n.fencing_token = row.fencing_token, n.observed_at_ns = row.observed_at_ns, n.content_hash = row.content_hash, n.scope_id = row.scope_id, n.generation_id = row.generation_id, n.evidence_source = row.evidence_source)` +
	fenceRejectedReturn

// AlertRuleRetractCypher deletes this bridge's DOCUMENTED_IN edges into the
// document that no longer hold: the AlertRule's runbook_url differs from the
// document's source_url, the document lost its URL, or another document
// carries the same URL. In the ambiguous case it clears the bridge edges of
// every document sharing the URL. The twin lookup runs only for a document
// with a URL, so a URL-less document clears only its own bridge edges and
// never collects every other URL-less document (#12263 M5). It touches
// only edges carrying this bridge's evidence_source, never the
// observability writer's (AlertRule)-[:DOCUMENTED_IN]->(Repository) edges.
const AlertRuleRetractCypher = `UNWIND $rows AS row
MATCH (n:DocumentationDocument {uid: row.uid})
WHERE ` + fenceIsWinner + `
OPTIONAL MATCH (twin:DocumentationDocument {source_url: n.source_url})
WHERE coalesce(n.source_url, '') <> ''
WITH n, row, collect(twin) AS twins
UNWIND CASE WHEN size(twins) > 1 THEN twins ELSE [n] END AS d
MATCH (a:AlertRule)-[e:DOCUMENTED_IN]->(d:DocumentationDocument)
WHERE e.evidence_source = row.evidence_source
  AND (size(twins) <> 1 OR coalesce(a.runbook_url, '') <> coalesce(d.source_url, ''))
DELETE e`

// alertRuleBridgeOnCreate stamps a new DOCUMENTED_IN bridge edge. Both
// merges read the scope and generation from the document node n, so the
// document-first and the AlertRule-first orders write one identical edge.
const alertRuleBridgeOnCreate = `ON CREATE SET e.scope_id = n.scope_id, e.generation_id = n.generation_id, e.evidence_source = row.evidence_source, e.confidence = 0.95, e.match_basis = 'exact_runbook_url'`

// AlertRuleMergeCypher MERGEs (AlertRule)-[:DOCUMENTED_IN]->(document) for
// every AlertRule whose runbook_url equals the document's source_url
// exactly (alert_rule_runbook_url index). The document must be the only one
// carrying that URL (documentation_document_source_url index); two
// documents sharing it write nothing. The AlertRule is never created.
const AlertRuleMergeCypher = `UNWIND $rows AS row
MATCH (n:DocumentationDocument {uid: row.uid})
WHERE ` + fenceIsWinner + ` AND coalesce(n.source_url, '') <> ''
MATCH (twin:DocumentationDocument {source_url: n.source_url})
WITH n, row, count(twin) AS holders
WHERE holders = 1
MATCH (a:AlertRule {runbook_url: n.source_url})
MERGE (a)-[e:DOCUMENTED_IN]->(n)
` + alertRuleBridgeOnCreate

// AlertRuleSourceRetractCypher is the AlertRule side of the bridge retract
// (#12263 ruling F2a). The observability topology writer runs it after it
// upserts an AlertRule, so a changed or cleared runbook_url drops the
// rule's edge to the old document without waiting for that document to
// re-project. It anchors on the AlertRule uid constraint and deletes this
// bridge's edges whose document no longer holds the rule's runbook_url
// alone: the URLs differ, the document has no URL, or a second document
// carries it (documentation_document_source_url index). It touches only
// edges carrying this bridge's evidence_source.
const AlertRuleSourceRetractCypher = `UNWIND $rows AS row
MATCH (a:AlertRule {uid: row.uid})-[e:DOCUMENTED_IN]->(d:DocumentationDocument)
WHERE e.evidence_source = row.evidence_source
OPTIONAL MATCH (twin:DocumentationDocument {source_url: d.source_url})
WHERE coalesce(d.source_url, '') <> ''
WITH a, e, d, count(twin) AS holders
WHERE holders <> 1 OR coalesce(a.runbook_url, '') <> d.source_url
DELETE e`

// AlertRuleSourceMergeCypher is the AlertRule side of the bridge merge
// (#12263 ruling F2a): an AlertRule created or re-pointed after its
// document projected still gets DOCUMENTED_IN. It anchors on the AlertRule
// uid constraint, seeks documents whose source_url equals the rule's
// runbook_url exactly (documentation_document_source_url index), and MERGEs
// only when exactly one document holds the URL. Neither endpoint is ever
// created. The edge properties match AlertRuleMergeCypher.
const AlertRuleSourceMergeCypher = `UNWIND $rows AS row
MATCH (a:AlertRule {uid: row.uid})
WHERE coalesce(a.runbook_url, '') <> ''
MATCH (n:DocumentationDocument {source_url: a.runbook_url})
WITH a, row, collect(n) AS holders
WHERE size(holders) = 1
WITH a, row, holders[0] AS n
MERGE (a)-[e:DOCUMENTED_IN]->(n)
` + alertRuleBridgeOnCreate

// workItemBridgeOnCreate stamps a new REFERENCES_WORK_ITEM bridge edge. Both
// merges read the scope and generation from the document node n, so the
// document-first and the WorkItem-first orders write one identical edge.
const workItemBridgeOnCreate = `ON CREATE SET e.scope_id = n.scope_id, e.generation_id = n.generation_id, e.evidence_source = row.evidence_source, e.confidence = 0.95, e.match_basis = 'exact_work_item_key'`

// WorkItemRetractCypher deletes this bridge's REFERENCES_WORK_ITEM edges out of
// the document that no longer hold: the WorkItem's key is no longer in the
// document's referenced_work_item_keys, or more than one WorkItem carries that
// key (ambiguous). It touches only edges carrying this bridge's evidence_source.
const WorkItemRetractCypher = `UNWIND $rows AS row
MATCH (n:DocumentationDocument {uid: row.uid})
WHERE ` + fenceIsWinner + `
MATCH (n)-[e:REFERENCES_WORK_ITEM]->(w:WorkItem)
WHERE e.evidence_source = row.evidence_source
OPTIONAL MATCH (twin:WorkItem {work_item_key: w.work_item_key})
WHERE coalesce(w.work_item_key, '') <> ''
WITH n, e, w, count(twin) AS holders
WHERE holders <> 1 OR NOT w.work_item_key IN coalesce(n.referenced_work_item_keys, [])
DELETE e`

// WorkItemMergeCypher MERGEs (DocumentationDocument)-[:REFERENCES_WORK_ITEM]->(WorkItem)
// for each key in the document's referenced_work_item_keys that resolves to
// exactly one WorkItem (work_item_key index). Absent or ambiguous targets write
// nothing; the WorkItem is never created.
const WorkItemMergeCypher = `UNWIND $rows AS row
MATCH (n:DocumentationDocument {uid: row.uid})
WHERE ` + fenceIsWinner + `
UNWIND coalesce(n.referenced_work_item_keys, []) AS wi_key
MATCH (w:WorkItem {work_item_key: wi_key})
WITH n, row, wi_key, collect(w) AS targets
WHERE size(targets) = 1
WITH n, row, targets[0] AS w
MERGE (n)-[e:REFERENCES_WORK_ITEM]->(w)
` + workItemBridgeOnCreate

// WorkItemSourceRetractCypher is the WorkItem side of the REFERENCES_WORK_ITEM
// bridge retract (#12263). The work item graph writer runs it after WorkItem
// node upserts so a renamed or newly-ambiguous WorkItem key drops stale or
// ambiguous REFERENCES_WORK_ITEM edges without waiting for the document to
// re-project. It touches only edges carrying this bridge's evidence_source.
const WorkItemSourceRetractCypher = `UNWIND $rows AS row
MATCH (w:WorkItem {uid: row.uid})
OPTIONAL MATCH (twin:WorkItem {work_item_key: w.work_item_key})
WHERE coalesce(w.work_item_key, '') <> ''
WITH w, row, collect(twin) AS twins
UNWIND CASE WHEN size(twins) > 1 THEN twins ELSE [w] END AS target
MATCH (n:DocumentationDocument)-[e:REFERENCES_WORK_ITEM]->(target:WorkItem)
WHERE e.evidence_source = row.evidence_source
  AND (size(twins) <> 1 OR NOT coalesce(target.work_item_key, '') IN coalesce(n.referenced_work_item_keys, []))
DELETE e`

// WorkItemSourceMergeCypher is the WorkItem side of the REFERENCES_WORK_ITEM
// bridge merge (#12263): a WorkItem projected after a DocumentationDocument
// that references its work_item_key still gets REFERENCES_WORK_ITEM. It
// anchors on the WorkItem uid constraint, verifies work_item_key uniqueness
// via the work_item_key index, seeks candidate documents through the
// synchronous keyword FULLTEXT index on referenced_work_item_keys (quoting and
// escaping Lucene phrase characters on w.work_item_key), and post-filters with
// exact list membership before MERGEing. Neither endpoint is ever created.
const WorkItemSourceMergeCypher = `UNWIND $rows AS row
MATCH (w:WorkItem {uid: row.uid})
WHERE coalesce(w.work_item_key, '') <> ''
MATCH (twin:WorkItem {work_item_key: w.work_item_key})
WITH w, row, count(twin) AS holders
WHERE holders = 1
CALL db.index.fulltext.queryNodes('` + graph.DocumentationReferencedWorkItemKeysIndexName + `', '"' + replace(replace(w.work_item_key, '\\', '\\\\'), '"', '\\"') + '"') YIELD node AS n
WHERE w.work_item_key IN coalesce(n.referenced_work_item_keys, [])
MERGE (n)-[e:REFERENCES_WORK_ITEM]->(w)
` + workItemBridgeOnCreate

// NodeDeleteCypher removes a deleted DocumentationDocument and every edge on
// it when the deletion's fence is not older than the stored node's. It
// returns the fence-rejected count.
const NodeDeleteCypher = `UNWIND $rows AS row
MATCH (n:DocumentationDocument {uid: row.uid})
WITH n, ` + fenceNewerOrEqual + ` AS admitted
FOREACH (_ IN CASE WHEN admitted THEN [1] ELSE [] END | DETACH DELETE n)` +
	fenceRejectedReturn

// NodeSweepCypher removes, for a complete generation, the scope's
// DocumentationDocument nodes this writer owns that the generation no
// longer carries, when the generation's fence is not older than the stored
// node's. The scope is seeked through the documentation_document_scope_id
// index. It returns the fence-rejected count.
const NodeSweepCypher = `UNWIND $rows AS row
MATCH (n:DocumentationDocument {scope_id: row.scope_id})
WHERE n.evidence_source = row.evidence_source AND NOT n.uid IN row.keep
WITH n, ` + fenceNewerOrEqual + ` AS admitted
FOREACH (_ IN CASE WHEN admitted THEN [1] ELSE [] END | DETACH DELETE n)` +
	fenceRejectedReturn
