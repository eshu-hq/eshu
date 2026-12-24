# internal/storage/postgres/cicd

Postgres-backed CI/CD run watermark store, closing the #5429 cross-cycle
gap-detection watermark across process restarts and collector replicas.

## Purpose

`cicd` (package `cicdstore`) persists one durable watermark per
`(scope_id, repository)` target: the newest CI/CD run ID a claim cycle
observed, plus the generation and fencing token that wrote it. It owns the
`WatermarkKey`, `Watermark`, `WatermarkStore`, and `ErrStaleFence` domain types
after the in-tree `ci_cd_run` collector retired to `eshu-collector-cicd-run`
(#13257).

It moved out of the postgres root under #6693; the store, DDL constant, and
schema-SQL accessor kept their exact names.

## Ownership boundary

This package owns the `cicd_run_watermarks` table's DDL, the `WatermarkKey` /
`Watermark` / `WatermarkStore` / `ErrStaleFence` contract, and the
`CICDRunWatermarkStore` read/write surface. It does not own the embedded
bootstrap migration (`migrations/078_cicd_run_watermarks.sql`, owned by the
sibling `migrations` package). `TestCICDRunWatermarkSchemaMatchesBootstrapMigration`,
which proves this package's DDL constant matches the embedded migration,
stays in the postgres root because it asserts against root's
`BootstrapDefinitions` bootstrap registry -- the same placement
`TestBootstrapDefinitionsIncludeSemanticExtractionQueue` uses for the
`semantic` leaf.

## Exported surface

- `WatermarkKey`, `Watermark`, `WatermarkStore`, and `ErrStaleFence`.
- `CICDRunWatermarkStore` with `NewCICDRunWatermarkStore(database db.ExecQueryer)`.
- `Load(ctx, key)` returns the stored watermark for a key regardless of which
  generation wrote it.
- `Save(ctx, value)` upserts a watermark. Inside one generation, a fencing
  token strictly older than the stored row's is rejected with `ErrStaleFence`.
  Across generations, an older run ID is rejected the same way.
- `EnsureSchema(ctx)` applies the CI/CD run watermark DDL (an idempotent
  convenience; production bootstrap applies the DDL through the embedded
  migration instead).
- `CICDRunWatermarkSchemaSQL()` returns the DDL text.

Every store symbol keeps the exact name, method set, and semantics it had in the
root package. There are no aliases left behind in root and no forwarding
wrappers here.

## Dependencies

- `internal/storage/postgres/db` -- `db.ExecQueryer` for the store's database
  handle.
- `database/sql`, `context`, `errors`, `fmt`, `strconv`, `strings`, `time` --
  standard library.

Beyond `internal/storage/postgres/db`, it imports no Eshu package -- not even
the postgres root. A `cicd` import of root (or of any package that imports root)
would create an import cycle.

## Telemetry

`CICDRunWatermarkStore` emits no metrics or spans of its own. Callers observe
store errors and stale-fence refusals through their own collector or workflow
telemetry. A dedicated load/save/stale-fence event counter mirroring
`eshu_dp_aws_pagination_checkpoint_events_total` was scoped out of #5429;
wire one if per-store-operation telemetry becomes necessary.

## Gotchas / invariants

- Inside one generation, `Save` must keep the
  `fencing_token <= EXCLUDED.fencing_token` conflict guard, the same pattern
  `AWSPaginationCheckpointStore` in the postgres root uses. Across generations it
  must order by numeric `last_run_id`, because each generation's tokens restart
  at 1 (#10063).
- `Load` must NEVER gain a `generation_id`/`fencing_token` predicate: a later
  generation reads a prior generation's watermark to detect a cross-cycle gap,
  so scoping `Load` to one generation would make gap detection permanently
  blind.
- Keep `migrations/078_cicd_run_watermarks.sql` and
  `CICDRunWatermarkSchemaSQL()` in lockstep; the root-resident
  `TestCICDRunWatermarkSchemaMatchesBootstrapMigration` proves it.
- Never import the parent `postgres` package from here.
