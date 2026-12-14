// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

// fenceNewerOrEqual admits a row whose fence is not older than the stored
// node's, under the generation-aware order of #12769 (graphmodel.Fence.After):
// the same generation compares the fencing token, then observed_at; different
// generations compare observed_at, then the token, then the greater
// generation_id. It is the supply-chain writer's predicate verbatim.
const fenceNewerOrEqual = `((coalesce(n.generation_id, '') = row.generation_id AND (row.fencing_token > n.fencing_token OR (row.fencing_token = n.fencing_token AND row.observed_at_ns >= n.observed_at_ns))) OR (coalesce(n.generation_id, '') <> row.generation_id AND (row.observed_at_ns > n.observed_at_ns OR (row.observed_at_ns = n.observed_at_ns AND (row.fencing_token > n.fencing_token OR (row.fencing_token = n.fencing_token AND row.generation_id > coalesce(n.generation_id, '')))))))`

// fenceNewerOrEqualTarget is the same generation-aware fence predicate (#12769)
// evaluated against the opposite WorkItem endpoint t on cross-endpoint BLOCKS
// and RELATES_TO edges: an out-of-order older write of n (for example gen-1 at
// T1) never resurrects an edge deleted by a newer write of t (gen-2 at T2 > T1)
// and never retracts a newer edge written by t.
const fenceNewerOrEqualTarget = `((coalesce(t.generation_id, '') = row.generation_id AND (row.fencing_token > coalesce(t.fencing_token, 0) OR (row.fencing_token = coalesce(t.fencing_token, 0) AND row.observed_at_ns >= coalesce(t.observed_at_ns, 0)))) OR (coalesce(t.generation_id, '') <> row.generation_id AND (row.observed_at_ns > coalesce(t.observed_at_ns, 0) OR (row.observed_at_ns = coalesce(t.observed_at_ns, 0) AND (row.fencing_token > coalesce(t.fencing_token, 0) OR (row.fencing_token = coalesce(t.fencing_token, 0) AND row.generation_id > coalesce(t.generation_id, '')))))))`

// fenceIsWinner admits a row only when the stored node carries exactly its
// fence, that is, after the node statements accepted it. Edge writes and
// retracts of an outranked row are skipped.
const fenceIsWinner = `coalesce(n.generation_id, '') = row.generation_id AND n.fencing_token = row.fencing_token AND n.observed_at_ns = row.observed_at_ns`

// fenceRejectedReturn returns, as the counted-write column, how many matched
// rows the stored fence outranked. An aggregate with no grouping key returns
// one row even when nothing matched.
const fenceRejectedReturn = `
RETURN count(CASE WHEN admitted THEN null ELSE 1 END) AS ` + sourcecypher.MatchedCountColumn

// NodeCreateCypher MERGEs a WorkItem on uid alone (work_item uid uniqueness
// constraint) and stamps the properties and fence only on create, so a
// replay on a matched node sets nothing.
const NodeCreateCypher = `UNWIND $rows AS row
MERGE (n:WorkItem {uid: row.uid})
ON CREATE SET n += row.props, n.fencing_token = row.fencing_token, n.observed_at_ns = row.observed_at_ns, n.content_hash = row.content_hash, n.scope_id = row.scope_id, n.generation_id = row.generation_id, n.evidence_source = row.evidence_source`

// NodeUpdateCypher resyncs a matched WorkItem when the row's fence is not
// older and its content hash differs; a replay sets zero properties. It
// returns the fence-rejected count.
const NodeUpdateCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
WITH n, row, ` + fenceNewerOrEqual + ` AS admitted
FOREACH (_ IN CASE WHEN admitted AND coalesce(n.content_hash, '') <> row.content_hash THEN [1] ELSE [] END |
  SET n += row.props, n.fencing_token = row.fencing_token, n.observed_at_ns = row.observed_at_ns, n.content_hash = row.content_hash, n.scope_id = row.scope_id, n.generation_id = row.generation_id, n.evidence_source = row.evidence_source)` +
	fenceRejectedReturn

// LinkedToRepoMergeCypher MERGEs (WorkItem)-[:LINKED_TO_REPO]->(Repository)
// for an exact canonical repository id. The Repository is MATCHed through
// the repository_id constraint, never created.
const LinkedToRepoMergeCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
WHERE ` + fenceIsWinner + `
MATCH (t:Repository {id: row.target_key})
MERGE (n)-[e:LINKED_TO_REPO]->(t)
ON CREATE SET e.scope_id = row.scope_id, e.evidence_source = row.evidence_source`

