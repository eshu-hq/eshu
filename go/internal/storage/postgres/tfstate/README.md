# Postgres tfstate family

## Purpose

This package owns the Terraform-state backend-fact, drift-evidence, and
Phase 2 cross-stack correlation reads that back graph discovery
(`internal/tfstate`), the reducer drift and `cloud/tfstate`
wirings, the repository Terraform config fingerprint gate and target
helpers (`repo_config_fingerprint.go`, `repo_config_targets.go`), and the root AWS runtime-drift consumer:
backend candidates (S3, local, Terragrunt), the canonical-backend locator
query, prior-snapshot metadata, git readiness, external module call preservation
(`LoadExternalModuleCalls`), `CrossStackStore`, and the config/state/prior join
that produces per-address drift rows.

## Ownership boundary

This package owns its list-query constants, row scans, candidate assembly,
module-prefix resolution, and drift-row merging. It owns no schema, DDL, or
write path: `ingestion_scopes`, `scope_generations`, and `fact_records`
belong to the root package and the collectors that populate them. Callers
import this package directly.

See `doc.go` for the godoc contract.

## Dependencies

- `internal/storage/postgres/db` for the `Queryer` contract.
- `internal/tfstate` for the discovery query/candidate
  types the readers implement.
- `internal/correlation/drift/tfconfigstate` for the drift row types.
- `internal/relationships/tfstatebackend` for commit anchors and resolvers.
- `internal/security/redact` and `internal/telemetry` for payload handling and
  loader instruments.
- `internal/storage/postgres/migrations` (tests only) for live-Postgres
  schema setup.

## Telemetry

The loader wraps `LoadDriftEvidence` in a tracer span when `Tracer` is set,
increments `DriftUnresolvedModuleCalls` plus a structured log per
unresolved module call when `Instruments` is wired, and logs WARN on payload
decode failures and snapshots missing `lineage` or `serial` metadata
(`failure_class="state_snapshot_metadata_missing"`) via `Logger`. All three
are optional; nil disables emission. `LoadTerraformRemoteStateIndex`
records its reader scan on
`eshu_dp_terraform_backend_canonical_read_duration_seconds{read="remote_state_readers"}`
and its owner lookup under `read="canonical"`; it skips the owner scan when
no reader exists. Every sample also carries the closed `caller` dimension:
each query, fact-reader, and drift-overlay struct has a `Caller`
field the wiring site sets to one of the `TerraformBackendCaller*`
constants (`api`, `workflow-coordinator`, `reducer`, `ingester`,
`bootstrap-index`, `projector`); anything else normalizes to `unknown`, so
raw strings never reach the histogram. Each read carries the
`(scope_id, generation_id)` it was observed in, so a consumer can refuse a
read whose reader generation advanced. The deferred backfill also keys its same-generation retraction on that observed pair: it deletes a reader's stale remote-state evidence only under the generation the index saw it in, and never for a read with no observed generation. Every owner of a key is listed, so a key with two owners stays visible as ambiguous. `CrossStackStore` optionally accepts
`Instruments` and `Logger`, logging WARN (`tfstate cross-stack lookup reached max_rows safety ceiling`), setting span attribute `tfstate_cross_stack_truncated=true`, and incrementing `eshu_dp_tfstate_tag_correlations_total{outcome="truncated"}` when tag-candidate or tag-observation pagination reaches `MaxRows`.

## Gotchas / invariants

- SQL constants stay byte-identical on moves; predicate changes need their
  own issue with EXPLAIN proof per `eshu-postgres-rigor`.
- Terraform-state fact reads prune `fact_records` by `domain_family`, admitting
  NULL rows from before the backfill: `code` for git `file`/`repository` rows
  and `cloud_infra` for `terraform_state_candidate`/`terraform_state_snapshot`
  rows. Cross-stack correlation and drift-evidence `fact_records`
  reads also prune by `domain_family`: `cloud_infra` for
  `terraform_state_*` scans and `code` for git `file` scans.
  Canonical `backend_generations` also require
  `scope.collector_kind = 'git'` in both
  `listTerraformBackendCanonicalRowsQuery` and
  `ActiveTerraformBackendCanonicalQuery`. The backend-context projections in
  `listTerraformBackendCanonicalRowsQuery`,
  `ActiveTerraformBackendCanonicalQuery`, `listTerraformBackendFactsQuery`,
  `ActiveTerraformBackendFactsQuery`,
  `listTerraformBackendFactsByFilterQuery`, and
  `ActiveTerraformBackendFactsByFilterQuery` detoast once with
  `CROSS JOIN LATERAL (SELECT <alias>.payload #> '{}' AS payload OFFSET 0)`
  plus `jsonb_to_record`; WHERE payload predicates stay on the fact alias so
  the migration 273, 276, and 496 partial indexes still match. Delta-overlay
  twins for the remaining discovery legs (`ActiveTerragruntRemoteStateFactsQuery`,
  `ActiveTerragruntRemoteStateFactsByFilterQuery`,
  `ActiveTerraformStateLocalCandidateFactsQuery`, and
  `ActiveTerraformBackendFactsByFilterQuery`) live in `delta_overlay_discovery.go`
  and share `deriveDeltaOverlayBaseQuery`'s shape contract.
