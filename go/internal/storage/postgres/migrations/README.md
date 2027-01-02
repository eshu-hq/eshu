# internal/storage/postgres/migrations

The embedded Postgres bootstrap SQL files (`*.sql`) plus the Go leaf that
owns their `//go:embed` and ordering: `Definition`, `BootstrapDefinitions`,
and `Checksum`.

## Why this package exists

Before D2, root's `schema.go` carried `//go:embed migrations/*.sql`
even though the files it embeds live one directory away. That split the
migration content from the code that reads it. This leaf collapses the two:
the `.sql` files and the embed directive that reads them are one package, so
the directory is the single source of truth root already documented it as.

## The v1.0 layout (the v1.0 squash)

The pre-squash sequence (598 files at base commit `5a383a71e4`, preserved
under archive tag `archive/pre-v1-migrations-598`) was squashed into three
definitions plus one committed deferred-variant body:

- `001_baseline.sql` -- the full baseline: the final catalog of every
  pre-squash migration except the 37 PublicOnly files and the file renamed
  to `003`, as idempotent DDL (`IF NOT EXISTS` / `OR REPLACE` / guarded
  `DO` blocks) with unqualified object names, so it applies under any
  `search_path`, including isolated non-public schemas. Literal `public.`
  strings inside function bodies are intentional and preserved.
- `001_baseline.deferred.sql` -- the deferred variant of `001`, NOT a
  definition of its own: the same body minus the four content trigram GIN
  indexes, with `content_substring_index_state` seeded `not_built`.
  `DeferredBaselineSQL()` returns it; root's
  `BootstrapDefinitionsWithoutContentSearchIndexes` swaps it in.
- `002_baseline_public_only.sql` -- the PublicOnly authority baseline: the
  37 former `publicOnlyMigrationPaths` files verbatim (plus
  `ON CONFLICT DO NOTHING` on top-level seed inserts that lacked it), so
  apply-time environment-capturing statements (system identifier, role
  OIDs) still execute at apply time on the applying database and are never
  frozen generation literals. Marked PublicOnly in `embed.go`: skipped
  wholesale by isolated-schema bootstraps.
- `003_kubernetes_live_object_ownership_current.sql` -- the former `558`
  file, renamed byte-identically. Its DDL is idempotent, so it applies
  cleanly whether a database ledger shows the pre-squash `558` receipt,
  the new `003` receipt, or neither.
- `004_security_alert_reconciliations_current.sql` -- pure DDL creating the
  reducer-maintained `security_alert_reconciliations_current` scalar read
  model table and its targeted indexes for active security alert reconciliation
  queries.
- `005_dns_records_current_provider_keyset_idx.sql` -- bare single-statement
  `CREATE INDEX CONCURRENTLY IF NOT EXISTS` adding the provider-leading
  covering keyset index on `dns_records_current`.
- `006_security_alert_reconciliations_current_backfill.sql` -- idempotent
  one-time `INSERT ... ON CONFLICT DO NOTHING` backfill copying active
  `security_alert` reconciliation facts from `fact_records` into
  `security_alert_reconciliations_current` so upgraded multi-partition active
  generations keep every completed partition materialized.
- `007_harden_security_definer_search_path.sql` -- idempotent `DO` block
  that re-pins the twelve functions whose `001` `ALTER FUNCTION ... SET
  search_path FROM CURRENT` lost the pre-squash `set_config` pinning
  to `pg_catalog, <current_schema()>, pg_temp`, so a caller's temporary
  table can no longer shadow the tables the SECURITY DEFINER triggers write.
  Fails closed if `current_schema()` is NULL or a function is absent in
  `public`; warns and skips absent functions in isolated test schemas.
- `008_fact_records_active_fact_kind_idx_parent.sql` -- metadata-only v1
  `CREATE INDEX IF NOT EXISTS fact_records_active_fact_kind_idx ON ONLY
  fact_records (domain_family, fact_kind, scope_id, generation_id,
  observed_at, fact_id) WHERE is_tombstone = FALSE` (superseded by
  `018`–`028`). The parent stays invalid until 017 attaches every leaf.
- `009`..`016` -- one bare `CREATE INDEX CONCURRENTLY IF NOT EXISTS` per
  `domain_family` leaf (`fact_records_<family>_active_fact_kind_idx`, v1).
- `017_fact_records_active_fact_kind_idx_attach.sql` -- guarded
  `ALTER INDEX ... ATTACH PARTITION` for all eight v1 leaves.
