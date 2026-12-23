# bootstrap-data-plane

## Purpose

`eshu-bootstrap-data-plane` applies pending Postgres migrations and graph
schema DDL, then exits. It decouples schema migration from data population so the
API, MCP, ingester, and reducer come up against an empty-but-valid schema
while `bootstrap-index` or `ingester` populates data.

## Ownership boundary

This binary owns schema migration orchestration, including migration-owned data
transformations. Postgres table definitions live in
`internal/storage/postgres/`. Graph schema bootstrap lives in
`internal/graph/` and is applied through `graph.EnsureSchemaWithBackendStrict`
so any rejected DDL keeps the graph marker unset for the next retry.
The binary records each successful Postgres migration in
`eshu_schema_migrations` and writes the graph schema application marker after
successful graph DDL. The marker records the backend/fingerprint pair and any
explicitly compatible older writer fingerprints. Historical migrations may
backfill or update application tables; normal collection and indexing belong to
other runtimes. This binary does not stay resident.

## Entry points

- `main` and `run` in `go/cmd/bootstrap-data-plane/main.go`
- single-process binary; no subcommands
- `eshu-bootstrap-data-plane --version` and `eshu-bootstrap-data-plane -v` print
  the build-time version through `buildinfo.PrintVersionFlag` before opening
  Postgres or the graph backend
- `eshu-bootstrap-data-plane --postgres-migration-inventory` prints one JSON
  object and exits before telemetry setup, configuration validation, or store
  access. The flag must be used alone. It reads the SQL embedded in the binary,
  so it can inspect a release image without starting its schema Job.
- `eshu-bootstrap-data-plane --graph-schema-inventory` prints one JSON object
  and exits the same way: alone, before telemetry or store access, reading only
  the DDL and write-identity contract embedded in the binary. It prints both
  backends, so it never reads `ESHU_GRAPH_BACKEND`. It only reports values:
  it enforces nothing and never reads the marker. A deployment pin check can
  compare the deployed backend's fingerprint against the latest
  `graph_schema_applications` row; a mismatch fences writers until this binary
  runs with the pinned image. The marker read is
  `SELECT schema_fingerprint, compatible_fingerprints FROM
  graph_schema_applications WHERE backend = $1 ORDER BY applied_at DESC LIMIT 1`.

Any other command-line argument, including a misspelled inventory flag or a
combination of flags, exits with an error before normal bootstrap starts.

The inventory has `format_version: 1`, `default_variant: "full"`, and a
`migrations` array. Each row has the ledger `path`, a `variant` (`full` or
`deferred`), and `checksum_sha256`. Deferred rows also have
`full_checksum_sha256`, the checksum of the eventual full SQL. Rows are sorted
by path, with `full` immediately before `deferred` for a path that has both.
The array includes every full migration and only definitions that have a
deferred variant. A deferred variant may have the same SQL checksum as its full
variant; it remains a separate ledger variant. The output contains no SQL,
database state, or deployment configuration. Compare it with migration
receipts before running the Job; the inventory itself does not certify that a
database is ready or apply any schema.

The graph inventory has `format_version: 1` and a `backends` array with one row
per backend in fixed order (`neo4j`, then `nornicdb`). Each row has `backend`,
`fingerprint`, `statement_count`, and `compatible_fingerprints` (present even
when empty). Values come only from `graph.SchemaApplicationForBackend`, the
same source the writer fence compares against. Like the migration inventory it
certifies nothing about the live store.

## Configuration

Resolved through `runtime.OpenPostgres`, `runtime.OpenNeo4jDriver`, and
`runtime.LoadGraphBackend`:

- ESHU_POSTGRES_DSN
- ESHU_DEFER_CONTENT_SEARCH_INDEXES — defaults to false. When true, applies the
  Postgres schema without the two content substring trigram indexes so a
  guaranteed subsequent `bootstrap-index` run can build them after the cold
  content load. It never drops existing indexes and must not be enabled for a
  deployment topology that omits bootstrap-index finalization.
- ESHU_GRAPH_BACKEND — `neo4j` or `nornicdb`
- ESHU_GRAPH_SCHEMA_STATEMENT_TIMEOUT — per graph DDL statement timeout,
  default `2m`
