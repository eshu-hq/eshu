# internal/reducer/workitem

Reducer domain `work_item_read_model` (#12262). Projects committed Jira
`work_item.record` and `work_item.external_link` facts into
`work_items_current` (migration 501).

## Flow

```text
Jira collector -> work_item.* facts -> projector/workitem intent builder
  -> work_item_read_model intent -> Handler.Handle
  -> factload.LoadFactsForKinds(scope, generation, record + external_link)
  -> buildWrite (decode via schemadecode, own generation only)
  -> pgworkitem.Store.Upsert (fenced, see storage/postgres/workitem/readmodel)
  -> GraphProjector.ProjectWorkItems (optional, #12263, see graphmodel/)
```

- Trigger: `projector/workitem.BuildReadModelReducerIntent` queues one intent
  per scope generation that carries a work item record or external link.
- Records upsert; tombstoned records delete under the fence. External links
  attach to their record by `(provider, provider_work_item_id)`, falling back
  to `(provider, work_item_key)`. A link whose record is not in the
  generation is counted as `orphan_links` and not stored.
- Retried records of one key collapse to a single item (greater fence, then
  greater fact id) before links attach, so the winning item keeps every link.
  Identical links, including one reported both by id and by key, are stored
  once.
- Each stored external link carries a tracking `url_fingerprint`:
  `graphmodel.TrackingFingerprint` of the link's sanitized URL, else the
  collector's own fingerprint when it has the `sha256:` form. `collectLink`
  sets it.
- When `Handler.GraphProjector` is set, a committed, non-superseded write that
  has items or deletions is projected into the Neo4j work item graph after the
  upsert (`WorkItem` nodes, `LINKED_TO_REPO`, `CHILD_OF`, `BLOCKS`,
  `RELATES_TO`, and the incident `TRACKED_BY` bridge; see `graphmodel/`).
  A projection error fails the intent, and the queue retries the whole
  idempotent projection. The projector reads the stored winning rows, not the
  write's payload. A nil `GraphProjector` leaves the domain Postgres-only;
  `cmd/reducer` always wires it.
- No prune: the collector is incremental (JQL updated-since windows).
- Malformed facts (missing identity, non-RFC 3339 times) are quarantined as
  `input_invalid`; the rest still project.

## Telemetry

- `eshu_dp_current_state_read_model_rows_total{table="work_items_current", outcome}`
  with `projected`, `stale_skipped`, `deleted`, `quarantined`, `superseded`.
- `eshu_dp_reducer_input_invalid_facts_total` through
  `factdecode.RecordQuarantinedFacts`.
- Span attributes on the intent span: `read_model.stale_skipped`,
  `read_model.fence_rejection_reason`, `read_model.orphan_links`.
- Log `work item read model projection completed` (INFO; WARN when
  `fence_rejection_reason=stale_fence`).
- The graph projection emits `eshu_dp_graph_bridge_writes_total{family,outcome}`
  under `work_item_graph` and `incident_work_item_tracking`, and its own
  completion log. See `graphmodel/README.md`.

## Contract

`fact_bindings.go` binds `work_item.record` and `work_item.external_link` to
`Handle` (Contract System v1).
