# Manifest Dependency Repo-Edge Projection

## Purpose

`manifestdep` builds an in-tree package owner index across indexed repositories
and resolves first-party manifest dependencies (`package.json`, `pom.xml`,
`composer.json`, `pyproject.toml`) into repository-to-repository `DEPENDS_ON`
projection intents for the shared `repo_dependency` lane (issue #12707).

## Ownership & Normalization

- **npm (`package.json`)**: trimmed lowercase package name (`@acme/shared-sdk`).
  Supports `npm:` alias specs (`"alias": "npm:@acme/shared-sdk@^1.0.0"`).
- **Maven (`pom.xml`)**: trimmed lowercase `groupId:artifactId` coordinate,
  including `<parent><groupId>` fallback when top-level `<groupId>` is omitted.
  Entries under `<dependencyManagement>` (version pins / BOM imports) are
  skipped and do not emit `DEPENDS_ON` edges.
- **Composer (`composer.json`)**: lowercase `vendor/name` validated against the
  Composer package-name grammar (`composer.ValidPackageName`). Platform
  requirements (`php`, `ext-*`) do not match any owner.
- **PyPI (`pyproject.toml`)**: PEP 503 normalized name (`[project].name` with
  `[tool.poetry].name` fallback; lowercase with `[-_.]+` collapsed to `-`).

Manifests under `node_modules*`, `vendor/`, or fixture directories (`test`,
`tests`, `fixtures`, `testdata`, `examples`) are excluded from both ownership
and consumption.

## Truth & Retraction Contract

- **Unique owner**: emits a `DEPENDS_ON` upsert intent with
  `evidence_source = "projection/manifest-dependencies"` and canonical
  `source_tool` (`npm`, `maven`, `composer`, `pip`).
- **Ambiguous owner** (2+ repositories declare the same `(ecosystem, name)`):
  fails closed — zero edges emitted.
- **Self-edge** (`consumer == owner`): dropped.
- **Unknown / external package**: dropped.
- **Retraction**: `BuildRepoEdgeRefreshIntents` emits a retract-only intent
  under `projection/manifest-dependencies` for any consumer repository that
  produces zero manifest-dependency upserts in the current generation, and
  returns `RefreshCounts` (including `SkippedMalformedFile`) so callers surface
  malformed file envelopes instead of silently skipping them.