- ESHU_GRAPH_SCHEMA_ADOPT_EXISTING — controls existing-schema adoption when the
  Postgres graph schema marker is missing. Unset defaults to opportunistic
  adoption for NornicDB and disabled adoption for Neo4j. Truthy values require
  inspection support for either backend. False values disable adoption. Adoption
  inspects `SHOW CONSTRAINTS` and `SHOW INDEXES`; if every current schema object
  already exists and no object the schema drops (the `DROP CONSTRAINT`
  statements, #7095 on Neo4j and #7097 on NornicDB) is still present, it marks the backend/fingerprint as
  applied and skips the DDL pass. A still-present retired object makes
  adoption incomplete so the DDL pass runs the drop. If only some NornicDB
  objects are missing, the DDL pass forwards only those missing objects and
  skips every inspected existing constraint/index before it reaches NornicDB. The inspection uses the
  ESHU_GRAPH_SCHEMA_STATEMENT_TIMEOUT budget; only the inspection does. On
  Neo4j the infra search key gate and the adoption marker write run after it,
  outside that deadline.
- ESHU_GRAPH_SCHEMA_ADOPT_ONLY — opt-in, fail-closed adoption for a schema
  Job that must not issue graph DDL. When true, a missing or incompatible
  marker requires a complete inspected graph catalog. A missing inspector,
  inspection error or timeout, missing object, or still-present retired object
  fails startup before graph DDL or a new graph marker. It accepts an unset or
  true `ESHU_GRAPH_SCHEMA_ADOPT_EXISTING`, but rejects false or invalid values
  and a true `ESHU_GRAPH_SCHEMA_FORCE_REAPPLY` before opening either store.
  Its boolean values use Go's `strconv.ParseBool` spellings (`1`, `t`, `T`,
  `TRUE`, `true`, `True`, `0`, `f`, `F`, `FALSE`, `false`, `False`) after trimming
  surrounding whitespace. An unset value is false; whitespace alone, `yes`,
  `on`, and mixed-case `TrUe` are invalid and fail before either store opens.
  An exact or compatible marker still takes the skip path after flag validation.
  The flag does not stop Postgres migrations, which run before graph inspection.
  Catalog inspection compares object names; it does not prove definitions or
  index ONLINE state. Verify those separately before an operator rollout.
- NEO4J_URI, NEO4J_USERNAME, NEO4J_PASSWORD
- DEFAULT_DATABASE

Invalid ESHU_GRAPH_BACKEND values fail with `unsupported graph backend for
schema`. Invalid or non-positive ESHU_GRAPH_SCHEMA_STATEMENT_TIMEOUT values fail
before any DDL runs. When existing-schema adoption runs, schema inspection
errors fail closed instead of falling back to live DDL.

## Infra search key (#7245)

On Neo4j only, after the schema marker check and before the graph DDL,
`checkInfraSearchKeyReadiness` counts infra search keys longer than
`graph.InfraSearchKeyMaxChars` (8,000 code points). Any such key would be a
FULLTEXT term over Lucene's limit and fail `infra_search_key_ft`, so a
non-zero count stops the run before any DDL and before the marker. After the
DDL and before the marker, `backfillInfraSearchKeys` runs `search.Backfill`
over every infra label in batched transactions, waits with `db.awaitIndex`,
and reads the index state and population. The state read decides: `ONLINE`
passes even if the wait itself errored (it timed out while population
finished, or its session dropped); that error is logged as `await_error`.
Anything else (a failed label, a failed state read, a `FAILED` index, an
index still populating) returns an error and leaves the marker unset; the next run retries, and the backfill resumes after
the nodes already keyed. Schema adoption (`ESHU_GRAPH_SCHEMA_ADOPT_EXISTING`)
runs the same probe, backfill, and `ONLINE` check before it writes the
adoption marker, so adopting an existing `infra_search_key_ft` by name never
trusts a `FAILED` index or a backfill that never ran. Each gate statement is
bounded by `ESHU_GRAPH_SCHEMA_STATEMENT_TIMEOUT` on its own: the probe, each
label's backfill, the `db.awaitIndex` wait (90% of that timeout), and the
state read. The gate as a whole has no single deadline, so a large graph is
not cut off by the adoption inspection's budget. A probe, backfill, or state
read that times out fails the run with an error naming its stage and the
variable to raise; a wait that times out fails it only when the state read
does not show `ONLINE`.
NornicDB runs none of this. Recovery:
the runbook in `go/internal/graph/README.md`.

## Module import_key migration (#8168)

On Neo4j only, after the infra search key backfill and before the marker,
`migrateModuleImportKeys` keys the canonical import-graph Module nodes an
earlier release wrote. Those writers MERGEd Module on (name, lang) with no
uniqueness constraint, so a populated graph can hold duplicate nodes per
module, none of which carry `import_key`. The graph DDL has already created
the `module_import_key` constraint (no node carries the property yet, so it
cannot fail). Then three plain-Cypher statements run, each bounded by
`ESHU_GRAPH_SCHEMA_STATEMENT_TIMEOUT` and committing in batches with
`CALL { } IN TRANSACTIONS`:

