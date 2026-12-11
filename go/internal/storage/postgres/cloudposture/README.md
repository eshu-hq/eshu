# Cloud vulnerability posture & account metadata Postgres stores

## Purpose

Persists and queries six indexed Postgres read models introduced by migration
`482_cloud_vulnerability_posture_read_models.sql` (`#12454`, Refs `#12453`):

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
ordering, monotonic `(fencing_token, observed_at)` fencing, complete-generation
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
- Current-state upserts and complete-generation prunes enforce monotonic
  `(fencing_token, observed_at)` ordering so late retries never regress newer
  state.
- Only complete generations prune absent rows; partial generations stay
  additive.
- `cloud_vulnerability_snapshots` uses `ON CONFLICT DO NOTHING` so historical
  daily baselines are immutable once captured.
- All six tables reference `ingestion_scopes(scope_id) ON DELETE CASCADE`
  (retirement census phase 3).
- All query methods clamp `Limit` to `[1, MaxQueryLimit]` and emit a
  deterministic `ORDER BY` ending with primary-key columns.

## Related docs

- [Postgres migrations](../migrations/README.md)
