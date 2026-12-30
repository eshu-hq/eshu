# internal/reducer

`internal/reducer` owns cross-domain materialization, queued repair, and
shared projection that runs after source-local facts have been committed by
the projector. It is the authoritative owner of canonical graph truth for
cross-source and cross-scope domains.
Dependency-neutral domain, intent, result, and handler vocabulary lives in
[`contract`](contract/README.md); this root package stays minimal (re-exporting
the `Domain` and `Intent` contract catalog, worker-lane definitions, and
direct materialized-edge family catalogs; legacy `aliases_*.go` shims are
retired). Execution runtime and worker-service loops live in
[`engine`](engine/README.md), domain registration in
[`registry`](registry/README.md), fact plumbing in `facts/`, shared projection
and readiness in `intents/`, and domain materializers under clear domain trees:
`aws/`, `cloud/`, `cloudflare/`, `gcp/`, `kubernetes/`, `terraform/`, `code/`,
`supplychain/`, `security/`, `container/`, `packages/`, `workload/`,
`observability/`, `incident/`, `catalog/`, `cicd/`, `search/`, `maintenance/`,
`retirement/`, `status/`, `freshness/`, `documentation/`, `vault/`, and
`workitem/`. `ParseDomain` admits the known reducer validation identifiers,
including the three reserved non-registrable identifiers; shared-projection
names remain a separate catalog.

Reducer changes carry the highest correctness risk in the codebase. Wrong
graph truth, query truth, or deployment truth is a product failure. Track the
full path — raw evidence → admitted candidate → projected row → graph write →
query surface — before changing ordering, admission, retries, or
backend-specific behavior. See the `eshu-correlation-truth` skill.
Code reachability projection computes a bounded transitive reachable set from
root code entities over `CALLS`, `REFERENCES`, and `INHERITS`, preserving the
weakest provenance method on each path so downstream dead-code reads can use
materialized `code_reachability_rows` without promoting weak guesses to truth.
The runner partitions work by the `(scope_id, generation_id, repository_id)`
conflict key and projects disjoint partitions concurrently (bounded by
`ESHU_REDUCER_WORKERS`, clamped to host CPUs); same-key inputs stay in one
ordered partition so the per-repository DELETE+INSERT replacement never races.
Traversal is bounded by `MaxDepth` and `MaxVisited`; a truncated snapshot is
logged and its omitted entities fall back to the legacy incoming-edge lookup
rather than being asserted dead. See
[dead-code-reachability-spec.md](../../../docs/public/reference/dead-code-reachability-spec.md) for the
concurrency, bounds, backend-parity, and benchmark/observability evidence.

## Where this fits in the pipeline

```mermaid
flowchart LR
  Projector["internal/projector\n(source-local projection)"] --> ProjPhase["graph_projection_phase_state\n(canonical_nodes_committed)"]
  ProjPhase --> ReducerQ["Reducer queue\n(Postgres fact-work)"]
  ReducerQ --> Reducer["internal/reducer\nclaim → execute → ack"]
  Reducer --> CypherWrite["internal/storage/cypher\n(EdgeWriter, CanonicalNodeWriter)"]
  CypherWrite --> GraphBackend["Graph backend\n(Neo4j)"]
  Reducer --> PhasePublish["graph_projection_phase_state\nphase publications"]
  PhasePublish --> SharedRunners["SharedProjectionRunner\nCodeCallProjectionRunner\nRepoDependencyProjectionRunner"]
  SharedRunners --> CypherWrite
```

## Internal flow

```mermaid
flowchart TB
  Service["Service.Run()"] --> MainLoop["runMainLoop()\nsequential or concurrent workers"]
  MainLoop --> Claim["WorkSource.Claim()\nor ClaimBatch()"]
  Claim --> Heartbeat["startHeartbeat()\nticks at LeaseDuration/2"]
  Claim --> Execute["Runtime.Execute()\n→ GenerationCheck\n→ Registry.Definition\n→ Handler.Handle"]
  Execute --> Ack["WorkSink.Ack()"]
  Execute --> Fail["WorkSink.Fail()\n(retry or dead-letter)"]
  Service --> SPR["SharedProjectionRunner.Run()\ngoroutine"]
  Service --> CCPR["CodeCallProjectionRunner.Run()\ngoroutine"]
  Service --> RDPR["RepoDependencyProjectionRunner.Run()\ngoroutine"]
  Service --> Repair["repair.Repairer.Run()\ngoroutine"]
  Service --> Orphans["GraphOrphanSweepRunner.Run()\ngoroutine"]
  Service --> Liveness["GenerationLivenessRunner.Run()\ngoroutine"]
  Service --> SearchVectors["SearchVectorBuildRunner.Run()\ngoroutine"]
  SPR --> ProcessPartition["ProcessPartitionOnce()\nper domain × partition"]
  ProcessPartition --> ReadinessGate["GraphProjectionReadinessLookup\n(domain-specific readiness gate)"]
  ReadinessGate --> EdgeWriter["EdgeWriter.ExecuteGroup()\nvia storage/cypher"]
```