1. Collapse and key. One row per `(name, coalesce(lang, ''))` that still has
   an unkeyed canonical node (`uid IS NULL`). The group keeps one node (an
   already-keyed node first, else the lowest `elementId`), keys it, moves the
   other nodes' incoming IMPORTS edges onto it (an edge the keeper already has
   from that file keeps its own properties), and deletes the others. Keying
   and collapsing in one per-group step means the constraint never rejects
   the key, and a node a writer created after an interrupted run is folded in.
2. Re-point. Every IMPORTS edge on a uid-bearing (semantic) Module, left by the
   old (name, lang) MERGE adopting it, moves onto the canonical node for that
   name and language, created if missing. The semantic node and its CONTAINS
   edges are not touched.
3. Verify. Any unkeyed canonical node or remaining IMPORTS edge on a semantic
   Module fails the run and leaves the marker unset.

Every step skips what is already migrated, so a rerun resumes and a clean
rerun writes nothing. Step 1 also sets the keeper's `lang` to the group's
language, so a legacy node written with no `lang` ends with `lang = ''`, the
value the writer gives a new node for that key. Schema adoption runs the same
migration before its marker (`neo4jAdoptionGate`).

**Precondition: stop the previous release's writers first.** Nothing fences
them while the migration runs. The Helm schema Job is a pre-upgrade hook, so
the outgoing ingester, projector, and resolution engine pods keep writing
(name, lang) Module nodes until an operator scales them down, and an active
`eshu-bootstrap-index` keeps writing until it finishes. The fingerprint
refuses an old writer only after the marker is written: at its startup, or at
the write path's next recheck (`graphschemacompat.DefaultWriteFenceInterval`,
30 s). While one still runs, the verify step fails on every rerun. That is
safe: the marker stays unset and nothing is lost. The ERROR log
`bootstrap.graph.module_import_key.incomplete` and the returned error carry
both counts, the instruction to stop those writers, and the procedure in
[Deployment Contract](../../../docs/public/deployment/service-runtimes-bootstrap.md#deployment-contract).
Stop or scale them to zero, then rerun bootstrap.

A writer on the new fingerprint starts only after the marker is written, so
it never meets an unkeyed canonical node. `eshu-bootstrap-index` applies the
schema itself when the marker is missing; on Neo4j it runs the same verify
statement first and refuses to write the marker over unmigrated Modules,
naming this binary. Lock scope is one batch. Rollback: `DROP CONSTRAINT
module_import_key IF EXISTS` plus the previous release; `import_key` stays on
the nodes and is harmless to it. The collapse is destructive (duplicate
canonical nodes are deleted after their edges move) and was approved for
canonical duplicates only. NornicDB is not supported for deployment and gets
no populated-store migration; a fresh NornicDB graph needs none.

## Repository normalized_remote_url backfill

On Neo4j only, after the Module import_key migration and before the marker
(and in `neo4jAdoptionGate` on the adoption path),
`backfillRepositoryNormalizedRemoteURLs` fills
`Repository.normalized_remote_url` on nodes a pre-#12263 projector wrote. The
AlertRule to Repository `DOCUMENTED_IN` bridge and the `DOCUMENTS_REPO` URL
bridge match on that property, and only the canonical Repository upsert writes
it, so a Repository that never re-projects would never match, and the first
complete observability generation's stale sweep would delete its edges for
good.

The value comes from `repositoryidentity.NormalizeRemoteURL`, the call the
canonical writer makes. A remote that normalizes to `""` (whitespace only, a
bare `/`) or is not a string is left null and counted as
`skipped_unnormalizable`, as the writer leaves it. The read pages by
`WHERE r.id > $after ... ORDER BY r.id LIMIT 500`, which the `repository_id`
uniqueness constraint's index serves, and returns only nodes with a non-empty
`remote_url` and a null `normalized_remote_url`. Expected cardinality is one
node per indexed repository: thousands to tens of thousands, so a handful to
a few dozen pages. Each page's write is a compare-and-set:

```cypher
UNWIND $rows AS row
MATCH (r:Repository {id: row.id})
WHERE r.normalized_remote_url IS NULL AND r.remote_url = row.remote_url
SET r.normalized_remote_url = row.normalized_remote_url
```

The rows go through `graph.GuardIndexKeyWrites` first, as every production
writer's do through `InstrumentedExecutor`: a normalized value over
`graph.MaxIndexKeyBytes` would make Neo4j reject the page on every rerun, so
that row is left null and counted as `skipped_oversized`. A projector that
wrote the node after the read wins, and the row counts as `cas_skipped`. There is no `evidence_source` filter. Every read and write is its
own auto-commit statement bounded by `ESHU_GRAPH_SCHEMA_STATEMENT_TIMEOUT`.
Any error returns, leaves the marker unset, and the next run resumes, because
committed pages no longer match the read.

Upgrade note: bootstrap-data-plane backfills `Repository.normalized_remote_url`
after the graph DDL and before the schema marker. Run it to completion before
rolling reducers. A reducer that runs a complete observability generation
before the backfill deletes AlertRule to Repository `DOCUMENTED_IN` edges; they
return on the first observability generation after the backfill. A Repository
written by a pre-#12263 projector during rollout has no `normalized_remote_url`
until a #12263 projector projects it or bootstrap-data-plane runs again with
`ESHU_GRAPH_SCHEMA_FORCE_REAPPLY=true`. A run that finds the current marker
skips the graph phase, and the backfill with it.

Performance characteristics: the backfill adds one id-ordered
read per 500 candidate Repository nodes plus one compare-and-set write per
non-empty page, only on a run that applies the graph schema. The read is
seeked by the `repository_id` constraint and stops after the first short page.
A rerun after completion reads only the null, non-empty, unnormalizable
remotes and writes nothing.

Observability signals: one structured log,
`bootstrap.graph.repository_normalized_remote_url.backfilled`, carries
`scanned`, `set`, `skipped_unnormalizable`, `skipped_oversized`,
`cas_skipped`, `pages`, `page_size`, and `duration_seconds`. A failed read or write returns an error
naming the stage, logged as `runtime.startup.failed`. There is no span,
because this binary registers no trace provider (see Telemetry).

## Collector instance projection backfill

Right after the Postgres schema applies (and before any graph work),
`run` calls `postgres.BackfillCollectorInstanceProjections` over the bootstrap
connection, wired by `productionRunOptions` in
`collector_instance_projection_backfill.go`. It runs the same
`RepairCollectorInstanceProjections` sweep the coordinator runs, so the typed
`extension_hosted` and scan-interval projection is still derived in Go. The
difference is the role: the migration 254 fence drops every write to a
public-advisory-owned `collector_instances` row unless `CURRENT_USER` owns
`scanner_advisory_owned_instances`, and the bootstrap role does. It projects the
two legacy classes no contracted coordinator can: an enabled owned instance whose
policy is no longer declared, and a disabled owned instance that a
hosted-sensitive terminal-failure acknowledgement names (which the satellite
acknowledgements read refuses).

The run logs `bootstrap.collector_instance_projection.backfilled` with
`repaired_rows`, `raced_rows`, `suppressed_rows`, `not_current_rows` and
`acked_disabled_not_current_rows`. It fails closed: when a row is still
suppressed the role did not own the fence table, so the run logs
`bootstrap.collector_instance_projection.suppressed` at ERROR and returns
`postgres.ErrCollectorInstanceProjectionBackfillSuppressed` (exit non-zero)
rather than leaving an invisible backlog. Re-running is idempotent: with every
row current it reads one page and writes nothing. It adds no migration,
`SECURITY DEFINER` function, or operator command, and the coordinator still counts
owned rows `suppressed`, never `raced`. See
`go/internal/storage/postgres/terminal-failure-acknowledgement.md`.

## Telemetry

Uses the shared telemetry bootstrap and the structured logger scoped to
`bootstrap`/component `bootstrap-data-plane`. No OTEL metric or trace providers
are registered. Lifecycle events use `telemetry.EventAttr`:
`runtime.startup.failed`, `bootstrap.schema.started`,
`bootstrap.postgres.applied`, `bootstrap.collector_instance_projection.backfilled`,
`bootstrap.collector_instance_projection.suppressed` (ERROR), `bootstrap.graph.applied`, and
`bootstrap.graph.skipped` (with `graph_backend`, `schema_fingerprint`, and
`statement_count` when graph DDL is skipped). Existing-schema adoption emits
`bootstrap.graph.adoption_incomplete` when objects are missing or retired
objects are still present (`retired_schema_objects_present`,
`first_retired_schema_objects_present`) and
`bootstrap.graph.adopted` when the backend schema is complete enough to mark.
On Neo4j the infra search key step emits
`bootstrap.graph.infra_search_key.readiness` (`oversized_keys`, `max_chars`),
`bootstrap.graph.infra_search_key.oversized` (ERROR, with `runbook`) when the
probe refuses, `bootstrap.graph.infra_search_key.label_backfilled` per label
(`label`, `nodes_keyed`, `overflow_count`, `batch_size`, `duration_seconds`),
`bootstrap.graph.infra_search_key.backfilled` once, and
`bootstrap.graph.infra_search_key.index_state` (`state`,
`population_percent`, and `await_error` when the wait errored), plus `bootstrap.graph.infra_search_key.index_failed`
(ERROR) for a `FAILED` index. The Module migration emits
`bootstrap.graph.module_import_key.migrated` (`keyed_groups`,
`imports_on_duplicates`, `deleted_duplicates`, `repointed_imports`,
`unkeyed_remaining`, `adopted_imports_remaining`, `duration_seconds`), or
`bootstrap.graph.module_import_key.incomplete` (ERROR, the same fields plus
`runbook`) when the verify refuses the marker. `imports_on_duplicates` counts
the IMPORTS edges found on the deleted duplicates; each was moved to the
keeper or folded into the keeper's own edge from that file, so it is not a
count of edges created. The Repository backfill emits
`bootstrap.graph.repository_normalized_remote_url.backfilled` (`scanned`,
`set`, `skipped_unnormalizable`, `skipped_oversized`, `cas_skipped`, `pages`,
`page_size`, `duration_seconds`).
With adoption-only enabled, an incomplete catalog also returns a bounded
refusal error; `runtime.startup.failed` records that error at the top level.
Postgres bootstrap uses this runtime's structured logger for each started and
recorded migration with path, variant, recovery flag, position, duration, and
`event_name`, then `postgres schema migrations complete` with applied, skipped,
total, and duration fields. Graph DDL also emits one
structured `graph schema statement applying` and one terminal
`graph schema statement applied` or `graph schema statement failed` log per
statement, including backend, phase, statement index, statement total, duration,
failure class, and a bounded schema statement summary.

## Gotchas / invariants

- completed Postgres migrations are skipped by path, variant, and SQL checksum
  unless a named concurrent index is invalid and needs drop-and-rebuild recovery;
  receipts belong to the connection's current schema, not another schema in
  its search path;
  a changed checksum fails before any pending DDL runs. The first run against an
  existing database without a ledger executes and records every migration, so
  schedule that one replay with quiesced application traffic and a recoverable
  database copy. Do not infer Postgres migration completion from the graph
  schema marker. A failure may leave completed migration receipts; preserve
  them for the next retry.
- after a successful graph schema apply, the binary marks the backend and schema
  fingerprint in Postgres. A later run with the same fingerprint skips graph
  DDL instead of asking NornicDB to re-check every constraint/index against a
  populated graph. Graph-writing runtimes read the latest marker before opening
  writer adapters and refuse when their compiled fingerprint is neither exact
  nor listed in `compatible_fingerprints`.
- rolling upgrades are exact-match by default. An additive schema change may
  populate `compatible_fingerprints` with older writer fingerprints that remain
  safe. A destructive schema change leaves that list empty so stale writers
  stop at startup instead of failing during graph writes.
- existing-schema adoption is automatic for NornicDB when the Postgres marker is
  missing. It is for deployments that already have the complete graph schema but
  lack the Postgres fingerprint marker, such as upgrades from older chart/image
  combinations. It compares the expected schema object names to
  `SHOW CONSTRAINTS` and `SHOW INDEXES` before writing the marker. Set
  `ESHU_GRAPH_SCHEMA_ADOPT_EXISTING=false` only when an operator intentionally
  wants to force the full live DDL pass. An incomplete default inspection
  applies only missing objects; it does not reissue existing NornicDB indexes
  whose populated-index backfill is not idempotent in the pinned backend.
- version probes are pre-startup checks; keep `buildinfo.PrintVersionFlag` at
  the top of `main` so deployment diagnostics do not run DDL
- each graph DDL statement runs under `ESHU_GRAPH_SCHEMA_STATEMENT_TIMEOUT`
  (default `2m`); context deadline or cancellation fails fast instead of
  continuing through the rest of the schema list
- graph driver close uses a 10-second timeout; close errors are joined into
  the run result via `errors.Join`
- exits non-zero if either Postgres or graph DDL fails. Postgres migrations
  commit separately, and a later migration failure preserves earlier receipts.
  The graph marker is written only after every graph DDL statement succeeds.
- `neo4jSchemaExecutor` runs DDL in a write session against the configured
  database name; do not point it at a read replica

## Related docs

- [Service runtimes — Schema Bootstrap](../../../docs/public/deployment/service-runtimes.md#schema-bootstrap)
- [Docker Compose deployment](../../../docs/public/run-locally/docker-compose.md)
- [Helm deployment](../../../docs/public/deploy/kubernetes/index.md)
- [CLI reference](../../../docs/public/reference/cli-reference.md)
