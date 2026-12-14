# internal/reducer/workitem/graphmodel

Reducer-side builder for the work item graph (#12263). It turns the stored
`work_items_current` rows of one scope into `WorkItem` nodes and their edges,
and joins work items to PagerDuty incidents. The Cypher lives in
`internal/storage/cypher/edge/writer/workitem`.

## Model

| Node | Id | Edges it owns |
| --- | --- | --- |
| `WorkItem` | `work_item:` + sha256(scope, provider, provider_work_item_id) | `-[:LINKED_TO_REPO]->(Repository)`, `-[:CHILD_OF]->(WorkItem)`, `-[:BLOCKS]->(WorkItem)`, `-[:RELATES_TO]->(WorkItem)` |
| (bridge) | | `(Incident)-[:TRACKED_BY]->(WorkItem)` |

`Repository` and `Incident` are anchors owned by other writers. The writer
matches them and never creates them. An edge whose anchor is absent is not
written.

## Where It Runs

A `Projector` has no domain of its own. `go/cmd/reducer` builds one and
passes it to the default handlers:

| Handler | Hook field | Method |
| --- | --- | --- |
| `workitem` read model | `GraphProjector` | `ProjectWorkItems` |
| `incident` routing materialization | `WorkItemTracking` | `ReconcileIncidentTracking` |

A projection error fails the intent, so the queue retries it. A superseded
read-model write projects nothing.

## Rules

- The projector reads the stored winners back from `work_items_current`.
  The node fence is the stored row's fence, so a stale write never reaches
  the graph.
- `CHILD_OF` needs exactly one `WorkItem` with the parent key in the same
  scope and provider. A parent equal to the item's own key is dropped.
- `BLOCKS` points from blocker to blocked. An outward "Blocks" link means
  this item blocks the target; an inward one means the target blocks it. A
  "Blocks" link with no direction is unresolved.
- `RELATES_TO` is symmetric. Both reports become one edge from the smaller
  `work_item_key`.
- Other link types (duplicates, clones, custom) write nothing and count as
  `unresolved_skipped`.
- `TRACKED_BY` matches an exact URL fingerprint only. The incident side
  uses `sanitized_html_url`, else `source_url`, from active, non-tombstoned
  `incident.record` facts. Two incident ids with one fingerprint count as
  `ambiguous_skipped` and write nothing.
- An item's tracking row always reaches the writer, even when empty, so a
  removed link retracts its edge on the item's next write.
- The incident side re-reads only the items that link a URL the incident
  generation carries, tombstones included. A new URL gains its edges and a
  tombstoned incident loses the edges into items linking its tombstone's
  URL. An incident whose URL moved gains edges to items linking the new URL;
  an item that links only the old URL keeps its edge until its own work item
  write re-projects it.

## TRACKED_BY Ordering

Both callers write an item's full `TRACKED_BY` set, so they race on the
same `WorkItem` (#12263 F1). Each attempt draws a fresh claim token from
`crypto/rand` and runs:

| Caller | Order |
| --- | --- |
| `ProjectWorkItems` | `ListCurrent`, `WriteWorkItemGraph`, `ClaimIncidentTracking`, read active incidents, `WriteIncidentTracking` |
| `ReconcileIncidentTracking` | `ListByLinkFingerprints`, `ClaimIncidentTracking` with each row's stored fence, read active incidents, `WriteIncidentTracking` |

The claim lands only on a node that carries the row's fence, and a later
claim replaces an earlier one. The write's merge and retract apply only while
the node still carries that fence and claim, then the write removes its own
claim. So the set that lands comes from the last claimer, and that caller
read the incidents after it claimed. An incident commit after that read
starts another reconcile, which claims again. A reconcile whose row fence is
stale, or whose node does not exist yet, claims nothing. The work item write
that owns the newer node claims after its node write and reads the incidents
after the commit.

Both Postgres reads use the reducer's primary handle (`go/cmd/reducer`
`newWorkItemGraphProjector`), the same one the read-model write commits on.
- Assignee and reporter identity are not node properties.

## Telemetry

- `eshu_dp_graph_bridge_writes_total{family,outcome}` with families
  `work_item_graph` (nodes and their owned edges) and
  `incident_work_item_tracking` (every `TRACKED_BY` count, from both
  callers). For the tracking family, `fence_rejected` also counts tracking
  rows the write did not apply: rows whose node was absent or carried
  another fence at claim time, and rows a later claim superseded. Both stay
  0 when the executor reports no counted writes.
- Span attributes `work_item_graph.fence_rejected`,
  `work_item_graph.ambiguous_skipped`, `work_item_graph.tracking_not_claimed`,
  and `work_item_graph.tracking_claim_superseded`.
- Log `work item graph projection completed`, once per family a call
  writes, with `tracking_not_claimed` and `tracking_claim_superseded`. It
  is INFO, or WARN with `fence_rejection_reason=stale_fence` when a node
  fence or a tracking claim was rejected. A superseded claim alone logs
  INFO with `fence_rejection_reason=claim_superseded`.