## Package documentation map

This README carries the package overview, the exported surface, dependencies,
and the load-bearing invariants. The reducer accretes one domain per issue, so
the domain-by-domain detail lives in focused sibling docs to keep this file
under the repository's 500-line cap:

- [`contract/domain-catalog.md`](contract/domain-catalog.md) — the full `Domain` constant table
  and the workload signal confidence registry.
- [`maintenance/recovery-runners.md`](maintenance/recovery-runners.md) — generation liveness
  recovery, poison dead-letter liveness recovery, the graph orphan sweep, and
  cross-scope node ownership.
- [`cloud/projections.md`](cloud/projections.md) — GCP cloud resource and
  relationship materialization, the secrets/IAM trust-chain read model, and
  the S3/RDS/EC2/PagerDuty projections.
- [`cloud/drift/multi-cloud-runtime.md`](cloud/drift/multi-cloud-runtime.md) — GCP/Azure
  runtime drift provider partitioning and the read-side AWS aggregation.
- [`search/documents/projections.md`](search/documents/projections.md) —
  the live-workload `RUNS_IMAGE` edge projection and the curated
  `EshuSearchDocument` search read model.
- [`engine/queue-and-runners.md`](engine/queue-and-runners.md) — intent lifecycle, the
  queue claim/execute/ack loop, repo-dependency and graph-projection-phase
  concurrency, the 20s lease shutdown bound, and facts-first bootstrap order.
- [`engine/telemetry.md`](engine/telemetry.md) — the full span and metric contract.
- [`supplychain/gotchas-vulnerabilities.md`](supplychain/gotchas-vulnerabilities.md) —
  domain-shape, drift, SBOM, supply-chain-impact, suppression, and
  ecosystem-parity invariants.
- [`container/image/identity/notes.md`](container/image/identity/notes.md) — digest-first
  identity admission, logical-key retirement, rolling-upgrade cutover fencing,
  and the `EvidenceAsOf` stale-writer guard.
- [`workload/correlation/gotchas-queue-and-security.md`](workload/correlation/gotchas-queue-and-security.md) —
  service-catalog and observability correlation, Kubernetes correlation,
  queue/generation invariants, code-call edge rules, and the
  security-sensitive SecurityGroup/IAM graph projections.
- [`code/call/materialization/contract.md`](code/call/materialization/contract.md) — the
  `code_call_materialization` resolver contract.
- [`intents/shared/projection.md`](intents/shared/projection.md) — the shared projection
  runner's intent identity and partition config.

