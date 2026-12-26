# Rust Parser Adapter

## Purpose

This package owns Rust-specific tree-sitter payload extraction for functions,
types, modules, traits, impl blocks, imports, macro definitions and invocations,
calls, constants, statics, type aliases, root metadata, attributes, derives, and
generic parameter metadata, conditional derive evidence, nested field and enum
variant attributes, structured where-clause evidence, exact Axum/Actix/Rocket
route entries for source-proven direct syntax, and Cargo dependency evidence for
`Cargo.toml` and `Cargo.lock`. The Cargo manifest parse also carries a private, digest-bound `[package].rust-version` value with its source line to the Git collector for `runtime_declaration.version`. Other tables, including `[workspace.package]`, do not declare a package runtime.

## Rust parse flow

```mermaid
flowchart LR
    Parent["parent parser Engine"]
    Source["Rust source"]
    Parse["rust.Parse"]
    Cargo["bounded Cargo.toml cfg and dependency scanners"]
    Lockfile["Cargo.lock dependency evidence"]
    Modules["module candidate resolver"]
    Payload["items, calls, imports, roots, cfg blockers"]
    Collector["collector materialization"]

    Parent --> Parse
    Source --> Parse
    Cargo --> Parse
    Lockfile --> Parse
    Parse --> Modules
    Modules --> Payload
    Parse --> Payload
    Payload --> Collector
```

The adapter records syntactic Rust evidence, bounded module candidates, direct
Cargo manifest dependency rows, exact lockfile dependency rows, and exact
`framework_semantics.*.route_entries` only when direct Axum route calls or
Actix/Rocket attributes prove literal path, HTTP method, and handler identifier.
It does not expand macros, solve Cargo features, infer transitive dependency
paths unless `Cargo.lock` proves the path from a workspace root package, or
claim route truth for generated/dynamic framework behavior.

## Ownership Boundary

The package receives a caller-owned tree-sitter parser from the parent parser
engine. It owns Rust syntax walking and payload assembly, while the parent
package keeps registry dispatch, runtime parser construction, and compatibility
method signatures.

Rust test ownership sits here too. The in-package `rust` tests cover `Parse`,
`PreScan`, and the helpers directly. The black-box tests that drive Rust source
through the parent engine live in this directory in the external `rust_test`
package: `engine_rust_lifetimes_test.go`, `engine_rust_module_resolution_test.go`,
`rust_route_entries_test.go`, and `rust_cargo_dependency_test.go`. They call
the public parser boundary: nine tests use `parser.DefaultEngine` and
`parser.Options`, while one Cargo coverage test uses the public
`jsonparser.DependencyCoverageByFile` registry. Shared parser assertions live
in `internal/parser/parsertest`, while the Cargo suite keeps its row and
dependency chain assertions beside the Rust tests that use them.

The parent parser directory still holds `TestDefaultEngineParsePathRust`,
`TestDefaultEngineParsePathRustImplOwnership`, and
`TestDefaultEngineParsePathRustImplBlocks` in `engine_systems_test.go`, plus the
Rust cases in `engine_cyclomatic_complexity_test.go`. Those remain at the root
because they belong to shared and cross-language suites; new standalone Rust
regressions belong here.

## Exported Surface

The package exposes `Parse` for full payload extraction, `PreScan` for
dependency symbol discovery, `IsCargoDependencyFile` and
`ParseCargoDependencyFile` for parent exact-name dispatch of Cargo dependency
files, and `ResolveModuleRowFileCandidates` with `ModuleResolution` for
filesystem candidate calculation from parser-emitted module rows. `doc.go`
carries the godoc contract for callers.

## Dependencies

Production files and same-package `rust` tests import the shared parser helper
package, the shared TOML nesting guard, and tree-sitter types. Neither may import the parent parser package.
External `rust_test` black-box tests may import the parent only to drive the
public `parser.DefaultEngine` and `parser.Options` boundary; the coverage test
may use the public JSON parser dependency-coverage registry.

## Telemetry

This package emits no telemetry directly. Parser timing and runtime observability
remain owned by the parent engine.

## Gotchas / Invariants