// ChildOfMergeCypher MERGEs (WorkItem)-[:CHILD_OF]->(parent). The parent is
// seeked by work_item_key (work_item_key index) and must be the only
// WorkItem of the same scope and provider with that key; two matches are
// ambiguous and write nothing.
const ChildOfMergeCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
WHERE ` + fenceIsWinner + `
MATCH (t:WorkItem {work_item_key: row.target_key})
WHERE t.scope_id = row.scope_id AND t.provider = row.provider AND t.uid <> n.uid
WITH n, row, collect(t) AS targets
WHERE size(targets) = 1
WITH n, row, targets[0] AS t
MERGE (n)-[e:CHILD_OF]->(t)
ON CREATE SET e.scope_id = row.scope_id, e.evidence_source = row.evidence_source`

// BlocksOutMergeCypher MERGEs (WorkItem)-[:BLOCKS]->(target) for a link the
// node reports outward: the node blocks the target. Same single-target
// guard as ChildOfMergeCypher, plus the cross-endpoint target fence guard so a
// stale endpoint never resurrects an edge deleted by a newer target.
const BlocksOutMergeCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
WHERE ` + fenceIsWinner + `
MATCH (t:WorkItem {work_item_key: row.target_key})
WHERE t.scope_id = row.scope_id AND t.provider = row.provider AND t.uid <> n.uid
WITH n, row, collect(t) AS targets
WHERE size(targets) = 1
WITH n, row, targets[0] AS t
WHERE ` + fenceNewerOrEqualTarget + `
MERGE (n)-[e:BLOCKS]->(t)
ON CREATE SET e.scope_id = row.scope_id, e.evidence_source = row.evidence_source`

// BlocksInMergeCypher MERGEs (target)-[:BLOCKS]->(WorkItem) for a link the
// node reports inward: the target blocks the node.
const BlocksInMergeCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
WHERE ` + fenceIsWinner + `
MATCH (t:WorkItem {work_item_key: row.target_key})
WHERE t.scope_id = row.scope_id AND t.provider = row.provider AND t.uid <> n.uid
WITH n, row, collect(t) AS targets
WHERE size(targets) = 1
WITH n, row, targets[0] AS t
WHERE ` + fenceNewerOrEqualTarget + `
MERGE (t)-[e:BLOCKS]->(n)
ON CREATE SET e.scope_id = row.scope_id, e.evidence_source = row.evidence_source`

// RelatesToOutMergeCypher MERGEs (WorkItem)-[:RELATES_TO]->(target) when the
// node has the smaller work_item_key of the pair.
const RelatesToOutMergeCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
WHERE ` + fenceIsWinner + `
MATCH (t:WorkItem {work_item_key: row.target_key})
WHERE t.scope_id = row.scope_id AND t.provider = row.provider AND t.uid <> n.uid
WITH n, row, collect(t) AS targets
WHERE size(targets) = 1
WITH n, row, targets[0] AS t
WHERE ` + fenceNewerOrEqualTarget + `
MERGE (n)-[e:RELATES_TO]->(t)
ON CREATE SET e.scope_id = row.scope_id, e.evidence_source = row.evidence_source`

// RelatesToInMergeCypher MERGEs (target)-[:RELATES_TO]->(WorkItem) when the
// target has the smaller work_item_key, so both reports of one Jira
// "relates" link land on one edge.
const RelatesToInMergeCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
WHERE ` + fenceIsWinner + `
MATCH (t:WorkItem {work_item_key: row.target_key})
WHERE t.scope_id = row.scope_id AND t.provider = row.provider AND t.uid <> n.uid
WITH n, row, collect(t) AS targets
WHERE size(targets) = 1
WITH n, row, targets[0] AS t
WHERE ` + fenceNewerOrEqualTarget + `
MERGE (t)-[e:RELATES_TO]->(n)
ON CREATE SET e.scope_id = row.scope_id, e.evidence_source = row.evidence_source`

// ChildrenMergeCypher is the parent side of CHILD_OF: a child projected
// before its parent existed found no target, so when the parent is written
// it MERGEs CHILD_OF from every child of the same scope and provider whose
// parent_key is its key (work_item_parent_key index). It writes nothing when
// the parent's key is not unique in the scope and provider.
const ChildrenMergeCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
WHERE ` + fenceIsWinner + `
MATCH (twin:WorkItem {work_item_key: n.work_item_key})
WHERE twin.scope_id = n.scope_id AND twin.provider = n.provider
WITH n, row, count(twin) AS holders
WHERE holders = 1
MATCH (c:WorkItem {parent_key: n.work_item_key})
WHERE c.scope_id = n.scope_id AND c.provider = n.provider AND c.uid <> n.uid
MERGE (c)-[e:CHILD_OF]->(n)
ON CREATE SET e.scope_id = row.scope_id, e.evidence_source = row.evidence_source`

