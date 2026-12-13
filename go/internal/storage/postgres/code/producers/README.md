# Postgres code-call producers

## Purpose

This package finds the repository scopes that can define a code-call symbol key,
from the key text and the manifests stored in `content_files`. The definition
loader in the parent `postgres` package scans only those scopes' active file
facts instead of every file fact in the corpus (#7601, #7623).

## Ownership boundary

This package owns the key classification (`Split`), the Go key and module
rules, the three manifest statements (`PackageManifestsQuery`,
`ComposerManifestsQuery`, `GoModuleManifestsQuery`) with their shared
`ManifestLessLeg`, and the `Store` that runs them. The parent `postgres`
package owns `LoadActiveCodeCallSymbolDefinitionFacts`, the definition scan and
its keyset paging, and the load log line. The Go parser owns the key shape and
the import-path rule this package mirrors: `internal/parser/golang/scip_symbols.go`
and `internal/parser/golang/module_import_path.go`.

## Exported surface

- `Split` sorts keys into package keys, `scip-go gomod` keys, and the rest.
- `GoImportPath` and `GoModuleCandidates` turn a Go key into the module paths
  that could declare it: the import path and each of its `/`-prefixes.
- `GoModuleName` reads a go.mod `module` line exactly as the parser does.
- `PackageName` and `PackageManifestName` do the same for `package:` keys and
  package.json manifests. `ComposerManifestName` reads a composer.json name
  through the PHP adapter's own rule (`internal/parser/php/composer`), so the
  anchor and the parser's `package_id` stamp share one grammar (#7601).
- `New(db.Queryer)` returns a `Store` with `PackageScopeIDs` and
  `GoModuleScopeIDs`. `PackageScopeIDs` sends a composer name
  (`vendor/name` in the composer grammar) to the composer.json read, which
  skips manifests under `vendor/` and under a test, tests, fixtures, testdata,
  or examples directory (whole segments, any ASCII case; `shared.FixtureDirPattern`,
  #8223), and every other name to the package.json read, which skips
  `node_modules*` and the same fixture-style directories (#8244); the two name spaces are disjoint, and a request with both unions the
  two reads. All three manifest reads (package.json, composer.json, go.mod)
  bind stored content to the writing
  generation through the `content_files` generation tag (#7760): a row whose
  tag names no activated generation returns as a NULL row, so the producer
  set never drops a candidate; scopes with no stored manifest resolve dirty
  through the shared manifest-less leg (`ManifestLessLeg`) when a generation
  never activated and could still describe content the active generation
  does not. Since #8243 that leg skips a superseded or failed generation whose
  write start is at or before the write start of the scope's newest activated
  full generation; a full without a write-start marker covers nothing. See
  (#8243),
  (#7760), and
  (#7609).
- `WithInstruments` counts every row each read sees into
  `eshu_dp_producer_manifest_tag_outcomes_total` by `kind`
  (`package|composer|gomod`) and `outcome`.
- `InTreePackageManifestsQuery` and `Store.ListActiveManifestOwnerDeclarations`
  load active, generation-tagged in-tree `package.json`, `pom.xml`,
  `composer.json`, and `pyproject.toml` manifests (excluding `node_modules*`,
  `vendor/`, and `shared.FixtureDirPattern`) to feed the in-tree manifest owner
  index (issue #12707).

## Why the Go rule is exact

The parser builds a definition's import path as its nearest go.mod module path
plus the package directory, and emits no key without a go.mod. The scope that
defines a key therefore stores a go.mod whose module path is the key's import
path or one of its prefixes. The candidate list is a superset on purpose: an
extra scope only adds files the exact key match then rejects. The ways the
anchor can still miss a definition (go.mod dropped from the content store, a
store out of step with the active generation) are in
(#7623).

See `doc.go` for the godoc contract.
