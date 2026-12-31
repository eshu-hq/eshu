# #5351 Ifá materialized-edge coverage — roadmap / known gaps

Moved out of `specs/ifa-materialized-edge-coverage.v1.yaml`'s trailing comment
block to keep that manifest under the repository's 500-line policy cap; the
manifest itself carries only a short pointer to this file. Nothing here is a
`coverage:` or `waivers:` row — this is prose, discoverable from the gate
itself per the manifest's own claims-ledger rule, not only from a PR body.

These are UNCLAIMED dimensions per that rule: a maintainer reads anything
listed here as unproven unless the manifest's own `coverage:` rows say
otherwise. They are recorded so the honest gaps travel with the gate rather
than living only in a PR description.

- sql_relationships DELTA-LIVE is proven by the delta_tombstone row in the manifest:
  the ifa-determinism matrix drives gen 1, asserts its exact nine-edge set,
  drives gen 2 with the reused source_run_id, drains again, and asserts the
  accumulated exact nine-edge set with INDEXES retargeted to orders.
- sql_relationships FAULT is covered. #5555 rebuilt both cells
  (go/tools/internal/conformance/runner/fault_injection.go) so they target the
  sql_relationship_materialization / sql_relationships work item
  specifically (a domain-scoped claimed-row precondition and a SQL edge
  MERGE anchor, not CloudResource). cell_killworker_sql and
  cell_failgraphwrite_sql are green live, so the family carries no waiver.
- code_calls BASELINE and FAULT are covered by the exact-set replay and two
  domain-scoped recovery cells described in the manifest (#5991).
- documentation_edges BASELINE and FAULT are covered by exact five-edge
  assertions and two domain-scoped recovery cells (#5994). #12263 added the
  two DOCUMENTS_REPO edges: one from a repository mention
  (`match_basis=repository_id`) and one from a repository link resolved by
  normalized remote URL (`match_basis=remote_url`). The second link to the
  mention's repository proves that the URL template keeps the
  `repository_id` basis. The cassette covers a URL that matches no
  repository. It has no case where two Repository nodes share one
  normalized URL. That case is pinned only by a template-shape unit test
  (`WHERE size(candidates) = 1`) and by the Odù matcher's uniqueness check.
  The live gates have not run against the five-edge set yet.
- REFERENCES_WORK_ITEM (DocumentationDocument to WorkItem) is projected under
  `documentation_document_graph` and reconciled from the WorkItem side under
  `work_item_graph` with exact `work_item_key` uniqueness and evidence-scoped
  retract (`reducer/documentation-work-item`). Live Ifá determinism and
  fault-injection coverage is tracked under the `documentation_document_graph`
  and `work_item_graph` waivers in
  `specs/ifa-materialized-edge-coverage-direct.v1.yaml` (#6228).
- rationale_edges BASELINE and FAULT are covered by full-record assertions
  in both matrices. The determinism matrix also proves its generation-2
  exact-one survivor; that delta behavior is not a separate required row.
- deployable_unit_edges BASELINE and FAULT are covered once its vacuity
  guard is dispatched and its Odù cataloged (#5993/#6158).
- workload_dependency BASELINE and FAULT are covered by its Odù and
  expected-edge-set fixture (#6003).
- handles_route, runs_in, and invokes_cloud_action BASELINE and FAULT are
  covered by exact-set edge assertions (2/2/1 edges respectively),
  reproduced after a domain-scoped graph-write-failure recovery cell
  anchored at each family's own MERGE template, marker-asserted, drained
  with zero dead letters, and digest-matched against the shared trio
  baseline (#5995/#6000/#5997). #6208 closes the mid-pipeline kill/reclaim
  gap with a `runner_lease_hold` on each family's production partition-lease
  advisory key. Each custom cell proves the pre-reducer false control, waits
  for the family's pending intent and an exact lock waiter, kills and joins
  that reducer, releases the holder, then restarts and drains before the same
  exact-set and digest checks. Holding one domain key parks all four workers
  in the process-wide `SharedProjectionRunner` cycle, so unrelated shared
  projection domains can pause for the hold interval; the proof does not
  claim family-local isolation. The existing `cell_failgraphwrite_*` cells
  still prove the separate, family-scoped Cypher retry seam.
- No allProjectionDomains family carries a waiver as of the change that
  retired the trio's waivers: the epic #5344 umbrella #5543, decomposed
  into per-domain child issues #5991-#6003, is complete.