Brace imports are expanded into one `imports` row per syntactic import while
preserving the raw `full_import_name` on every row. Module declarations and
inline modules emit `modules` rows with `module_kind`. Lifetime names are
structured when they appear in signatures and impl headers; type and const
generic parameter names are emitted as conservative name lists without merging
`where` bounds. Impl block `target` metadata stops before a multiline or
same-line `where` clause so downstream consumers get the syntactic receiver.
Where predicates are still preserved separately as parser evidence, with
associated-type constraints and higher-ranked trait-bound predicates broken out
when the syntax is direct.

Functions carry async, unsafe, visibility, attribute, impl-context, trait
declaration context, direct parameter receiver type evidence, and selected
`dead_code_root_kinds` metadata. Bare `fn main` roots are limited to
Cargo-shaped entrypoint paths such as `src/main.rs`, `build.rs`, `src/bin`, and
`examples`; a `#[tokio::main]` attribute is direct root evidence. `#[test]` and
`#[tokio::test]` are test roots, whether the attribute is on its own line or
directly before `fn` on the same line. Exact `pub` visibility marks functions,
classes, traits, and type aliases with `rust.public_api_item`; scoped
visibility such as `pub(crate)` does not. Methods declared inside traits carry
`trait_context`; methods inside `impl Trait for Type` or `unsafe impl Trait for
Type` blocks carry `impl_kind=trait_impl`, `trait_context`, and
`rust.trait_impl_method` root evidence so cleanup analysis does not delete
runtime-dispatched trait methods by local inbound-edge shape alone. Direct
method calls on function parameters may carry `inferred_obj_type`; local
variables, fields, expressions, and macro-expanded receivers stay untyped.
Criterion-style `criterion_group!` targets and direct `#[bench]` /
`#[divan::bench]`-style attributes mark file-local benchmark functions with
`rust.benchmark_function`; target extraction accepts identifier targets and
leaves generated or expression-based targets unclaimed. Const and static items
are emitted through the `variables` bucket with `variable_kind`, `type` items
through `type_aliases`, and `macro_rules!` definitions through `macros`.

Direct `#[derive(...)]` attributes emit `derives`; conditional derives inside
`cfg_attr` emit `conditional_derives` so consumers do not mistake them for
unconditional type behavior. Direct item attributes may be multiline or share
the item line. Field-level and enum-variant attributes emit `annotations` rows
with `owner`, `target`, and `target_kind` metadata instead of leaking onto the
parent type. Module declaration rows include `declared_path_candidates` such as
`api.rs` and `api/mod.rs`, relative to the current file directory; explicit
`#[path = "..."]` attributes replace those candidates with the declared path and
mark `module_path_source=path_attribute`. Literal `mod ...;` and `use ...;`
declarations inside macro invocation bodies are modeled with
`module_origin=macro_invocation` or `import_origin=macro_invocation`.
Items gated by `cfg` or `cfg_attr` carry `exactness_blockers=cfg_unresolved`;
macro-origin module and import rows carry
`exactness_blockers=macro_expansion_unavailable`.

Framework route entries are intentionally narrower than root evidence. Axum
entries require a direct `Router::new().route("...", method(handler))` chain, a
literal path, a method helper resolved to `axum::routing`, and a bare handler
identifier. Actix and Rocket entries require a function attribute that is
crate-qualified or imported/aliased from `actix_web` or `rocket` and carries a
literal path. Cfg-gated declarations, closure handlers, variable-held routers,
macro-expanded routes, and generated route tables are skipped instead of
guessed.

`parseCargoCfgManifest` is an intentionally bounded Cargo.toml scanner for the
signals future cfg resolution needs: package name, workspace members, feature
names, default feature members, and target cfg dependency sections. Cargo
dependency parsing is separate: `Cargo.toml` emits direct dependency rows for
normal, dev, build, target-specific, workspace-inherited, and renamed package
dependencies, while `Cargo.lock` emits exact resolved crate versions. Lockfile
dependency paths are emitted only when a source-empty root package proves the
reachable chain and each dependency edge resolves uniquely by name, version, and
source when Cargo provides a parenthesized source qualifier. Unsupported or
ambiguous Cargo dependency shapes are skipped instead of guessed.

