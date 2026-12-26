# goldengate

The pure, importable **assertion core** of Eshu's B-7 golden end-to-end corpus
gate ([#3800](https://github.com/eshu-hq/eshu/issues/3800)). It owns the typed
contract of the B-12 golden snapshot and every `Evaluate*` function that turns an
observed value plus that contract into a `Finding` — with **no I/O**.

## Why it is its own package

The assertions used to live in `package main` inside `cmd/golden-corpus-gate`,
so nothing else could import them. Two consumers need the *same* logic:

- **`cmd/golden-corpus-gate`** — the in-repo gate. Wires a live pipeline (real
  Postgres, real NornicDB over Bolt, a running `eshu-api` / `eshu-mcp-server`),
  reads observed values from those systems, and feeds them to these functions.
- **`go/internal/conformance`** — the out-of-tree contributor conformance suite
  ([#4112](https://github.com/eshu-hq/eshu/issues/4112) / R-10). Replays a
  committed cassette through the offline materialization seam with **zero
  provider credentials and zero Docker**, derives the same observed values in
  memory, and feeds them to these *same* functions.

Because both call the identical `Evaluate*` logic, the contributor's
credential-free proof and the in-repo gate cannot drift — there is no forked
assertion copy to keep in sync. `cmd/golden-corpus-gate/shared.go` re-exports
these symbols under package-local names so the gate's existing call sites and
tests are unchanged.

## What it contains

| File | Holds |
|------|-------|
| `snapshot.go` | `Snapshot` and its nested contract types (`GraphSnapshot`, `CountRange`, `RequiredCorrelation`, `RequiredNode`, `RequiredSelfLoop`, `DrainAssertions`, `DrainBound`, `QueryShapes`, `QueryShape`, `AbsentWhenPresent`) plus `LoadSnapshot`. |
| `report.go` | `Finding` and `Report` — the pass/fail accumulator with the required/advisory split. |
| `evaluate.go` | `DrainCounts` and every `Evaluate*` function (drains, required correlations, edge/node properties, required/present nodes, required self-loops, node/edge counts, query shape, API/MCP/CLI parity, timing). |
| `row_tokens.go` | `GraphElementProperties` and `EvaluateUnresolvedRowTokens`, the always-required check that no node or edge property holds an unresolved `row.<key>` token (#6782). |
| `row_keys.go` | `writePathRowKeys`, the plain (non-snake_case) `row.<key>` reads in the Go write path. `row_keys_test.go` derives it from source and fails on drift. |
| `query_shape_paths.go` | Bounded deep JSON path/value assertions for query shapes, including array traversal with `[]`. |
| `delta_union.go` | The delta-union file-set assembly and comparison (#7797). |
| `delta_readers.go` | `DeltaReaderAssertions` (the snapshot's `graph.delta_reader_assertions`) and `EvaluateDeltaReaderAssertions` (#10022): reducer-output edges of one delta-active repository, asserted at a full and a delta stage. |

## Assertion semantics worth knowing

- **Required vs advisory.** A required finding that fails makes `Report.Failed()`
  true; an advisory finding is reported but never blocks. The minimal gate blocks
  only on a configured subset and reports the rest advisory.
- **Edge properties are absence-zero.** Among the evidence-narrowed matching
  edges, *any* edge missing the property (or carrying a non-allowed value) fails.
  No matching edges passes vacuously — the companion `MinimumCount` finding
  guards existence.
- **Node properties are presence-positive.** At least `MinimumCount` nodes must
  carry a non-empty (optionally pinned) value. A label legitimately contains
  property-less nodes (a `LICENSE` has no language), so the gate asserts a floor
  of tagged nodes rather than the absence of any untagged node.
- **Self-loops are closed-range, not floor-only.** `RequiredSelfLoop` pins the
  count of `(n:Label {NodeProperty: NodePropertyValue})-[:Relationship]->(n)`
  edges to `[MinimumCount, MaximumCount]`. A floor alone cannot separate
  "genuine recursion survives" from "every declaration became a spurious
  self-loop" (the [#5332](https://github.com/eshu-hq/eshu/issues/5332) class of
  bug) since both push the same observed count up — the ceiling is what catches
  the regression. `NodeProperty`/`NodePropertyValue` scope the match to one
  language/family sharing a node label so it is not conflated with another's
  self-loop count.
- **Row tokens are matched against the keys a writer can read.**
  `EvaluateUnresolvedRowTokens` flags `row.<key>` when the key is in
  `writePathRowKeys`, is snake_case, or is the property's own name. So it
  catches `s3_internet_exposure_state = "row.state"` under any property name,
  while a File named `row.go` passes. `TestWritePathRowKeysMatchSource`
  derives `writePathRowKeys` from every non-test Go string literal under
  `go/internal`, `go/cmd`, and `go/pkg`, and fails on a missing or stale key.
  `TestOnlyRowBindingWritesMapValues` fails when any other `UNWIND` binding is
  dereferenced as a map, unless it is a reviewed read-only entry in
  `readOnlyMapBindings`. The coverage limit: Cypher that is not a Go string
  literal in those trees, or a statement assembled across files, is outside
  the derivation.
- **Query path assertions are explicit.** `RequiredJSONPaths` and
  `RequiredJSONValues` walk only the dot paths named by the snapshot. A `[]`
  suffix traverses a non-empty array, which lets the dead-code replay library
  assert evidence citations and confidence labels without an unbounded response
  scan. `RequiredJSONArrayBounds` checks the count and required item fields of
  one array at a named nested path, so an enveloped MCP result can preserve its
  semantic truth while still rejecting missing or extra result rows. A count-only
  bound accepts scalar items; item-object validation applies when required item
  fields are declared.
- **Mutual-exclusion assertions catch disclosure-vs-served contradictions.**
  `RequiredAbsentWhenPresent` (`AbsentWhenPresent`) fails only when a sibling
  JSON path is present AND a domain marker path (e.g.
  `evidence_boundaries[].domain`) resolves the matching domain value in the
  SAME response — the class of bug that shipped twice on
  [#5472](https://github.com/eshu-hq/eshu/issues/5472): a tool claims a domain
  is absent while a sibling field in its own response actually serves it. Both
  sides passing vacuously when the sibling is absent keeps existing, honest
  boundary disclosures green; the companion existence assertions
  (`RequiredJSONPaths`/`RequiredJSONValues` on `evidence_boundaries[].domain`)
  still guard that a real boundary is disclosed in the first place.
- **Not every wired `RequiredAbsentWhenPresent` check can fail today.** The
  snapshot wires both checks (`ci_cd_evidence`, `code_to_runtime_trace`) on
  all four tools that disclose these domains (`get_service_story`,
  `get_repo_story`, `get_workload_story`, `trace_deployment_chain`), but only
  3 of those 8 checks can currently go red: both checks on
  `get_service_story`, and the `ci_cd_evidence` check on `get_repo_story` —
  these are the handlers that emit the sibling field the assertion inspects.
  The other 5 (both checks on `get_workload_story` and
  `trace_deployment_chain`, plus `get_repo_story`'s `code_to_runtime_trace`
  check) pass vacuously today because those handlers do not yet emit the
  sibling field; they stay wired as defense-in-depth so a future handler that
  adds `ci_cd_evidence` or `code_to_runtime_trace` to one of those tools while
  still disclosing the domain absent is caught immediately.
- **CLI parity is explicit metadata.** `query_shapes.cli` rows must name their
  CLI argv and truth class. `EvaluateQuerySurfaceParity` checks every
  `parity_with` peer exists and carries the same truth class, so API/MCP/CLI
  shared query surfaces cannot drift silently in the committed snapshot.
- **A delta-reader expected failure must stay a failure.** At stage `delta`, an
  edge marked `expected_failure` passes only while it is absent; a surviving
  edge is a required failure that names the defect and tells the fixing PR to
  remove the marker. Stage `full` requires every edge, markers included, so a
  marker can never pass an edge no generation produced. A scope whose active
  generation does not match the stage fails, so neither stage passes vacuously.
- **An empty `Report` is a failure.** A gate that asserted nothing has not proven
  anything.

## Testing

Pure unit tests live beside the code (`evaluate_test.go`, `report_test.go`,
`property_test.go`, `snapshot_test.go`). They run in every default
`go test ./...` pass — no backend, no network:

```bash
cd go && go test ./internal/goldengate/... -count=1
```
