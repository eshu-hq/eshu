# legacy/workload

Detection and retirement-safety rules for the name-only `Workload` nodes left
over from the repository-scoped identity change.

## Why it exists

After the cutover a `Workload` should be keyed `workload:<repo_id>:<name>`.
A deployment that missed the cutover's delete step still holds the old
`workload:<name>` node beside the new one. A by-name lookup then sees two
candidates for one service and the resolver (correctly) refuses to guess, and
the reducer's handle ladder skips edges as `workload_handle_ambiguous`.

## What it owns

| piece | file | what it does |
|---|---|---|
| `Candidate`, `InstanceRef`, `InstanceTwin`, `Facts`, `Verdict`, `Evaluate`, `IsLegacyID`, `IsLegacyInstanceID`, `TwinID`, `TwinInstanceID` | `evaluate.go` | pure decision logic over facts already read from the graph |
| `Detect`, `Options`, `Report`, `Reader` | `detect.go` | pages the candidates and reads the facts through a graph read port |
| read statements, `DeleteNeo4jCypher`, `MaxBatch` | `cypher.go` | the Cypher text; one definition shared by every caller |
| `RetireRequest`, `RetireResponse`, `RetireCandidate`, `ErrInvalidRequest`, `ErrBackendUnvalidated`, `ErrWriterUnavailable` | `retirement.go` | the admin route contract, shared by `internal/runtime` (HTTP) and the reducer runner |

## Contract

- Eligible means all of: legacy shape and no `generation_id`; a scoped twin
  with a `generation_id` that the same repository `DEFINES`; either no
  referencing `WorkloadInstance` (by edge or by `workload_id`) or every
  referencing `WorkloadInstance` is a verified superseded pre-#5385 legacy
  instance (`workload-instance:<name>:<environment>`, no `generation_id`,
  matching trimmed name and own non-blank `repo_id`, empty or self
  `workload_id`, a generation-stamped canonical twin `WorkloadInstance`
  attached via `INSTANCE_OF` to the scoped `Workload` twin with matching
  `workload_id` and `repo_id`, and only safe outgoing edges: `INSTANCE_OF` to
  the candidate `Workload`, `DEPLOYMENT_SOURCE` to a `Repository`, or `RUNS_ON`
  to a `Platform`); and only safe relationships on the `Workload` (`DEFINES`
  from the node's own repository, `SAME_NAME` to another `Workload`, or
  incoming `INSTANCE_OF` from a verified superseded legacy `WorkloadInstance`).
- The first reason that applies is reported: `has_instances`, then `no_twin`,
  then `relationships`. An un-twinned candidate with referencing instances
  still reports `has_instances` (fail-closed precedence).
- A name or repository id with leading or trailing whitespace resolves to its
  trimmed twin: `TwinID` joins the trimmed parts, the delete matches with
  `trim()`, and the own-repository comparisons trim on both sides. The node is
  an ordinary candidate, reported with its trimmed twin id, counted by
  `WithScopedTwin`, and deletable when it passes every clause. Trim scope is
  ASCII whitespace (space proven live; tab, LF, CR equivalent by probe);
  no-break space is out of scope. A padded repository id leaves the name
  clean, so the node still matches a by-name selector and makes the name
  ambiguous until retired. A name padded only at the start matches only its
  exact handle (`workload: svc`); padded at the end, or at both ends, it
  matches no selector, because selectors are trimmed on entry.
- The negative clauses are decided in Go on purpose, so one code path serves
  readiness, the dry run, and the pre-delete verification, and the reads avoid
  the shapes `the graph backend pitfalls notes` records as unreliable
  on the graph backend. Only Neo4j was tested, by owner direction.
- `DeleteNeo4jCypher` takes each named `Workload` node's write lock first,
  collects referencing `WorkloadInstance` nodes into deduplicated `insts`,
  takes each instance's write lock, re-evaluates every clause inside the
  statement (including separate `NOT EXISTS` guards against newly-arrived
  instances outside `insts`), and atomically deletes every verified superseded
  instance together with the `Workload`, so the dry run is advisory and the
  delete is the gate. A writer that changes `w`, any locked `x IN insts`, or
  their relationships while the delete runs either makes the delete wait and
  re-read (a property write) or makes Neo4j abort one of the two transactions
  (a new relationship); `TestLiveDeleteNeo4jRechecksAfterTheLockWait` proves
  both on `w` and `TestLiveDeleteNeo4jCoRetiresSupersededInstances` proves
  co-retirement and lock-wait recheck on locked `x IN insts`. A writer that touches none of those locked nodes (a new
  `WorkloadInstance` naming `w` only by its `workload_id` property, the
  canonical `Workload` twin losing its `DEFINES`, or a canonical
  `WorkloadInstance` twin losing its `INSTANCE_OF`) is not seen, so retirement
  runs in a quiet window against one reducer pod. It is Neo4j only.
- `NodesDeleted()` reporting caveat: Neo4j's transaction summary counts every
  deleted node in the statement. When a legacy `Workload` is retired together
  with `k` verified superseded legacy `WorkloadInstance` nodes,
  `NodesDeleted()` reports `1 + k` for that workload, so the runner's `deleted`
  total can exceed the eligible `Workload` candidate count.

## Why a separate leaf package

`go/internal/query` (hosted readiness), `go/internal/runtime` (the admin
route), and the reducer all need the same detection or its contract types.
`query` and `runtime` must not import the reducer, and this code has nothing
to do with the canonical writers, so it is not in a reducer or
`storage/cypher` package. This package depends only on `workloadid` and the
standard library, so every side imports it and none imports another.

## Used by

- `go/internal/query` hosted readiness (`workload_identity_leftovers`).
- `go/internal/reducer/workload/legacy/retire` (dry run and execute).
- `go/internal/runtime` admin route (request, response, and error types only).
- `go/internal/query/entity` service story: the `legacy_id` marker on a
  service workload candidate (`service_workload_candidate_maps.go`).
- `go/cmd/reducer` wires the retirement runner onto the reducer's Neo4j
  executor.