- `018_fact_records_active_fact_kind_idx_drop_v1.sql` -- `current_schema()`-
  qualified guarded drop of the v1 `fact_records_active_fact_kind_idx` parent
  (cascading to attached v1 leaves) plus a guarded sweep of any detached v1
  leaf indexes left by an interrupted `009`–`016` bootstrap, dropping only
  objects whose `pg_get_indexdef` still leads with `(domain_family,`. Leading
  with the constant partition key `domain_family` gave every leaf
  `correlation = 1.0`, causing PostgreSQL 18 `btcostestimate` to price random
  `Index Scan` plans below narrower partial `Bitmap Index Scan` anchors (16x
  buffer regression on `vulnerability_suppression`). Because shipped
  migrations `008`–`017` stay immutable, a fresh bootstrap against
  pre-populated tables builds the v1 tree in `008`–`017`, drops it in `018`,
  and rebuilds v2 in `019`–`028` by design.
- `019_fact_records_active_fact_kind_idx_v2_parent.sql` -- metadata-only v2
  `CREATE INDEX IF NOT EXISTS fact_records_active_fact_kind_idx ON ONLY
  fact_records (fact_kind, scope_id, generation_id, observed_at, fact_id)
  WHERE is_tombstone = FALSE AND domain_family IN (...)`. Leading on
  `fact_kind` restores accurate correlation estimates and lets the 8-family
  fallback keep keyset order, while the closed 8-family `domain_family IN`
  partial predicate keeps legacy queries without a `domain_family` filter
  from picking this index under stale statistics.
- `020`..`027` -- one bare `CREATE INDEX CONCURRENTLY IF NOT EXISTS` per
  `domain_family` leaf (`fact_records_<family>_active_fact_kind_idx`, v2).
  Each file is a sole concurrent-index statement so bootstrap disables
  `lock_timeout` and the build does not block that leaf's writers. Note:
  between `018` and `028` no active-fact-kind index exists while leaves build.
- `028_fact_records_active_fact_kind_idx_v2_attach.sql` -- guarded
  `ALTER INDEX ... ATTACH PARTITION` for all eight v2 leaves, with
  `to_regclass(format('%I.%I', current_schema(), '<index_name>'))` catalog
  lookups, fail-closed `RAISE EXCEPTION` if the parent or any leaf index is
  missing, and a final `indisvalid` check on the partitioned parent. Serves
  `facts/reader`'s generic cross-scope reads.
  The 25 bespoke per-domain partial indexes on `fact_records` are scheduled
  for retirement once this generic index covers those reads.
- `029_relationship_reference_salt_gitfs_nonempty.sql` -- metadata-only
  `ADD COLUMN IF NOT EXISTS salt_gitfs_nonempty BOOLEAN NOT NULL DEFAULT FALSE`
  on `relationship_reference_candidate_keys`. No table rewrite and no
  `UPDATE`. There is a bounded merge window when `eshu-collector-git`
  rolls out `eshu-parser` v0.5.0 ahead of core admission: pre-029 rows
  default `FALSE` and self-heal on the next source repository generation
  commit, when the key writer sets the flag. Structured Salt extraction covers
  YAML-admitted Salt configs (`*.yaml` / `*.yml`); non-YAML
  `master.d/*.conf` and extensionless `master` files remain raw_text. No
  new `fact_records` payload JSONB index is added.
- `030_shared_projection_intents_projection_epoch.sql` -- catalog-only
  `ALTER TABLE shared_projection_intents ADD COLUMN IF NOT EXISTS projection_epoch INTEGER NOT NULL DEFAULT 0`
  tracking the graph-write projection epoch of completed intents so runners can
  auto-reproject existing acceptance units after Cypher/projection-only fixes
  without mutating upstream intent payloads.
- `031_shared_projection_intents_repo_dep_epoch_idx.sql` -- sole concurrent
  partial index `shared_projection_intents_repo_dep_epoch_idx` over completed
  `repo_dependency` rows `(projection_epoch, acceptance_unit_id, created_at DESC, intent_id DESC)`
  so steady-state idle probes at `projection_epoch < N` hit 0 rows with zero
  heap fetches.
- `032_relationship_reference_structured_iac_nonempty.sql` -- metadata-only
  `ADD COLUMN IF NOT EXISTS crossplane_packages_nonempty` and
  `cloudformation_nonempty BOOLEAN NOT NULL DEFAULT FALSE` on
  `relationship_reference_candidate_keys`. No table rewrite and no `UPDATE`.
  Pre-032 rows default `FALSE` and self-heal on the next source repository
  generation commit, when the key writer sets the flags from non-empty
  `parsed_file_data.crossplane_packages` or `cloudformation_resources`
  (cross-stack export, import, and output buckets stay `FALSE`). No new
  `fact_records` payload JSONB index is added.