Every Cargo decode goes through `decodeCargoTOML`, which runs the shared
`github.com/eshu-hq/eshu-sdk/parsercontract/toml/bounds` guard at depth 64 (`cargoMaxNesting`)
before `toml.Unmarshal`. go-toml v2.3.1 has no depth bound: about 885,000
nested `[`, 483,000 inline tables, or a million dotted-key segments overflow
the goroutine stack and kill the process (#8985). A too-deep `Cargo.toml` or
`Cargo.lock` returns an error wrapping `bounds.ErrTooDeep` (or
`bounds.ErrUnterminatedString`), so the collector skips that one file and
keeps indexing the repository. A too-deep ancestor workspace manifest is
skipped like any other unreadable one, and the member still parses. Real
Cargo files nest about four levels.

The same call bounds the decoder's quadratic key lookup (#8991): go-toml
scans a linked list per table, so 100,000 keys in one `[dependencies]` table
took 18.5 s. `cargoMaxKeyWork` (25,000,000) caps the tracker's key-lookup
steps, and a file over it returns an error wrapping `bounds.ErrTooManyKeys`.
Of 290 real `Cargo.toml` and `Cargo.lock` files the largest work total is
16,919 and the widest table has 45 keys, so the limit leaves a factor of
about 1,480; it admits one table of 7,069 keys and a 50,000-package lockfile.
Lockfiles decode into a struct: the decoder tracker-checks every key inside
`[[package]]`, known field or not, so those keys are charged in full, and it
never enters a table the lock struct does not know (the v1 `[metadata]`
checksum table), so plain entries under such a header are not charged
(`cargoLockKnownTables`). Manifests decode into a map and charge every entry.
The guard stops before the decode, so the rejected file costs under 10 ms.
`ResolveModuleRowFileCandidates` does not probe the filesystem; it returns
Rust's candidate paths for direct module declarations, honors explicit
`#[path = "..."]` rows, and leaves macro-origin rows blocked. The parent parser
engine uses that helper during ParsePath to annotate module rows with
repo-bounded
`resolved_path_candidates`, `resolved_path`, and `module_resolution_status`
when the current repo root is available. Existing files outside the repo root do
not become resolved module evidence.

Arbitrary macro expansion, Cargo feature selection, cfg evaluation, workspace
feature solving, manifest-to-lockfile feature resolution, and cross-crate
semantic module resolution are still not modeled. Add package-local tests before
widening either claim.

### Regex disposition (issues #3540, #3572)

Lifetime extraction and the macro-definition name read now use tree-sitter AST
nodes instead of regex (#3572). The remaining Rust regexes either operate on the
text of an already-located AST node, validate a token, or read a macro body the
grammar deliberately leaves unparsed; none performs primary symbol extraction by
scanning raw source, so all stay documented exceptions rather than conversions:

- Lifetime fields (`lifetime_parameters`, `signature_lifetimes`,
  `return_lifetime`) read `lifetime` grammar nodes via the helpers in
  `lifetimes.go`. The grammar exposes every lifetime as a `lifetime` node (`'a`)
  under `type_parameters`, `reference_type`, `type_arguments`, `trait_bounds`,
  `where_clause`, and the `return_type` field, so the node walk reproduces the
  prior payload at byte-parity: names drop the leading apostrophe, first-seen
  order is preserved, duplicates collapse, and body lifetimes are excluded by
  skipping the `body` field range. The `rustLifetimePattern` regex is removed.
- `rustMacroDefinitionName` (`helpers.go`) reads the `macro_definition` node's
  `name` field directly. A `macro_rules!` form without a name parses as an
  `ERROR` node, not a `macro_definition`, so the name read is only reached for a
  named definition and the former `rustMacroRulesPattern` fallback (now removed)
  was dead code.
- `rustWhereClausePattern` and `rustIdentifierPattern` (`helpers.go`) split a
  node-text signature header on ` where ` and validate that a token is a bare
  identifier; the leading-attribute `strings.Split` recovers `#[...]` attributes
  from the bounded source slice immediately before an already-located node.
- `rustMacroModDeclarationPattern` and `rustMacroUseDeclarationPattern`
  (`macro_declarations.go`) read `mod`/`use` declarations from the body of a
  `macro_invocation` node. Tree-sitter leaves a macro invocation body as an
  unparsed `token_tree` (the macro is not expanded), so there are no structured
  child nodes to walk; the resulting rows are tagged
  `macro_expansion_unavailable`.

## Related Docs

See `docs/public/reference/mcp-reference.md` for the dead-code query surface that
consumes parser root evidence.
