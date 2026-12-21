# internal/storage/postgres/supply/readmodel

Postgres write store for the supply-chain current-state read models created
by migration `497_supply_chain_read_models.sql` (#12257):

- `sbom_components_current` — one row per SBOM component per document.
- `security_scanning_alerts_current` — Code Scanning alerts and
  metadata-only Secret Scanning alerts.
- `cicd_runs_current` — one row per CI run attempt.
- `cicd_deployments_current` — one row per provider deployment.

Reducer projectors decode the facts and call these writers. This package
does not import reducer, projector, or query packages.

## Exported Surface

- `Store` / `NewStore` — transaction-required writer.
- `Store.ReplaceSBOMComponents` — upserts components, applies tombstones,
  and prunes absent components of each fully replaced document.
- `Store.UpsertScanningAlerts` — upserts alerts, applies tombstones,
  deletes superseded alias rows (below), persists stamped coverage
  verdicts to `security_scanning_alert_coverage_current` (migration 534),
  and sweeps absent canonical rows only under a proven-complete
  `ScanningAlertCoverage` verdict (below).
- `Store.PurgeRetiredScopeScanningAlerts` — fenced retirement purge (#9071)
  that verifies `active_generation_id == generationID`, `status = 'active'`,
  and `freshness_hint = retirementHint` under `scopeTx` before deleting all
  rows for `scope_id` from `security_scanning_alerts_current` and
  `security_scanning_alert_coverage_current`.
- `Store.UpsertCICD` — upserts runs and deployments in one transaction and
  applies tombstones. It never prunes.
- `Fence`, `SBOMComponent`, `SBOMComponentDeletion`, `SBOMDocumentReplace`,
  `SBOMComponentWrite`, `ScanningAlert`, `ScanningAlertKey`,
  `ScanningAlertDeletion`, `ScanningAlertWrite`, `ScanningAlertCoverage`,
  `CICDRun`,
  `CICDRunDeletion`, `CICDDeployment`, `CICDDeploymentDeletion`,
  `CICDWrite` — typed write model.
- `TableResult`, `WriteResult` — per-table counts (`Upserted`,
  `StaleSkipped`, `Deleted`, `Pruned`, `Swept`, `LegacyRetained`) and
  `Superseded`.
- `AlertKindCodeScanning`, `AlertKindSecretScanning` — the only accepted
  `alert_kind` values.
- `Table*` constants — table names, used as `WriteResult.Tables` keys.
- `ErrTransactionRequired` — the database cannot open a transaction.

## Write Order

Each write method runs one transaction:

1. `pg_advisory_xact_lock(hashtextextended(<table> || '|' || scope_id, 0))`.
   `UpsertCICD` uses one `cicd_current` key for both CI/CD tables. One lock
   per transaction gives no lock-order cycle.
2. Read `ingestion_scopes.active_generation_id`. If another generation is
   active, the write is stale: it changes nothing and reports `Superseded`.
3. Batched `UNNEST` upsert (500 rows per statement), deduplicated by key
   (fencing winner kept) and sorted by key. `ON CONFLICT ... WHERE` keeps a
   stored row unless the new row's fence outranks or equals it under the
   generation-aware rule (#12769): when the stored `generation_id` equals the
   write's, a higher `fencing_token` wins, then a later `observed_at`; when
   it differs, a later `observed_at` wins, then a higher `fencing_token`,
   then the bytewise greater `generation_id` (`COLLATE "C"`), so two
   generations with the same `(observed_at, fencing_token)` never both win.
   The token is the work item's lease token and restarts at 1 every
   generation, so it cannot order two generations.
4. Tombstone deletes under the same fencing rule, batched at 500 keys per
   statement.
5. SBOM only: for each `SBOMDocumentReplace`, delete that document's stored
   components that the write does not list and that are strictly older than
   the document fence. A tombstoned `sbom.document` arrives as a replaced
   document with no listed components, so all its older components go.

## Invariants

- Validation (blank keys, zero `observed_at`, unknown `alert_kind`) fails
  before any SQL runs.
- A stale retry never regresses a newer row, and an identical replay
  converges to the same rows. A newer generation on its first lease
  replaces, deletes, and prunes rows an older retried generation wrote.
- The cross-generation order is antisymmetric: for two generations with the
  same `(observed_at, fencing_token)`, exactly one wins in either arrival
  order (the greater `generation_id`), in the SQL guard and in in-write
  dedup alike, so a row never flaps between them.
- `Fence.GenerationID` empty means the write's own generation.
- A document is pruned only when the caller lists it as fully replaced. The
  SBOM projector lists a document only when none of its component facts were
  quarantined.
- CI/CD rows are never pruned by absence (generations can be partial
  deltas). Scanning alerts are pruned by absence only under the #12785
  sweep: a `ScanningAlertCoverage` with `State` complete, no truncation or
  incomplete reasons, `WholeGeneration`, `QuarantineCount` zero, and a
  provider. The delete runs inside the scope lock after the
  active-generation gate and requires each row's fence to lose strictly to
  the verdict's fence under the generation-aware rule, with a different
  `generation_id` — never a bare generation mismatch. It matches one
  `(alert_kind, provider)` and only canonical `repository:` rows;
  never-canonicalized legacy rows are kept and counted as
  `LegacyRetained`. One alert generation can be split across reducer
  partitions, so a non-whole-generation verdict sweeps nothing.
- A `ScanningAlert` or `ScanningAlertDeletion` may carry
  `SupersededRepositoryID`, the raw provider `repository_id` the reducer
  canonicalized away (#12784). In the same transaction, before the
  upserts, the write deletes the alert's row under that alias primary key
  `(scope_id, alert_kind, provider, <alias>, alert_key)` when the alert's
  fence outranks or equals the stored one under the same generation-aware
  rule tombstones use, so a stale write never deletes a newer row. These
  deletions count as `Pruned`; a canonicalized tombstone also deletes its
  alias key, counted as `Deleted`. Alias rows are deduplicated by key,
  sorted, and batched by `upsertBatchSize`; a replay finds none and prunes
  0. The alias key is the full primary key, so the delete uses
  `security_scanning_alerts_current_pkey` and needs no migration.
- `security_scanning_alerts_current` holds metadata only. No column stores a
  raw secret value, a matched snippet, a SARIF message, or a free-text
  comment. The migration test and a hermetic spec test both guard this.
- Driver errors are wrapped with the failing step (`%w`).
- `scope_id` references `ingestion_scopes ON DELETE CASCADE`, so scope
  deletion removes the rows at phase 3; prior to row deletion,
  `PurgeRetiredScopeScanningAlerts` clears both scanning read-model tables
  immediately when a scope's active generation activates with
  `shard.RetirementFreshnessHint` (#9071), failing closed (`Superseded: true`)
  if a newer non-retirement generation has since activated.

## Verification

```bash
go -C go test -race -count=1 ./internal/storage/postgres/supply/readmodel
```

Live PostgreSQL proofs (behavior, replay idempotency, fencing, prune, and
EXPLAIN index plans):

```bash
ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DSN='postgres://...' \
ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DISPOSABLE=1 \
  go -C go test -race -count=1 -run Live ./internal/storage/postgres/supply/readmodel
```
