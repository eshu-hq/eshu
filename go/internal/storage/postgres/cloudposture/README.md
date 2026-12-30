# Cloud vulnerability posture & account metadata Postgres stores

## Purpose

Persists and queries six indexed Postgres read models introduced by migration
`482_cloud_vulnerability_posture_read_models.sql`:

- `cloud_vulnerability_posture_current` — per-resource vulnerability scan
  coverage and severity/remediation counts
- `cloud_vulnerability_snapshots` — immutable daily (`snapshot_date DATE`)
  snapshots enabling scan-lapse-safe longitudinal diffs
- `cloud_vulnerability_findings` — current detailed CVE/vulnerability findings
- `cloud_trusted_advisor_checks_current` and
  `cloud_trusted_advisor_resources_current` — current Trusted Advisor checks
  and flagged resources
- `cloud_account_metadata_current` — indexed AWS Organizations account metadata
  with deterministic `PROD` / `NON-PROD` / `UNKNOWN` environment classification

## Ownership boundary

Owns transactional SQL persistence, deduplication, deterministic batch
ordering, generation-aware fencing, complete-generation
stale-row pruning, bounded reads, and account environment classification for
these six tables. Decoding fact payloads and invoking these stores belong to
reducer packages; HTTP/MCP response formatting belongs to query/API/MCP
packages.

## Exported surface

- `PostureStore`, `NewPostureStore`, `NewPostureReader` — transactional
  upsert/prune, bounded list reads (`Environment`, `EOLOnly`,
  `HasPublicExploit`, `FixAvailable`), `Count`, and `Rollup`
  (`platform|account_id|env|resource_type|exposure_tier|eol_status`) for
  `cloud_vulnerability_posture_current`
- `PostureStore.ReconcileExposure`, `ExposureResolver`, `ExposureResourceKey`,
  `ResourceExposure`, `ExposureReconcileResult` — the exposure
  projection into `exposure_tier` / `open_internet_ports` for one
  `(account_id, region)`
- `SnapshotStore`, `NewSnapshotStore`, `NewSnapshotReader` — immutable
  `ON CONFLICT DO NOTHING` daily snapshot inserts and bounded date/filter reads
  for `cloud_vulnerability_snapshots`
- `FindingStore`, `NewFindingStore`, `NewFindingReader` — transactional
  upsert/prune and bounded reads for `cloud_vulnerability_findings`
- `TrustedAdvisorStore`, `NewTrustedAdvisorStore`, `NewTrustedAdvisorReader` —
  transactional upsert/prune, bounded list reads, `CountChecks`
  (`status|source|account_id|aws_service|category`), and `CountResources` for
  `cloud_trusted_advisor_checks_current` and
  `cloud_trusted_advisor_resources_current`
- `AccountMetadataStore`, `NewAccountMetadataStore`, `NewAccountMetadataReader` —
  transactional upsert/prune and bounded reads for
  `cloud_account_metadata_current`
- `ClassifyAccountEnvironment`, `AccountEnvProd`, `AccountEnvNonProd`,
  `AccountEnvUnknown` — deterministic account environment classifier
- `WriteResult`, `PruneStatus*`, `PruneFenceSource*`, `ErrTransactionRequired`

See `doc.go` for the full godoc contract.

## Dependencies

Depends on `internal/storage/postgres/array` and `internal/storage/postgres/db`.
Must not import reducer, projector, or query packages.

## Telemetry

Emits no metrics directly; reducer callers record row-outcome metrics and
structured completion logs from `WriteResult`.

## Gotchas / invariants

- Uses `pg_advisory_xact_lock(hashtextextended('<table_key>|' || $1, 0))`
  (never `md5()`) so concurrent writers for one scope serialize without
  deadlock.
- Current-state upserts and complete-generation prunes enforce generation-aware fencing: within one generation the higher `fencing_token` wins, then `observed_at`; across generations the later `observed_at` wins, then `fencing_token`, then `generation_id` (bytewise),
  so late retries never regress newer state and a newer generation on its
  first lease outranks an older generation that retried.
- Cross-scope account-metadata reads (`GetByAccountID` and the `PostureStore`
  environment LATERAL join in `List`/`Count`/`Rollup`) rank winners by
  `observed_at DESC, fencing_token DESC, generation_id COLLATE "C" DESC,
  scope_id ASC`, because `fencing_token` resets per generation and is not
  comparable across scopes (#13563). These reads stay backed by
  `cloud_account_metadata_current_account_idx` on `(account_id, provider,
  scope_id)` equality, with a bounded sort over the rows for one account; no
  ordering index or migration was needed (live `EXPLAIN (ANALYZE, BUFFERS)`
  in `TestCloudPostureStoresLiveIndexPlans`).
- Only complete generations prune absent rows; partial generations stay
  additive.
- `FindingGenerationWrite.PruneSourceServices` limits a complete finding prune
  to rows of those source services: nil prunes the whole scope, and an empty
  non-nil slice prunes nothing. The store trims, lower-cases, sorts, and
  deduplicates the names and drops blank ones, without turning either form into
  the other. It trims and lower-cases each row's `source_service` the same way,
  because the prune compares them case-sensitively. The reducer uses it to keep the prune in step with graph
  retraction.
- `exposure_tier` and `open_internet_ports` are owned by
  `ReconcileExposure`, not the posture writer: the posture upsert seeds them on
  INSERT and never rewrites them `ON CONFLICT`, so a posture generation (which
  carries no exposure evidence) cannot clobber a projected tier.
  `ReconcileExposure` takes
  `pg_advisory_xact_lock(hashtextextended('cloud_vulnerability_posture_exposure|<account>|<region>', 0))`,
  calls its resolver (the graph read) inside that lock so concurrent
  reconciles land in read order, updates only changed rows (`IS DISTINCT
  FROM`) after `FOR UPDATE` in primary-key order, and never inserts, deletes,
  or touches fencing columns. `ReplaceScopeGeneration` takes the same
  exposure lock for every `(account_id, region)` of its incoming rows and of
  the scope's existing rows, sorted, right after its scope lock; without it the
  posture conflict-update/prune row-lock order and the reconcile's primary-key
  order deadlocked (`40P01`, reproduced 3/3 by
  `TestPostureExposureReconcileLiveNoDeadlockAgainstPostureWrites`).
  Unresolved keys project as `""` (unclassified),
  never a default private tier. Both statements use
  `cloud_vulnerability_posture_current_account_browse_idx`
  (`TestPostureExposureReconcileLiveIndexPlans`); no migration was needed.
- `cloud_vulnerability_snapshots` uses `ON CONFLICT DO NOTHING` so historical
  daily baselines are immutable once captured.
- All six tables reference `ingestion_scopes(scope_id) ON DELETE CASCADE`
  (retirement census phase 3).
- All query methods clamp `Limit` to `[1, MaxQueryLimit]` and emit a
  deterministic `ORDER BY` ending with primary-key columns.

## Related docs

- [Postgres migrations](../migrations/README.md)