Per-issue performance, benchmark, and observability evidence that used to
accumulate in this README now lands in `docs/internal/evidence/` (see
[Related docs](#related-docs)); `scripts/verify-performance-evidence.sh`
accepts markers from that directory as well as from this file.

## Rationale EXPLAINS reconciliation

`DomainRationaleMaterialization` loads the admitted repository and
`content_entity` facts, extracts parser-emitted rationale comments, and emits
one refresh intent per repository plus one `EXPLAINS` intent per exact comment
identity. Edge payloads keep repo-relative target paths for partition identity;
full refreshes retract repo-wide, while delta refreshes use separately
repository-qualified changed and deleted paths. The unconditional Git follow-up
also runs zero-positive generations so stale rationale edges can retract. See
[`testdata/5998-rationale-relative-path.md`](testdata/5998-rationale-relative-path.md)
for the fixture, benchmark boundary, and completed live proof on the supported backend.

## Cross-repo call resolver coverage

`DomainCodeCallMaterialization` resolves a parser-emitted call to a callee entity
through the ordered dispatch in `code/call/resolution.go`. Beyond
the language-agnostic stages (same-file scope, import binding, repo-unique name),
some languages register a dedicated `before_repo_fallback` resolver
(`code/call/*_resolver.go`) that uses parser-emitted receiver-type or
import evidence to bind a confident cross-file/cross-repo edge before the broad
repo-unique-name guess.

A dedicated resolver requires the language's parser to emit the evidence the
resolver consumes: a receiver type (`inferred_obj_type`) and a `class_context` on
the declaration, or structured imports (`source` + `import_type`) that map a
dotted package path to a repository file. Languages whose parser emits only a
bare call `name` cannot be resolved past the shared repo-unique-name fallback
without parser work, so they are documented as such rather than given a resolver
that has nothing to bind.

| Language | Dedicated resolver | Resolution strategy |
| --- | --- | --- |
| go | yes | package-qualified import binding, method-return chain, same-dir, cross-repo export |
| typescript / tsx | yes | interface-implementer method type inference |
| javascript / jsx | yes | receiver-type method inference (shared receiver-method index) |
| swift | yes | receiver-type method inference (shared receiver-method index) |
| java | yes | imported-receiver binding + type inference (shared JVM resolver) |
| kotlin | yes | imported-receiver binding + type inference (shared JVM resolver, `import`/`alias`, `.kt`) |
| dart | yes | import-call binding |
| elixir | yes | alias-call binding |
| groovy | yes | language-specific binding |
| haskell | yes | qualified-import binding |
| perl | yes | imported-receiver path binding |
| python | yes | import-binding guard + repo fallback |
| rust | yes | trait-method binding |
| c | no | parser emits only bare call `name`/`full_name`; no receiver type. Resolves via shared repo-unique-name fallback only. |
| cpp | no | parser emits only bare call `name`/`full_name`; no `inferred_obj_type` on calls. Shared fallback only. |
| csharp | no | parser emits no `inferred_obj_type`; imports lack `source`/`import_type`. Shared fallback only. |
| scala | no | parser emits no `inferred_obj_type`; imports lack `source`/`import_type`. Shared fallback only. |

The four uncovered languages (c, cpp, csharp, scala) are a parser-capability gap,
not a reducer gap: closing them requires the parsers to emit receiver-type
inference and structured imports first. Until then their cross-repo calls fall
back to the shared repo-unique-name match, which only binds when the called name
is unique across the repository.

The swift/javascript/jsx resolvers and the shared receiver-method index add one
map insertion per indexed function during index construction and one O(1) map
lookup per receiver-typed call before the repo-fallback stage; the dispatch order
is otherwise unchanged.

The dedicated-resolver benchmark, the import-path-cache measurement, and
their observability notes moved to `docs/internal/evidence/`.
The coverage table above stays in this file:
`go/tools/internal/accuracygate/golden_gate_test.go`
(`TestAccuracyResolverMatrixMatchesPublishedDoc`) reads this file directly and
parses it, so it must resolve at this path.

## Exported surface

Core interfaces (moved to [`engine`](engine/README.md), [`registry`](registry/README.md), and `intents/`):

- `engine.WorkSource`, `engine.Executor`, `engine.WorkSink`, `engine.WorkHeartbeater`, `engine.BatchWorkSource`, `engine.BatchWorkSink` — `engine/service.go`
- `contract.Handler`, `contract.HandlerFunc` — `contract/` and `registry/registry.go`
- `readiness.PhasePublisher`, `readiness.PhaseRepairQueue` — `intents/readiness/`
- `repair.StateLookup` — `intents/phase/repair/runner.go`

Exported constants:

- `DefaultSharedProjectionLeaseOwnerPrefix` — root spelling of
  `worker.DefaultLeaseOwnerPrefix`, and `projection.DefaultLeaseOwnerPrefix`
  (`code/call/projection`), the code-call lane's equivalent named directly
  (value-flow lane retired the `DefaultCodeCallProjectionLeaseOwnerPrefix`
  root spelling) — the semantic fallback labels shared by zero-value runner
  configs and the production process-unique owner loader. Each label is defined
  once, in its runner's package, so the two paths cannot drift.
- `RepoRefreshIntentType` — `intents/shared/model/refresh.go:25`, with a root alias — the
  `intent_type` payload value a repo-wide refresh intent carries. Exported
  because the graph-write side reads it back rather than keeping its own copy:
  `storage/cypher`'s rationale retract selects whole-scope repositories by
  matching it, and a drifted copy there would match nothing, silently stop the
  whole-scope retract, and leave stale EXPLAINS edges with no error and no dead
  letter.
- `RepoWideRetractDomains()` — `intents/shared/model/refresh.go:195`, with a root
  forwarder — the sorted set of domains whose retract the per-repo refresh
  intent owns, read from the same map `model.DomainHasRepoWideRetract`
  uses. Exported for the same
  reason as the constant above: `storage/cypher` keeps its own table splitting
  these domains into the narrowed and un-narrowed halves of the whole-scope
  retract, and a domain fenced here but missing there gets a whole-repository
  DELETE bound to the batch-wide repository list with no test iterating
  over it. `TestWholeScopeRetractDomainsCoversFencedSet` compares the two sets.

Key construction functions:

- `engine.NewDefaultRuntime(registry.DefaultHandlers)` — `engine/runtime.go` — one-call wiring
  for the standard domain catalog.
- `registry.NewDefaultRegistry(registry.DefaultHandlers)` — `registry/defaults.go` — registry only.
- `engine.NewRuntime(registry.Registry)` — `engine/runtime.go` — bare runtime over a custom registry.
- `worker.LoadConfig(getenv)` — `intents/shared/worker/`.
- `model.Build(input)` — `intents/shared/model/` — stable SHA256 intent ID.
- `workload.BuildProjectionRows`, `workload.BuildProjectionRowsWithInfrastructurePlatforms` — `workload/projection.go`.

In-memory runtime types (`engine/runtime.go`):

- `engine.Runtime`, `contract.Result`, `engine.RunReport`, `engine.Stats`, and `engine.DomainStats`.

Domain and intent helpers:

- `ParseDomain(raw)` — `domain.go:24`.
- `IsRetryable(err)` — `intent.go:127`.
- `readiness.PhaseRepairsFromStates` — `intents/readiness/repair.go`.
- `ExtractOverlayEnvironments` — `projection.go:207` — the four directory-pattern
  regexes (`overlays/<env>/`, `env|environments/<env>/`, `inventory/<env>`,
  `group_vars/<env>`).
- `helmValuesFilenameEnvironment`, `namespaceEnvironment`,
  `collectNamespaceEnvironmentsFromFileData` — `environment_signals.go` —
  broaden `deploymentEnvironments` detection beyond
  `ExtractOverlayEnvironments`'s directory patterns: the Helm
  `values-<env>.yaml`/`values.<env>.yaml` filename convention, and the
  destination namespace ArgoCD Applications/ApplicationSets
  (`argocd_applications`/`argocd_applicationsets[].dest_namespace`) and
  Kustomize overlays (`kustomize_overlays[].namespace`) already parse but
  `extractOverlayEnvs` (`candidate_loader.go`) never read. Every candidate is
  alias-gated through `environment.IsKnownToken`/`environment.Canonical`
  (`internal/env/model`) so an unrecognized namespace or filename suffix
  never invents an environment.
- ArgoCD Application source evidence points from the control repository that
  contains the Application to the deployed repository in `repoURL`.
  Workload-instance materialization reverses that edge when selecting the
  deployed repository, while ApplicationSet deploy-source evidence keeps its
  existing reverse-normalized direction. ApplicationSet template-source
  evidence (`ARGOCD_APPLICATIONSET_TEMPLATE_SOURCE`, the template source is
  the generator's own config repository) also runs control repository to
  deployed repository and is reversed the same way, with provenance
  `argocd_applicationset_template_source`. The committed production/stage
  fixture test proves both canonical environment instances and their
  `INSTANCE_OF` and `DEPLOYMENT_SOURCE` graph writes. This direction correction
  adds no query or loop, and existing workload materialization logs and stats
  remain the operator-facing diagnostic surface.
- `InferWorkloadKind`, `InferWorkloadClassification` (`projection.go`); a repo with 2+ non-library Helm charts and no runtime signal is `utility`.

## Dependencies

- `internal/storage/cypher` — all canonical graph writes; no direct driver calls.
- `internal/relationships` — evidence kinds consumed by cross-repo resolution
  and provisioning evidence classification (`projection.go:544`).
- `internal/telemetry` — spans, metrics, log attributes.
- `internal/truth` — `truth.Contract`, `truth.Layer` for domain registration.
- `internal/storage/postgres` — Postgres-backed implementations of all
  queue and store interfaces; wired in `cmd/reducer`, not here.

## Telemetry

Spans emitted:

- `SpanReducerRun` — wraps each `executeWithTelemetry` call
  (`engine/service.go`).
- `SpanCanonicalWrite` — wraps each `processPartitionWithTelemetry`
  call in `SharedProjectionRunner` (`intents/shared/worker/runner.go`).

Metrics are prefixed `eshu_dp_` and span every domain: per-intent duration and
status (`reducer_run_duration_seconds`, `reducer_executions_total`), queue
wait and claim timing (`reducer_queue_wait_duration_seconds`,
`queue_claim_duration_seconds`), shared-projection cycle and phase duration
(`shared_projection_cycles_total`, `shared_projection_step_duration_seconds`),
and one bounded-outcome decision counter per correlation/materialization
domain (package source, package-consumption edges, service catalog,
observability coverage, incident routing, Kubernetes correlation, EC2/
Kubernetes node materialization, AWS/multi-cloud runtime drift).

Log phase attributes: `telemetry.PhaseReduction` (main loop),
`telemetry.PhaseShared` (shared projection and repair runner).

See [`engine/telemetry.md`](engine/telemetry.md) for the full per-metric contract,
including which domains are fact-only versus graph-gated and the dimension
values each counter carries.

## Gotchas / invariants

- **This package's tests read shell files outside `go/`** —
  `ifa_family_registry_test.go` resolves
  `scripts/lib/ifa_family_registry/rows/` through `runtime.Caller` and parses
  the committed shell rows, binding each family's declared `blocker_kind` and
  `wait_key` to the real handler's write shape. Renaming or moving that
  directory breaks `go test ./internal/reducer` with an error that names a Go
  package, in a repo where the shell side is owned by a different lane. The
  registry is `scripts/lib/ifa_family_registry.sh`; its schema comment is the
  contract those tests check against.
- **The Ifá contract-layer CI gate runs this WHOLE package** —
  `.github/workflows/static-contract-gates.yml`'s `Verify Ifa contract-layer
  gate` runs `go test ./internal/reducer -count=1` with no `-run` filter (a
  hand-maintained test-name regex went stale twice and silently stopped
  selecting tests that had landed). Any test anywhere in `internal/reducer` can
  now turn that gate red, which is a wider blast radius than the file list in
  its trigger block suggests.
- **All reducer domains must be cross-source, cross-scope, and truth-emitting**
  — enforced by `OwnershipShape.Validate`; domains either write canonical graph
  truth, publish durable reducer facts, or emit bounded counters.
- **Projection must be idempotent** — queue retries, duplicate claims, and
  re-projection across generations must converge on the same graph truth; transient claim conflicts (`failure.ErrWorkClaimConflict`) log `reducer_claim_conflict`, wait one poll interval, and keep all claim loops alive.
- **`workload_materialization` owns its stale `DEFINES` retract** — the
  projector no longer deletes the Repository node on re-projection, so
  `Handle` removes (through `workload/retract`) this domain's `DEFINES` and
  repository-side `EXPOSES_ENDPOINT` edges whose target is no longer current, after
  `Materialize` commits and on the zero-candidate path, for repositories whose
  repository fact is not `delta_generation` (a delta reads partial facts).
  It reads current targets first and sends no DELETE in steady state; deleted
  edges count on `eshu_dp_workload_repository_edge_retractions_total`. The
  keep-list is the scope generation's admitted set
  (`WorkloadProjectionInputs.ScopeCandidates`, from
  `LoadWorkloadProjectionScopeInputs`), never the intent's entity-filtered
  candidates, so an intent keyed to another repository cannot delete a
  sibling intent's edges. An input loader without
  `ScopeWorkloadProjectionInputLoader` skips the retract and warns.
- **Generation supersession** — `Runtime.execute` calls `GenerationCheck`
  before dispatching to `Handler.Handle`; a superseded intent returns without
  projecting stale truth. One exception: a Crossplane SATISFIED_BY
  intent is keyed per scope and its handler materializes the scope's active
  snapshot, so when `ActiveGeneration` is wired the runtime rebinds it to
  the active generation and re-checks instead of dropping it; churn past
  the rebind budget returns the retryable `GenerationRebindExhaustedError`.
- **CI/CD generation, git-workflow-evidence and `deployment_mapping` invariants
  live in [`cicd/run/gotchas-deployment.md`](cicd/run/gotchas-deployment.md)**
  — split out for the 500-line Markdown cap (the restructure
  grew it past the cap again).
- **The corpus fence and the foreign resolved read share one snapshot** —
  workload projection inputs and deployable-unit correlation read foreign
  resolved relationships through `readCorpusFencedResolvedRelationships`. When
  the store implements `CorpusFencedResolvedRelationshipLoader` (the Postgres
  `RelationshipStore` does), the fence verdict comes from the read's own
  statement, so a foreign scope that retires and re-activates mid-pass cannot
  pair a passing verdict with a partial set. Other stores keep the
  pre-read fence plus post-read recheck, which has that window.
- **A deployable-unit success records what it read** — with a
  `FingerprintedCorpusFencedResolvedRelationshipLoader`, the fused read also
  returns the input fingerprint its statement computed, and the handler hands
  that value (never a recompute) to `ReopenFingerprintRecorder` after every
  graph write, fenced on the exact claim. A rejected write fails the run. The
  deferred-maintenance reopen leaves the item succeeded while the fingerprint
  still matches; a missing row always re-opens. A logic change is therefore
  not re-applied to unchanged items unless it bumps
  `contract.DeployableUnitCorrelationLogicVersion`; the handler's doc comment
  lists the code path that rule covers. The fingerprint is recorded only
  after `EdgeVerifier` reads every admitted edge back: a write whose endpoint
  `Repository` was not yet committed binds nothing yet reports success, so an
  absent edge fails the run (non-counting while an endpoint is absent,
  counting `deployable_unit_edge_write_unverified` when both exist).
- **The own gate is bounded by its producer** — when the own relationship
  generation is inactive, `repo.EvaluateOwnGate` (`workload/cross/repo`) reads the newest
  `deployment_mapping` row of the same scope generation
  (`ResolutionProducerLookup`) and its `relationship_generations` status. A
  live, superseded, or succeeded producer, a scope that moved on, or a
  relationship generation that exists but is not active (re-resolution, for
  example after a refinalize) keeps the non-counting deferral without a time
  bound, now naming the producer. A dead-lettered producer returns the
  counting `*_producer_dead_lettered` class, so the retry budget dead-letters
  the consumer. Only when neither the producer row nor the generation row
  exists does it defer for `scope.ProducerReadinessMaxWait` (`engine/cross/scope`), then count in
  `*_producer_missing`. When the producer later activates the generation, the
  activation transaction reopens those dead letters (storage/postgres
  `RelationshipStore`); one still dead-lettered while the generation is active
  is replayed by `failure_class` (3 AM runbook).
- **Non-counting failures record `deferred`** — `Service.IsDeferredFailureClass`
  (wired to `postgres.IsNonCountingReducerRetryFailureClass`) turns a
  retryable failure in a non-counting class into
  `eshu_dp_reducer_executions_total{status="deferred"}` and a WARN
  `reducer execution deferred` log; every other failure stays `failed`/ERROR.
  A shutdown abandonment on a bound domain reports non-counting `reducer_handler_abandoned_at_shutdown_bounded`:
  the service logs `deferred`/WARN, while the queue-side cap of 20 flips stored rows, `ReducerRetrySurge`, and dead letters to counting.
  A retryable error that implements `ExpectedWait() bool` (`reducercontract.IsExpectedWait`,
  e.g. `security_alert_reconciliation_waiting_for_impact`) also records `deferred`/WARN,
  but only while `intent.AttemptCount < Service.RetryMaxAttempts` (wired from
  `ESHU_REDUCER_MAX_ATTEMPTS`). The queue still counts that attempt, and an attempt at the
  budget, which dead-letters, stays `failed`/ERROR. The security alert handler stops
  waiting at attempt 3 on its own and writes, so that attempt succeeds. At the default budget
  of 3 the wait never fails; it fails only when the budget is 1 or 2.
- **Phase publications and graph writes are not atomic** — if a graph write
  commits but the phase publication fails, `readiness.PhaseRepairQueue`
  (`intents/readiness`) captures the retry.
- **Container image identity is digest-first and active-set authoritative** —
  only explicit digests or single-tag-to-digest matches enter a complete,
  immutable digest-v3 support set. Publication atomically moves the scope's
  `active_set_id` after checking the exact claim and activation epoch.
  Reclassification selects a replacement set, demotion selects an explicit
  empty set, and completeness warnings carry only affected prior supports; see
  `container/image/identity/notes.md`.
- **SecurityGroup/IAM graph projections are conservative and security-sensitive**
  — `CAN_ESCALATE_TO` and `CAN_PERFORM` edges are written only for exact,
  unambiguous, non-conditioned grants; see
  `workload/correlation/gotchas-queue-and-security.md`.

See [`supplychain/gotchas-vulnerabilities.md`](supplychain/gotchas-vulnerabilities.md)
for the full domain-shape, drift, container-image, SBOM, supply-chain-impact,
suppression, and ecosystem-parity invariants, and
[`workload/correlation/gotchas-queue-and-security.md`](workload/correlation/gotchas-queue-and-security.md)
for service-catalog/observability correlation, Kubernetes correlation,
queue/generation invariants, code-call edge rules, and the security-sensitive
SecurityGroup/IAM graph projections.

## Where a new helper goes

A generic helper — a payload accessor, a string normalizer, a scope or identity
derivation — belongs in `facts/payload`, not in this directory. "Generic" means it
would still be meaningful with the family whose file it sits in deleted. Adding
one here is how this root regrew: `firstNonBlank`, `boolPayload` and
`ociRepositoryID` spent their lives inside the container-image registry code
while a dozen unrelated families called them, and a filename-based survey could
not see it.

A handler, writer, lookup or decision is the owning family's product and stays
with the family even when several families read it.

The exception is a symbol with real consumers on BOTH sides of a family
boundary. A family may never import this root, so a shape the root and a family
both need has to live below both: `aws/iam/policy` holds the IAM permission-statement
and grant vocabulary the `aws/iam/escalation` and `aws/iam/permissions` families share, and
`aws/endpoint/join` holds the CloudResource join index and node uid the AWS
relationship, security-group, `aws/iam/escalation` and `aws/iam/permissions` families all resolve
against. Neither is a dumping ground: a helper only one side uses
belongs on that side.

Decode-failure classification and per-fact quarantine belong in `facts/decode`.
The per-fact-kind `decode*` seams belong in `facts/schema`: they import the
per-domain `factschema` packages, which `facts/decode`'s import budget excludes.
An earlier rule sent each to "the family that owns that kind", but measured, most
have no single owner — the ci.run seams are called from both ci_cd_run
correlation and container-image identity, the codegraph seams from five families
(sql_relationship, codeimportrepo, code_call_materialization, service_catalog,
shell_exec). A seam is named for the fact kind it decodes, not for an owner.

Reading the facts for one scope generation, and classifying whether a failed
read should retry, belong in `facts/load`. Per-domain fact-kind filtering on top
of that read stays with the calling family. A batched fact write — the row
shape, the statement fragments, chunking, and last-write-wins deduplication by
fact ID — belongs in `facts/write`; a domain's own admission or classification
logic stays with the family even when it calls into `facts/write` to publish.

## Related docs

- `docs/public/architecture.md`
- `docs/public/deployment/service-runtimes.md`
- `docs/public/reference/telemetry/index.md`
- `docs/public/reference/local-testing.md`
- `go/cmd/reducer/README.md`
- `go/internal/projector/README.md` (upstream handoff)
- `go/internal/reducer/code/call/materialization/contract.md`
- `go/internal/reducer/intents/shared/projection.md`
- `go/internal/reducer/facts/payload/README.md`
- `go/internal/reducer/facts/decode/README.md`
- `go/internal/reducer/facts/load/README.md`
- `go/internal/reducer/facts/write/README.md`
- `go/internal/reducer/facts/schema/README.md`
- `go/internal/reducer/packages/source/README.md`
- `go/internal/reducer/aws/endpoint/join/README.md`
- `go/internal/reducer/aws/iam/policy/README.md`
- `go/internal/reducer/aws/iam/permissions/README.md`
- `go/internal/reducer/aws/iam/escalation/README.md`
- `go/internal/reducer/code/reachability/README.md`
- `go/internal/reducer/security/secret/access/README.md`
- `go/internal/reducer/cloud/tags/README.md`
- `docs/internal/evidence/` — per-issue performance, benchmark, and
  observability evidence records relocated from this README.