// ChildrenRetractCypher deletes inbound CHILD_OF edges whose child no
// longer names the parent's current key, for example after the parent's
// key changed. The child's own outbound retract covers a changed parent_key.
// It touches only edges carrying this writer's evidence_source.
const ChildrenRetractCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
WHERE ` + fenceIsWinner + `
MATCH (c:WorkItem)-[e:CHILD_OF]->(n)
WHERE e.evidence_source = row.evidence_source AND coalesce(c.parent_key, '') <> n.work_item_key
DELETE e`

// OutboundRetractCypher deletes the node's outbound owned edges that are not
// in its keep list. It touches only edges carrying this writer's
// evidence_source, so it never removes another writer's edge into a
// Repository (#7324 contract A). Cross-endpoint BLOCKS and RELATES_TO edges
// are retracted only when row's fence is at least as new as the target's, so
// an out-of-order older generation never deletes a newer edge written by t.
const OutboundRetractCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
WHERE ` + fenceIsWinner + `
MATCH (n)-[e:LINKED_TO_REPO|CHILD_OF|BLOCKS|RELATES_TO]->(t)
WHERE e.evidence_source = row.evidence_source
  AND (NOT type(e) IN ['BLOCKS', 'RELATES_TO'] OR ` + fenceNewerOrEqualTarget + `)
WITH e, row, type(e) + '|out|' + CASE WHEN t:Repository THEN t.id ELSE coalesce(t.work_item_key, '') END AS key
WHERE NOT key IN row.keep
DELETE e`

// InboundRetractCypher deletes inbound BLOCKS and RELATES_TO edges from
// another WorkItem that the node no longer reports, gated on evidence_source
// and the cross-endpoint target fence so an older generation of n never
// deletes an edge written by a newer t. Inbound CHILD_OF is the child's to
// own and is never retracted by the parent's keep list.
const InboundRetractCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
WHERE ` + fenceIsWinner + `
MATCH (t:WorkItem)-[e:BLOCKS|RELATES_TO]->(n)
WHERE e.evidence_source = row.evidence_source
  AND ` + fenceNewerOrEqualTarget + `
WITH e, row, type(e) + '|in|' + coalesce(t.work_item_key, '') AS key
WHERE NOT key IN row.keep
DELETE e`

// NodeDeleteCypher removes a tombstoned WorkItem and every edge on it when
// the tombstone's fence is not older than the stored node's. It returns the
// fence-rejected count.
const NodeDeleteCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
WITH n, ` + fenceNewerOrEqual + ` AS admitted
FOREACH (_ IN CASE WHEN admitted THEN [1] ELSE [] END | DETACH DELETE n)` +
	fenceRejectedReturn

// trackingLock opens every TRACKED_BY statement's guard. The SET and
// REMOVE of a scratch property take the WorkItem's write lock before any
// guard property is read, so a concurrent claim cannot slip between this
// statement's guard check and its write (#12263 F1). The statement's WHERE
// follows it.
const trackingLock = `SET n._tracking_lock = true
REMOVE n._tracking_lock
WITH n, row
WHERE `

// trackingClaimHeld extends fenceIsWinner: the node still carries this
// write's claim token.
const trackingClaimHeld = ` AND n.tracking_claim = row.claim`

// matchedReturn returns, as the counted-write column, how many rows reached
// the end of the statement. An aggregate with no grouping key returns one
// row even when nothing matched.
const matchedReturn = `
RETURN count(n) AS ` + sourcecypher.MatchedCountColumn

// TrackingClaimCypher stamps the write's claim token on each WorkItem that
// carries the row's exact fence, superseding any earlier claim. It returns
// the claimed count; a row whose node is absent or carries another fence
// claims nothing.
const TrackingClaimCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
` + trackingLock + fenceIsWinner + `
SET n.tracking_claim = row.claim` + matchedReturn

// TrackedByMergeCypher MERGEs (Incident)-[:TRACKED_BY]->(WorkItem) for each
// exact Incident uid. The Incident is MATCHed through the incident uid
// constraint and never created; the WorkItem must carry the stored row's
// fence and this write's claim. scope_id and evidence_source sit in the MERGE
// pattern rather than an ON CREATE SET: both are constant for one WorkItem
// uid, and the statement's only SET is then the node lock, which keeps it
// inside the index-key guard's bound-non-key verdict (a relationship SET
// beside a node SET is untracked and fails the guard sweep).
const TrackedByMergeCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
` + trackingLock + fenceIsWinner + trackingClaimHeld + `
UNWIND row.incident_uids AS incident_uid
MATCH (i:Incident {uid: incident_uid})
MERGE (i)-[e:TRACKED_BY {scope_id: row.scope_id, evidence_source: row.evidence_source}]->(n)`

// TrackedByRetractCypher deletes the TRACKED_BY edges into the WorkItem
// from an Incident no longer in its desired set, under the same fence and
// claim guard as the merge. It touches only edges from an :Incident carrying
// this bridge's evidence_source.
const TrackedByRetractCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
` + trackingLock + fenceIsWinner + trackingClaimHeld + `
MATCH (i:Incident)-[e:TRACKED_BY]->(n)
WHERE e.evidence_source = row.evidence_source AND NOT i.uid IN row.incident_uids
DELETE e`

// TrackingReleaseCypher removes the claim token from each WorkItem that
// still carries it, so a finished write leaves no token behind. A token a
// later claim replaced is left alone. It returns the released count.
const TrackingReleaseCypher = `UNWIND $rows AS row
MATCH (n:WorkItem {uid: row.uid})
` + trackingLock + `n.tracking_claim = row.claim
REMOVE n.tracking_claim` + matchedReturn
