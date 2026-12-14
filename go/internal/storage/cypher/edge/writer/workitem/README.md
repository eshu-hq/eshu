# internal/storage/cypher/edge/writer/workitem

Neo4j writer for the work item graph (#12263). The builder lives in
`internal/reducer/workitem/graphmodel`; this package turns its `Write` and
`TrackingRow` values into batched `UNWIND` statements.

## Statements

`WriteWorkItemGraph` runs, one statement at a time:

1. `NodeCreateCypher`: MERGE `WorkItem {uid}`, stamp on create.
2. `NodeUpdateCypher`: fenced resync when the content hash differs. Counted.
3. Edge merges: `LINKED_TO_REPO`, `CHILD_OF`, `BLOCKS` out and in,
   `RELATES_TO` out and in. Anchors are MATCHed, never MERGEd.
4. `ChildrenMergeCypher` and `ChildrenRetractCypher`: the parent side of
   `CHILD_OF`, keyed by the children's `parent_key` (`evidence_source`-guarded).
5. `OutboundRetractCypher` and `InboundRetractCypher`: delete owned edges
   missing from the node's keep list (`evidence_source`-guarded, and
   cross-endpoint `BLOCKS`/`RELATES_TO` writes/retracts require `row`'s fence
   >= target `t`'s fence so an older endpoint never resurrects or deletes a
   newer endpoint's edge). Inbound `CHILD_OF` is never retracted by the
   parent's keep list.
6. `document.WorkItemBridgeStatements`: WorkItem side of the two-sided
   `REFERENCES_WORK_ITEM` bridge (`WorkItemSourceRetractCypher` then
   `WorkItemSourceMergeCypher`).
7. `NodeDeleteCypher`: fenced `DETACH DELETE` of tombstones. Counted.

`TRACKED_BY` is written under an optimistic per-node claim (#12263 F1):

1. `ClaimIncidentTracking` runs `TrackingClaimCypher`. It stamps the
   caller's claim token as `tracking_claim` on each `WorkItem` that carries
   the row's exact fence, replacing an earlier claim. Counted: claimed rows.
2. `WriteIncidentTracking` runs `TrackedByMergeCypher`, then
   `TrackedByRetractCypher`, which deletes only `TRACKED_BY` edges from an
   `:Incident` carrying `evidence_source=reducer/incident-work-item-tracking`.
   Both require the node's fence and the caller's claim.
3. `TrackingReleaseCypher` removes the claim when the node still carries
   it. A finished write leaves no token behind; `ReleaseIncidentTracking` runs
   the same claim-scoped release on error paths after claiming. Counted:
   released rows.

Each of the four statements opens with
`SET n._tracking_lock = true REMOVE n._tracking_lock`. That takes the
`WorkItem` write lock before the `WHERE` reads a guard property. A claim
from another transaction then waits instead of slipping between this
statement's guard and its write. A token is fresh per attempt and never
reused on retry, so a released or superseded token never matches again.

## Anchors And Indexes

| Lookup | Backing schema |
| --- | --- |
| `WorkItem {uid}` | `work_item` uid uniqueness constraint |
| `WorkItem {work_item_key}` | `work_item_key` index |
| `WorkItem {parent_key}` | `work_item_parent_key` index |
| `Repository {id}` | `repository_id` constraint |
| `Incident {uid}` | `incident` uid uniqueness constraint |
| `DocumentationDocument {referenced_work_item_keys}` | `documentation_document_referenced_work_item_keys_ft` FULLTEXT index (`WorkItemSourceMergeCypher`, Neo4j-only) |

## Fencing

Fences compare with the generation-aware predicate of #12769, the same text
the supply-chain writer uses. Edge statements require the stored node to
carry the row's exact fence (`fenceIsWinner`), so an outranked write leaves
edges alone.

No-Regression Evidence: every statement anchors on the `WorkItem` uid
constraint and expands through an indexed `work_item_key` or `parent_key`
seek, or a single node's own relationships. Input cardinality is one row per
changed work item, batched by `sourcecypher.DefaultBatchSize`. The fan-out is
the item's own links. Not measured against a live Neo4j in this change
(NOT_CHECKED).

Observability Evidence: the writer reports counters through
`sourcecypher.WriteCountsCollector`. The projector emits
`eshu_dp_graph_bridge_writes_total` and the completion log.

No-Regression Evidence: the #12263 F1 claim changes what one tracking
attempt runs per batch. Before, it ran 2 statements: merge and retract. Now
it runs 4: claim, merge, retract, and release. The claim and release are the
two added statements. Each seeks `WorkItem {uid}` through the `work_item`
uid uniqueness constraint and touches only that node. The merge still seeks
`Incident {uid}` through the `incident` uid uniqueness constraint. The merge
and retract gain the lock prefix and the claim predicate, both on the
already-seeked node. The lock prefix sets and removes one property on that
node. No statement adds a label scan, and no statement fans out beyond the
item's own `TRACKED_BY` edges. Input cardinality stays one row per item,
batched by `sourcecypher.DefaultBatchSize`. Not measured live: EXPLAIN and
timing against Neo4j are pending with the coordinator (NOT_CHECKED).

Observability Evidence: the claim and release return counted
`MatchedCountColumn` rows. The projector turns them into
`eshu_dp_graph_bridge_writes_total{family="incident_work_item_tracking",
outcome="fence_rejected"}` for unapplied rows, and the completion log splits
`tracking_not_claimed` from `tracking_claim_superseded`. `PropertiesSet`
is not a clean signal for tracking writes: it includes the lock prefix's
property writes (the exact per-node count was not checked live).
