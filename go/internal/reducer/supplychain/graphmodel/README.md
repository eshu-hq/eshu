# internal/reducer/supplychain/graphmodel

Reducer-side builder for the supply-chain graph (#12258). It turns one scope
generation's facts and decisions into nodes and edges for Neo4j. The Cypher
lives in `internal/storage/cypher/edge/writer/supplychain`.

## Model

| Node | Id | Edges it owns |
| --- | --- | --- |
| `SBOMDocument` | document id | `(ContainerImage)-[:HAS_SBOM]->`, `(ContainerImage)-[:CONTAINS_COMPONENT {document_id}]->(Package\|PackageVersion)` |
| `Attestation` | statement id | `(ContainerImage)-[:HAS_ATTESTATION]->` |
| `CIRun` | `ci_run:<provider>:<run_id>:<attempt>` | `(Repository)-[:RUNS_PIPELINE]->`, `-[:PRODUCES_IMAGE]->(ContainerImage)` |
| `CIDeployment` | `ci_deployment:<provider>:<deployment_id>` | `(Repository)-[:RUNS_PIPELINE]->`, `-[:DEPLOYED_TO_ENVIRONMENT]->(Environment)` |
| `SecurityAlert` | `security_alert:<kind>:<provider>:<repo>:<key>` | `-[:FLAGS_REPOSITORY]->(Repository)`, `-[:REFERENCES_ADVISORY]->(AdvisoryGroup)` |

Anchors are matched, never created. An edge whose anchor is absent is not
written. `ContainerImage` in this table is the image digest anchor: the
writer matches it on a single-platform `:ContainerImage` and on a multi-arch
`:ContainerImageIndex` (#12260).

## Where It Runs

A `Projector` has no domain of its own. `go/cmd/reducer` builds one and
passes it to `reducer.DefaultHandlers` as `SupplyChainGraphProjector`. The
default domain catalog sets an optional hook on three handlers:

| Handler | Hook field | Method |
| --- | --- | --- |
| `sbomattest` attachment | `GraphProjector` | `ProjectSBOMAttestation` |
| `cicdrun` correlation | `GraphProjector` | `ProjectCICD` |
| `securityalert` reconciliation | `GraphProjector` | `ProjectSecurityAlerts` |

A projection error fails the intent, so the queue retries it. An empty build
makes no graph call.

## Rules

- Only facts of the input's own scope and generation are read. A CI/CD
  patch snapshot contributes only same-scope live runs.
- Per node, the highest fence wins. At an equal fence a tombstone wins; two
  live facts that disagree on an anchor drop that edge and count as
  `ambiguous_skipped`. Fences compare with `Fence.Equal` (generation, token,
  and `ObservedAt` instant), never `==`: one instant in two time zones is one
  fence.
- `Fence` is generation-aware (#12769). The fencing token is the work
  item's lease token and restarts at 1 every generation, so it orders writes
  of one generation only: same `GenerationID` compares the token, then
  `ObservedAt`; different generations compare `ObservedAt`, then the token,
  then the bytewise greater `GenerationID`, so of two generations with the
  same `(ObservedAt, Token)` exactly one is `After` the other.
  `FenceOf` stamps the envelope's generation on every fence.
- An SBOM document anchors on the one exact digest all its attached
  decisions agree on. Two digests, a host subject, or a non-sha256 subject
  give no image or component edge.
- `ComponentsComplete` is false when a component of the document failed
  decode, or when a component named no document. The writer then keeps the
  document's existing component edges instead of retracting them.
- A dependency alert references the AdvisoryGroup of each canonical CVE id;
  with no CVE it references each GHSA id. A bare `CVE-` or `GHSA-` prefix is
  not an id. Equal-fence disagreement drops every advisory edge of that
  alert.
- A minimal tombstone keyed by `provider_alert_number` formats the decoded
  JSON number in base 10, the live path's rule, so `1000000` never becomes
  `1e+06` and the deletion hits the node the live fact wrote.
- SecurityAlert properties are metadata only: no summary, description,
  message, snippet, secret value, or free-text comment.
- An SBOM component with no `package_id` falls back to
  `packageidentity.PackageIDFromPURL(purl)`, the canonical id the package
  registry writer keys `Package.uid` by, and its version falls back to the
  purl version (only for a `pkg:` string; anything else yields none). A component with no `package_id` and no parseable purl
  names no package, writes no component edge, and counts as
  `unresolved_skipped`; the document stays retractable.
- A SecurityAlert's `FLAGS_REPOSITORY` anchor and `repository_id` are the
  canonical repository id `SecurityAlertInput.ResolveRepository` returns
  (#12260). Its node id and `provider_repository_id` stay on the provider
  repository id, so a tombstone always deletes the node its live fact
  wrote. An unresolved repository writes no `FLAGS_REPOSITORY` edge and
  counts as `unresolved_skipped`; an ambiguous one counts as
  `ambiguous_skipped`. Both keep the provider id on `repository_id`, as do
  two facts for one alert at the same fence that resolve to different
  repositories; that conflict writes no `FLAGS_REPOSITORY` edge and counts
  as `ambiguous_skipped`. Each alert node counts its repository skip at most
  once, after the newest fence wins: same-fence facts whose outcomes
  disagree (resolved against unresolved, or unresolved against ambiguous)
  count one `ambiguous_skipped`, and an outranked fact or a winning
  tombstone counts nothing. A nil resolver keeps the decoded
  `repository_id`.

## Telemetry

- `eshu_dp_supply_chain_graph_writes_total{family, outcome}` with outcomes
  `edges_desired`, `ambiguous_skipped`, `undecodable_skipped`,
  `unresolved_skipped`,
  `nodes_created`, `nodes_deleted`, `edges_created`, `edges_deleted`,
  `fence_rejected`, `failed`. `fence_rejected` is `WriteStats.FenceRejected`:
  node updates and deletions a stored node's fence outranked (#12769).
- Span attributes `supply_chain.fence_rejected` and
  `supply_chain.fence_rejection_reason` (`stale_fence` or `none`) on the
  caller's active span.
- Log `supply chain graph projection completed` with scope, generation,
  family, counts, `fence_rejected`, `fence_rejection_reason`, and duration:
  INFO, or WARN when `fence_rejected > 0`.