- `033_rule_pack_registry.sql` -- pure idempotent DDL creating the
  `rule_pack_registry` table (persisting active/retired declarative correlation
  rule packs, digests, retract descriptors in `granted_outputs`, and bounded
  pack detail in `pack_metadata`) plus `rule_pack_registry_status_domain_idx`
  on `(status, domain)`.
- `034_fact_domain_family_canonical_cloud_incident.sql` -- metadata-only
  `CREATE OR REPLACE FUNCTION fact_domain_family(text)` adding the P0 canonical
  `cloud.*` kinds (`cloud_infra`) and P1 vendor-neutral
  `incident_routing.observed_*` kinds (`operations`) to keep Go/SQL partition
  routing parity with `go/internal/facts/domain_family.go`.

Regenerate the four baseline files (`001`, `001.deferred`, `002`, `003`) with `scripts/generate/postgres-v1-baseline.sh`
(replays the pre-squash migrations from a git ref on the digest-pinned
Postgres 18 image; byte-identical output). Do not hand-edit them.

Seed/DML census from the squash (C10): reference/singleton seed rows
present in a fresh replay are carried as seed INSERTs at the end of
`001` (and by the verbatim `002` bodies for authority tables); user-row
backfills from the 596 pre-squash files are dropped because they are
no-ops on a fresh database; environment-capturing apply-time logic stays
verbatim in `002`. Sequence `last_value`s are pinned from the replay.

Existing pre-squash databases adopt `001`/`002` ledger-only (zero DDL,
no receipt rewritten) when the legacy pins and catalog predicates in
root's `schema_bootstrap_public_only.go` adoption path all pass; see
`schema_bootstrap_lock.go` for the tracked-runner integration and
`status_queries.go` for the v1 readiness rule.

## Exported surface

- `Definition` -- one ordered bootstrap SQL payload: `Name`, `Path`, `SQL`,
  plus `Variant` and `FullChecksum` for the deferred-content-search-index
  variant (root's `BootstrapDefinitionsWithoutContentSearchIndexes` sets
  these on the `001` definition; most callers leave them zero).
- `BootstrapDefinitions()` -- reads every `*.sql` file from the embed
  except the deferred variant file, derives `Name` by stripping the
  `NNN_` prefix and `.sql` suffix, and returns them sorted by `Path`.
  Files without an `NNN_` prefix are skipped.
- `DeferredBaselineSQL()` -- the committed deferred variant body of `001`.
- `BaselinePath`, `BaselinePublicOnlyPath`, `CurrentPath` -- the three
  definition paths (adoption and readiness key on these).
- `Checksum(statement)` -- sha256 hex digest of a migration statement, the
  value recorded in the `eshu_schema_migrations` ledger's `checksum_sha256`
  column.
- `CloudResourceOwnerSearch*` -- single-source index-expression helpers.

## Invariants

- **Never edit a shipped `.sql` file, for any reason, once it has merged.**
  Widen or fix behavior through a new migration file instead. The one
  historical exception class (a single in-place edit of a shipped file and
  its restore) is enforced by `scripts/verify/migration-immutability.sh`,
  which also carries the narrow, exact one-time v1.0 squash exemption:
  it fires only when every base file is deleted, `558` renames
  byte-identically to `003`, exactly the three baseline files are added
  at their pinned checksums, and nothing is modified. From the squash
  onward `001`/`002`/`003` are ordinary shipped migrations.
- `Path` stays exactly `go/internal/storage/postgres/migrations/<file>.sql`.
  The migration tracker (`schema_bootstrap_lock.go` in root) keys applied
  migrations by `path + variant + checksum_sha256`, so any change to `Name`,
  `Path`, `SQL`, or definition order makes bootstrap try to re-apply or
  diverge on migrations already applied to an existing database. See
  `embed_invariant_test.go`'s golden digest and
  `migration_checksum_manifest_test.go`'s per-file manifest (the latter names
  the exact file when one drifts or is deleted).
- The embed pattern is `*.sql` only, and the deferred variant file is a
  `.sql` file that is deliberately NOT a definition. `embed.go`, `doc.go`,
  and `README.md` must never appear as definitions.
- Root's `BootstrapDefinitionsWithoutContentSearchIndexes` stays in root: it
  needs the content store's deferred variant, which this leaf only exposes
  as bytes (`DeferredBaselineSQL`).