- `flattenStateAttributes` must agree with the parser's
  `ctyValueToDriftString` at the leaf level (cross-package encoding test).
- Filter cleanup is `filters.CleanFactKinds`: do not
  reintroduce a local copy; the root imports this package, so a shared
  helper must live in the leaf.
- Parser-shape config fixtures are `fixtures.ConfigParserRow` /
  `fixtures.ConfigResourcesArray`; the remaining
  fixtures in this package's tests are tfstate-only shapes.
- `resourceAddressKey` and `StripTrailingIndexSuffix` in `drift_evidence_pairing.go`
  delegate to `tfconfigstate.ResourceAddressKey` and
  `tfconfigstate.StripTrailingIndexSuffix` so Postgres drift pairing and canonical
  `MATCHES_STATE` projection share one normalizer.
- `CrossStackStore` recovers snapshot `lineage` from active `terraform_state_snapshot` facts via bounded `page_matches AS MATERIALIZED (... LIMIT $pageLimit)` lateral joins across state queries, applies keyset cursors `(scope_id, fact_id)` in the enclosing query just outside the `OFFSET 0` probe fence of `crossStackARNProbeSQL` and `crossStackIDAndAnchorSQL` (keeping the ARN and GIN anchor indexes the only candidates for the probe while avoiding full-set per-page re-materialization; a cursor inside the fence let the planner pick a `scope_id`-led leaf index on page 2+), filters `crossStackTagObservationsSQL` to loaded candidate `(scope_id, generation_id, resource_address)` triples with keyset pagination, `remaining+1` boundary lookahead (firing `CrossStackEvidence.Truncated`, `tfstate_cross_stack_truncated` span attribute, WARN log, and `eshu_dp_tfstate_tag_correlations_total{outcome="truncated"}` only when `MaxRows+1` exists), handles redacted `tag_key`/`tag_value` and `data.terraform_remote_state` attributes fail-safely (with literal-only HCL `terraform_data_sources` locator fallback), and excludes `is_tombstone = TRUE` rows.
- The HCL remote-state fallback (`cross_stack_remote_state.go`, `cross_stack_remote_state_context.go`, `cross_stack_remote_state_fallback.go`, `cross_stack_remote_state_select.go`) loads active `data.terraform_remote_state` rows across active `state_snapshot` scopes without requiring prior cloud-resource ARN matches in `touchedScopes`, handles 100%-redacted state attributes, indexed `data.terraform_remote_state.*[*]` / indexed module addresses, and `${each.key}` / `${count.index}` key templates, and reads the parser's `remote_state_locator`. For anchored multi-environment repositories where sibling stacks declare the same `data.terraform_remote_state.<name>`, `loadHCLRemoteStateLocators` retains all distinct per-stack candidates (with `stackDir`, using `"."` for repo root) and `selectHCLRemoteStateLocator` narrows fail-closed first by `CommitAnchor.BackendRelativePath` (exact repo-relative match or slash-bounded suffix match against absolute ingester paths) and then by lazily loaded `stateSnapshotScopeContext` (environment/account), failing closed when an unmatched non-empty `anchorDir` faces conflicting or unverified environment/account candidates and marking intra-stack or unresolved target conflicts `Ambiguous`. When a reader scope lacks a usable config-commit anchor, `recoverUnresolvedReaderScopesViaStateKeys` recovers the reader repo commit via the state-key owner rule over the scope's live `(bucket, key)`, and still-unanchored redacted reads fall back fail-closed to the active-git-corpus remote-state reader index (`listActiveTerraformRemoteStateReads`, requiring all surviving candidates after environment/account filtering to agree on the exact same normalized target coordinates — when `BucketExact` is false, convergence compares `(BackendKind, StateKey, ReaderBucket, ReaderAccount, ReaderEnvironment)` without the raw uninterpolated bucket expression and relies on `MatchStateKeyOwners` to fail closed if competing owners exist; multiple consumer repos targeting the matching coordinates converge onto one lookup while preserving every candidate consumer repo for fail-closed self-ownership exclusion, logging DEBUG on converged self-owner rejection). `parseStateSnapshotScopeContext` falls back to `payload["instance_id"]` / `payload["collector_instance_id"]` via `coretfstate.ApplyCollectorInstanceHints` (at lowest precedence after explicit vars and S3 bucket/locator paths, assuming single-environment/single-account collector instances, failing closed on internal conflicts or cross-field contradictions, and logging DEBUG when collector hints supply account/environment) so hashed `state_snapshot:s3:<sha256>` scopes still supply environment/account disambiguation hints. When the read has a literal S3 key and the exact locator finds no owner (or the bucket is interpolated), `applyRemoteStateKeyFallback` loads the reader's `state_snapshot` scope context (`ingestion_scopes` `source_key`/`payload`), propagates live reader bucket/account/environment into `StateKeyRequest` (preserving exact literal target buckets), and calls `tfstatebackend.Resolver.ResolveStateKeyOwners` with the consumer repo excluded (and rejects any resolved owner matching a converged corpus consumer repo): one unique (or context-disambiguated) non-self owner resolves (`unique_key_fallback` or `backend_config_exact`), 2+ indistinguishable owners mark the read `Ambiguous`, none leaves it unresolved. When the owner's bucket is also unresolved, the read carries `StateKeyLocatorHash(kind, key)`, which hashes `key:<state key>` and cannot equal an exact locator hash.
- `remoteStateLocatorHash` hashes one exact locator per `terraform_remote_state` backend: `s3://<bucket>/<key>`, the local `path`, `gs://<bucket>/<prefix>`, `azurerm://<account>/<container>/<key>`, and `tfe://<hostname>/<organization>/<workspace>` for `remote`. The hostname defaults to `app.terraform.io`, and `cloud` is folded into `remote`, matching the state collector's owner-side scope locators. A `workspaces.prefix` config names several states, so it yields no locator.
- `PostgresTerraformBackendQuery.ListTerraformBackendsByLocators` and `ListTerraformBackendsByStateKeys` (`backend_canonical.go`, `backend_state_key.go`) scan `listTerraformBackendCanonicalRowsQuery` and, only for repo generations that still hold an unresolved dynamic S3 backend attribute, load their `*.tfvars`/`*.tfvars.json` `parsed_file_data.tfvars_scalar_values` (`fact_kind = 'file'`) and `terragrunt_inputs` (`fact_kind = 'file'`) facts via `listBackendVarInputFilesForGenerationsQuery` (keyed by `fact_records_scope_generation_idx` inside the `code` partition); the delta-overlay equivalent uses `ActiveBackendVarInputFilesForOverlayQuery` in the parent `postgres` package (`drift_overlay_tfstate.go`, `drift_overlay_tfstate_reads.go`).
- `LoadExternalModuleCalls` honors `OverlaidConfig` when wired (delta-active repository generations), scopes extraction to the anchor backend's stack directory via `LoadExternalModuleCallsForStack` / `OverlaidConfig.ExternalModulesForStack` / `ModuleCallEntries` when `CommitAnchor.BackendRelativePath` is known (sibling environment stacks never collide or lend declarations; only an empty-stack Terragrunt `.hcl` backend falls back repo-wide), and marks mixed local+external declarations of the same `module.<name>` ambiguous. `LoadModulePrefixAndExternalCalls` and `ExternalModuleStateResolver` (`drift_evidence_external_module_resolution.go`) resolve `module.<call_name>.*` state addresses against declared external module calls (including private 4-segment registries, `tfr://` hosts, registry submodules, and self-hosted `.git` HTTPS/SSH sources) and active (`scope.status = 'active'`) indexed cross-repo git module repositories, supporting delta-overlay `//subdir` scoping via `OverlaidConfig.ConfigByAddressForSubdir` and non-fatal `ErrSecondaryModuleGenerationMismatch` degradation.
- Do not import the parent `postgres` package: that is an import cycle.

## Related docs

- [Postgres storage](../../README.md)
- [Shared database contracts](../db/README.md)

## Verification

From `go/`, run `go test ./internal/storage/postgres/... -count=1` and
`go vet ./internal/storage/postgres/...`. From the repository root, run
`scripts/verify-package-docs.sh`.
