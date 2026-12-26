# JSON Config Parser

This page tracks the checked-in Go parser contract in the current repository state.
Canonical implementation: `go/internal/parser/registry.go` plus the entrypoint and tests listed below.

## Parser Contract
- Language: `json`
- Family: `language`
- Parser: `DefaultEngine (json)`
- Entrypoint: `go/internal/parser/json_language.go`
- Fixture repo: `tests/fixtures/ecosystems/json_comprehensive/`
- Unit test suite: `go/internal/parser/json/json_language_test.go`
- Integration validation: compose-backed fixture verification (see [Local Testing Runbook](../reference/local-testing.md))

## Capability Checklist
| Capability | ID | Status | Extracted Bucket/Key | Required Fields | Graph Surface | Unit Coverage | Integration Coverage | Rationale |
|-----------|----|--------|------------------------|-----------------|---------------|---------------|----------------------|-----------|
| package.json dependencies | `package-json-dependencies` | supported | `variables` | `name, line_number, value, section` | `node:Variable` | `go/internal/parser/engine_infra_test.go::TestDefaultEngineParsePathJSONPackageJSON` | Compose-backed fixture verification | - |
| package.json scripts | `package-json-scripts` | supported | `functions` | `name, line_number, source` | `node:Function` | `go/internal/parser/engine_infra_test.go::TestDefaultEngineParsePathJSONPackageJSON` | Compose-backed fixture verification | - |
| composer.json require sections | `composer-json-dependencies` | supported | `variables` | `name, line_number, value, section` | `node:Variable` | `go/internal/parser/json/json_language_test.go::TestDefaultEngineParsePathJSONPreservesDocumentOrderForMetadataAndConfigBuckets` | Compose-backed fixture verification | - |
| tsconfig targeted metadata | `tsconfig-targeted-metadata` | supported | `variables` | `name, line_number, value, config_kind` | `node:Variable` | `go/internal/parser/json/json_language_test.go::TestDefaultEngineParsePathJSONPreservesDocumentOrderForMetadataAndConfigBuckets` | Compose-backed fixture verification | - |
| Generic JSON metadata only | `generic-json-metadata-only` | partial | `json_metadata` | `top_level_keys` | `-` | `go/internal/parser/json/json_language_test.go::TestDefaultEngineParsePathJSONPreservesDocumentOrderForMetadataAndConfigBuckets` | Compose-backed fixture verification | Arbitrary JSON files stay intentionally quiet to avoid graph noise; `json_metadata.top_level_keys` is parsed but not exposed as a queryable graph node, matching the JSON Config row's Query Surfacing `-` in [Support Maturity](support-maturity.md). |
| JSON CloudFormation templates | `cloudformation-json-delegation` | supported | `cloudformation_resources` | `name, line_number, file_format` | `node:CloudFormationResource` | `go/internal/parser/cloudformation/parser_test.go::TestParsePersistsFileFormat` | Compose-backed fixture verification | JSON CloudFormation now shares the same parser path as YAML and persists `file_format` on CloudFormation rows. |
| dbt manifest lineage | `dbt-manifest-lineage` | supported | `analytics_models`, `data_assets`, `data_relationships` | `name, line_number` | parsed-only (`COMPILES_TO`, `ASSET_DERIVES_FROM`, `COLUMN_DERIVES_FROM`, `USES_MACRO` in the `data_relationships` bucket; not materialized to the graph or exposed through `content_relationships` — see [Edge Source-Tool Provenance](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/edge-source-tool-provenance.md#tier-3-no-edge-level-tool-intentional)) | `go/internal/parser/dbtsql/json_dbt_test.go::TestApplyDBTManifestDocumentIncludesMacroDependenciesAndLineage`, `go/internal/parser/dbtsql/json_dbt_test.go::TestDefaultEngineParsePathJSONDBTManifestWildcardExpansionAndCoalesce` | Compose-backed fixture verification | dbt `manifest.json` compiled-model lineage is parsed into the `analytics_models`/`data_assets`/`data_relationships` buckets, mirroring the SQL-side dbt lineage documented in [SQL](sql.md); the relationships stay in the parser payload and are not currently materialized to the graph. |

## Framework And Library Support

Supported today:

- JSON does not claim framework runtime support.
- `package.json`, `composer.json`, `tsconfig`, generic JSON metadata, JSON
  CloudFormation templates, and Packer templates (`*.pkr.json` or JSON carrying
  Packer `builders`/`provisioners`, delegated to `go/internal/parser/packer`)
  are modeled as configuration evidence. Packer JSON emits base AMI metadata,
  Ansible/shell provisioners, `iac_runtime_evidence`, package dependencies, and
  metadata-only `secret_reference` rows (`source_cache_withheld: true`) without
  retaining literal variable defaults.

Not claimed today:

- Arbitrary nested JSON objects, lockfiles, minified assets, and package-manager
  runtime semantics are not expanded into framework reachability truth.

- A `//` line comment in a JSONC file ends at a bare `\r` as well as at `\n`
  and `\r\n`. A file using classic-Mac line endings previously had everything
  after its first line comment absorbed into that comment, so `Parse` returned
  `unexpected end of JSON input` and the file yielded no entities at all -- a
  whole-file loss rather than a partial one (#6268). Block comments are
  unchanged: `/* */` is blanked in full, line breaks included, because the
  offset map that keeps `line_number` accurate depends on it.

- Line numbers count a bare `\r` as a line break, and count a `\r\n` pair once.
  Recovering a classic-Mac JSONC file is only half the fix: while line counting
  looked for `\n` alone, every row that file produced -- each `extends`,
  `references` entry, and `compilerOptions.paths` alias -- reported line 1, and
  the content identity derived from those positions was wrong with it (#6268).

## Package Manifest Ownership And Dependencies

For first-party in-tree package manifests (`package.json` and `composer.json`),
`go/internal/parser/json` attaches normalized `package_manifest` metadata
(`ecosystem`, `name`, `raw_name`) alongside scoped dependency rows so
`go/internal/reducer/manifestdep` can resolve cross-repository `DEPENDS_ON`
edges without an external registry collector (#12707):

- `package.json`: emits `package_manifest` with `ecosystem: "npm"` and a
  trimmed lowercase `name` when top-level `name` is a non-empty string, plus
  dependency rows for `dependencies` (`runtime`), `devDependencies` (`dev`,
  `development_dependency: true`), `optionalDependencies` (`optional`), and
  `peerDependencies` (`peer`).
- `composer.json`: emits `package_manifest` with `ecosystem: "composer"` and a
  trimmed lowercase `vendor/name` validated against `composer.ValidPackageName`,
  plus dependency rows for `require` (`runtime`) and `require-dev` (`dev`,
  `development_dependency: true`).
- Proof: `go/internal/parser/json/npm_scope_parity_test.go`
  (`TestParsePackageJSONEmitsNormalizedManifestOwner`,
  `TestParseComposerJSONEmitsNormalizedManifestOwner`,
  `TestParsePackageJSONEmitsRuntimeDevOptionalAndPeerScopes`).

## Runtime Version Declarations

The git collector also emits `runtime_declaration.version` facts from a
`package.json`: `engines.node`, `.npm`, `.yarn` and `.pnpm`, `volta.node`,
`.npm`, `.yarn` and `.pnpm`, and `packageManager` (`source_kind`
`package_json_engines`, `package_json_volta`, `package_json_package_manager`).
A range, an alias such as `lts/*` or `workspace:*`, and a placeholder are kept
as written and never resolved; the `+sha512` integrity suffix of
`packageManager` is cut. A copy under `node_modules`, `vendor`,
`bower_components` or `jspm_packages` emits nothing. A value that is not a
short version string (over 128 bytes, a URL, or holding a long opaque token)
is dropped and logged by count, never emitted, and a `package.json` that is
not readable JSON emits nothing.

## Known Limitations
- Runtime version declaration facts are emitted but nothing reads them yet (graph projection #8816, query tool #8817).
- Generic JSON files emit metadata only and do not expand arbitrary nested objects into graph nodes
- `json_metadata.top_level_keys` is parsed and returned in the parser payload, but it is not queryable: no reducer, content materializer, or query/MCP reader consumes it today. There is no `property:File` graph surface for this capability. The properties/`Property` bucket this row previously implied it fed is unimplemented repository-wide (no emitter, reducer, or query reader for `:Property` nodes; tracked as issue #5341) and is out of scope for this fix. The `generic-json-metadata-only` row's `partial` status is parser-proof only; it does not have the consumer proof [Support Maturity](support-maturity.md)'s promotion rule requires for `partial`, and is recorded here rather than silently passing as compliant
- `json_metadata.top_level_keys` is preserved in JSON source order for every JSON file. Manifest files that also emit source-ordered dependency, script, or TypeScript path rows (`package.json`, `composer.json`, `tsconfig*.json`) retain nested key order through a full ordered decode; every other file derives the top-level key order alone through a lighter key-order scan. Both paths yield identical `top_level_keys`; the distinction is an internal cost optimization, not a change in emitted evidence
- npm `package-lock.json`, Composer `composer.lock`, NuGet `packages.lock.json`, Pipenv `Pipfile.lock`, and SwiftPM `Package.resolved` are parsed into exact-version dependency rows where the source file proves registry-style package identity and version; Pub `pubspec` coverage is YAML-owned. The per-ecosystem coverage map for supply-chain impact lives in [Dependency And Lockfile Coverage](../reference/dependency-coverage.md)
- Minified JSON assets are intentionally kept metadata-only to avoid graph noise
- `line_number` on `package.json`/`composer.json`/`tsconfig*.json` dependency,
  script, and TypeScript-path rows, and on the npm/Composer/NuGet/Pipfile/Swift
  lockfile rows, is the row's real JSON source line (issue #5329), replacing a
  previously fabricated per-section counter. Because `content.CanonicalEntityID`
  hashes `line_number` into the materialized entity's identity, this is a
  one-time content-entity identity migration, live-verified against an
  isolated Postgres + NornicDB stack with an old-binary-then-new-binary
  re-ingest of the same repository:
    - Function rows reach the graph (`node:Function`), and the existing
      generation-stamped canonical retract
      (`go/internal/storage/cypher/canonical_node_writer_retract.go`) cleanly
      reaps the old counter-keyed nodes on the file's next reprocessing — no
      duplicates were observed.
    - A repository is only migrated on its **next actual content change** to
      that file, not merely by the indexer running again: re-running
      `bootstrap-index` against an unchanged repository is a no-op
      (`scopes_collected: 0`) and leaves old-identity nodes/rows in place
      until a real edit triggers reprocessing. This is a transient artifact
      for the graph, but needs no operator action beyond the repository's
      normal commit/ingest cadence.
    - Plain `Variable` rows (`package.json`/`composer.json` dependencies) are
      explicitly excluded from graph materialization
      (`go/internal/projector/canonical/builder.go`, "Plain Variable rows
      remain in the content store/search surface") and live only in Postgres
      `content_entities`. Before this fix that table had no cleanup for
      entity-id changes (it deleted a row only on whole-file deletion), so a
      line shift would have left the old counter-keyed row and the new
      real-line row both present. This change closes that gap with an anti-join
      reap (`reapStaleContentEntities`,
      `go/internal/storage/postgres/content_writer_reap.go`): after upserting a
      file's complete fresh entity set, it deletes that file's rows whose id is
      not in the fresh set, on every reprocess (live-verified: a re-ingest that
      shifted every dependency line kept the row count correct — 15→14 with a
      removed dependency — instead of doubling it, and a no-op third ingest is
      idempotent). Residual, by design: a repository whose JSON file is
      unchanged on disk keeps its old-identity rows until that file's next real
      content change triggers a reprocess. The deeper cleanup — removing
      `line_number` from content-store dependency identity so reordering never
      churns identity — is tracked in #5357.
