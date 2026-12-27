# Dead Code Language Maturity

This page records the current language-specific maturity for
`code_quality.dead_code`. It mirrors the query package's maturity map and keeps
the long language inventory out of the main reachability spec.

For the analyzer contract, response fields, and promotion rules, see
[Dead Code Reachability Spec](dead-code-reachability-spec.md).

## Maturity States

| State | Meaning |
| --- | --- |
| `derived` | Eshu can return graph-backed candidates with some modeled roots, but exact cleanup-safe truth is not proven. |
| `derived_candidate_only` | Eshu can index the language and return candidates, but language roots are too thin for cleanup-ready answers. |
| `non_code_iac_evidence` | Eshu indexes infrastructure/configuration evidence, but `code_quality.dead_code` does not return source-code cleanup candidates for the language. |
| `unsupported_language` | The language is outside this capability's parser/indexing contract. |
| reserved `exact` | Fixture, root, reachability, backend, API, MCP, CLI, and performance gates prove cleanup-safe answers for the scope. No language is documented at this level here. |
| reserved `ambiguous_only` | Eshu can identify uncertainty but should not return actionable unused symbols for the scope. No language is documented at this level here. |

## Current Matrix

| Language | Current maturity | Modeled roots or evidence | Main exactness blockers |
| --- | --- | --- | --- |
| C | `derived` | `main`, directly included local header declarations, signal handlers, callback arguments, direct function-pointer initializer targets. | Macro expansion, conditional compilation, build-target selection, transitive include graphs, broad callback registration, dynamic symbol lookup, external linkage. |
| C# | `derived` | `Main`, constructors, overrides, same-file interface methods and implementations, derived ASP.NET controller-action roots, hosted-service callbacks, test methods, serialization callbacks. | Reflection, dependency injection, source generators, partial types, dynamic dispatch, project references, broad public API surfaces. |
| C++ | `derived` | `main`, directly included local header declarations, virtual and override methods, callback arguments, direct function-pointer initializer targets, Node native-addon entrypoints. | Macro expansion, conditional compilation, build targets, transitive includes, templates, overload resolution, broad virtual dispatch, callback registries, dynamic symbol lookup, external linkage. |
| Dart | `derived` | Top-level `main`, constructors, named constructors, `@override` methods, Flutter `build` and `createState`, public `lib/` declarations outside `lib/src/`. | Part libraries, conditional imports/exports, package exports, dynamic dispatch, Flutter route and lifecycle wiring, generated code, mirrors, broad public API surfaces. |
| Elixir | `derived` | Application `start/2`, public macros and guards, `@impl` behaviour callbacks, GenServer and Supervisor callbacks, Mix task `run/1`, protocols, Phoenix controller actions, LiveView callbacks. | Macro expansion, dynamic dispatch, behaviour callback resolution, protocol dispatch, Phoenix routes, supervision trees, Mix environment selection, broad public API surfaces. |
| Go | `derived` | `main`, `init`, Cobra registrations and signatures, stdlib HTTP registrations and signatures, controller-runtime `Reconcile`, exported non-`cmd`/`internal`/`vendor` package symbols, direct method calls, function values, generic constraints, interface implementations, type references, dependency-injection callbacks. | Broader routers, webhook and worker registrations, reflection, build tags, build-target selection, broader package-public API and plugin behavior. See Local exact certification below: in the `local_lightweight` profile only, Go scopes can promote to `exact` through `localgraph.find_dead_code` when all six per-scope exactness clauses hold. |
| Groovy | `derived_candidate_only` | Jenkinsfile pipeline entrypoints and Jenkins shared-library `vars/*.groovy` `call` methods. | Dynamic dispatch, closure delegates, Jenkins shared-library loading, pipeline DSL dynamic steps. |
| HCL | `non_code_iac_evidence` | Terraform and Terragrunt entities appear on infrastructure, repository-context, language-query, and relationship-evidence surfaces. | Terraform plan/state liveness, module/reference graph resolution, workspace and variable selection, dynamic block expansion, Terragrunt runtime includes. |
| Haskell | `derived` | `main`, module exports, exported types, typeclass methods, instance methods. | Template Haskell, CPP conditionals, Cabal component selection, implicit exports, typeclass dispatch, module reexports, FFI. |
| Java | `derived` | Main methods, constructors, overrides, Ant setters, Gradle plugin/task/DSL roots, method references, Spring roots, lifecycle callbacks, JUnit roots, Jenkins/Stapler roots, serialization hooks, literal reflection, ServiceLoader providers, Spring autoconfiguration metadata. | Broad dynamic dispatch, dependency injection, annotation processing, string-built reflection, generated code, source-set and public API surfaces. |
| JavaScript | `derived` | Next.js routes and app exports, Express/Koa/Fastify/NestJS/Hapi roots, CommonJS and package exports, package `bin`, seed and migration exports, AMQP consumers, proxy callbacks. | Dynamic imports, property dispatch, runtime plugin loading, framework discovery, package export breadth, declaration/API precision. |
| Kotlin | `derived` | Top-level `main`, constructors, interfaces, interface implementations, overrides, Gradle roots, Spring roots, lifecycle callbacks, JUnit roots. | Reflection, dependency injection, annotation processing, compiler plugins, dynamic dispatch, Gradle source sets, multiplatform targets, broad public API surfaces. |
| Perl | `derived` | Script entrypoints, package namespaces, Exporter `@EXPORT` and `@EXPORT_OK`, constructors, special blocks, `AUTOLOAD`, `DESTROY`. | Symbolic references, AUTOLOAD target resolution, `@ISA`, Moose/Moo metadata, import side effects, runtime `eval`, broad public API surfaces. |
| PHP | `derived` | Script entrypoints, constructors, magic methods, interface methods and implementations, trait methods, controller actions, ZF1 convention-dispatched actions, literal route handlers, Symfony route attributes, WordPress hook callbacks. | Dynamic dispatch, reflection, Composer/autoload surfaces, include/require resolution, broader framework routes, trait resolution, namespace aliases, broad public API surfaces. |
| Python | `derived` | `__main__`, script guards, FastAPI, Flask, Celery, Click, Typer, AWS Lambda handlers, dataclass roots, properties, dunder protocol methods, `__all__`, package `__init__.py` reexports, public base classes and members proven by parser evidence. | Dynamic imports, reflection-like dispatch, worker discovery beyond modeled decorators, framework plugins, non-export-declared public APIs. |
| Ruby | `derived` | Rails controller actions, Rails callback methods, literal method-reference targets, `method_missing` and `respond_to_missing?`, script guards. | Broader metaprogramming, autoload and constant resolution, framework route files, gem public API surfaces. |
| Rust | `derived` | Cargo entrypoints, tests, Tokio runtime/test functions, exact `pub` API items, Criterion benchmarks, direct trait implementation methods, Cargo auxiliary-target exclusions, conditional derive evidence, direct file module-resolution status, literal macro-body module/import declarations. | Arbitrary macro expansion, `cfg` and Cargo feature solving, cross-crate semantic module resolution, broad trait dispatch. |
| Scala | `derived` | `main`, objects extending `App`, traits and trait methods, same-file trait implementations, overrides, Play controller actions, Akka actor `receive`, lifecycle callbacks, JUnit methods, ScalaTest suites. | Macros, implicit and given/using resolution, dynamic dispatch, reflection, sbt source sets, framework route files, compiler plugins, broad public API surfaces. |
| SQL | `derived` | Stored routines are candidates; parser-proven trigger-to-function `EXECUTES` edges protect trigger-invoked routines. | Dynamic SQL, dialect-specific routine resolution, migration order. |
| Swift | `derived` | `main`, `@main` types, SwiftUI app types and `body`, protocol types and methods, protocol implementations, constructors, overrides, UIKit application delegate callbacks, Vapor route handlers, XCTest, Swift Testing. | Macros, conditional compilation, SwiftPM target resolution, protocol witnesses, dynamic dispatch, property wrappers, result builders, Objective-C runtime dispatch, broad public API surfaces. |
| TSX | `derived` | React and Next.js roots through the JavaScript-family parser, component exports, generated/test exclusions. | React runtime dispatch, dynamic imports, JSX component indirection, package declaration surfaces, framework loading. |
| TypeScript | `derived` | JavaScript-family framework roots plus interface method implementations, module-contract exports, static registry members, public API exports, public API reexports, public API type references. | Dynamic imports, property dispatch, declaration-surface precision, package export breadth, decorators, framework/plugin loading. |

## Framework Root-Model Coverage

The `frameworks_without_root_model` notice fires per language from producer
framework tags: a framework observed in result metadata fires the notice when
its language has a modeled set below that does not contain it. Languages
without a row are not evaluated and stay silent. This table mirrors
`deadCodeModeledFrameworks`; keep the two in lockstep.

| Language | Modeled (silence) | Observed, unmodeled (notice fires) |
| --- | --- | --- |
| Go | `chi`, `net_http` | `echo`, `fiber`, `gin` |

The row above mirrors the hosted graph query package (`deadCodeModeledFrameworks`) and is unchanged by the local path. The `local_lightweight` SQLite localgraph certifier (`go/internal/storage/localgraph/exactdeadcode`) models a wider closed Go framework set for `localgraph.find_dead_code` only: `net_http`, `chi`, `gin`, `echo`, `fiber`, `cobra`, `controller_runtime`.
| Groovy | `jenkins` | - |
| PHP | `laravel`, `slim`, `symfony`, `wordpress`, `zend_framework_1` | - |
| Python | `fastapi`, `flask` | `aiohttp`, `django`, `drf`, `tornado` |

`chi` is modeled incidentally: chi handlers are `net/http` HandlerFuncs, so
the `go.net_http_handler_signature` shape roots them without a chi-specific
kind. Frameworks with root models but no producer (`cobra` and
controller-runtime for Go; Celery, Click, and Typer for Python) must gain
their modeled-set entry in the same change that adds a producer, or the new
tags fire a false notice.

## Evidence Locations

The source of truth is split by owner:

| Evidence | Location |
| --- | --- |
| Language maturity map | `go/internal/query/codemodel/code_dead_code_language_maturity.go` |
| Response contract | `go/internal/query/codemodel/code_dead_code_analysis.go` |
| Candidate scan and incoming-edge policy | `go/internal/query/codequery/deadcode/results.go`, `go/internal/query/codequery/deadcode/candidates.go` |
| Fixture contract | `tests/fixtures/deadcode/README.md` |
| Parser support summary | [Parser Support Matrix](../languages/support-maturity.md) |

Keep per-language fixture inventories in the fixture README and parser package
tests. This page should stay at the maturity and exactness-boundary level.

## Local Exact Certification (`local_lightweight` only)

Hosted core profiles (`local_authoritative`, `local_full_stack`, `production`) stay `derived` for `code_quality.dead_code`. Only the `local_lightweight` SQLite localgraph path (`localgraph.find_dead_code`, `eshu local dead-code`) can promote a Go scope to `exact`, and only when the single fail-closed predicate `CertifyScope` (`go/internal/storage/localgraph/exactdeadcode/certify.go`) holds on all six clauses:

1. Non-empty scope (`len(F(S)) > 0`).
2. 100% of files in scope carry fresh `compiler_go` or `scip` coverage with matching `files.content_hash`.
3. Zero observed exactness blockers across all files in scope, including generated and `*_test.go` files, plus zero skipped source files (`skipped_source_file`).
4. Every non-test file in scope is a certified exact language (`go` only; any other non-test language emits `unsupported_exact_language`). Non-Go compiler frontends stay on the SCIP path deferred to PR #13413.
5. Module-wide `go_linkname` guard plus exact-grade sibling coverage when evaluating exported non-library symbols in `internal/` or `cmd/` (unexported symbols need only their own scope covered; a missing sibling yields `partial_module_scope`).
6. Untruncated output (`truncated == false`, covering the candidate-scan cap, `limit`, `offset > 0`, and the byte-budget cap).

The closed 15-blocker taxonomy is `reflect_usage`, `unsafe_usage`, `plugin_usage`, `go_linkname`, `go_embed`, `template_dispatch`, `encoding_reflection`, `cgo_usage`, `unmodeled_router`, `uncompiled_build_tag`, `typecheck_error`, `skipped_source_file`, `missing_compiler_coverage`, `unsupported_exact_language`, `partial_module_scope`. Closed-world boundary: `exact` certification assumes the queried scope does not invoke symbols through an unlisted third-party string-dispatched reflection or dynamic-invocation framework outside this closed blocker taxonomy (common Go RPC, DI, ORM, HTTP, template, and config/reflection libraries such as `net/rpc`, `connectrpc.com/connect`, `gorilla/mux`, `fasthttp`, `grpc`, `fx`, `gorm`, `sqlx`, `text/template`, `html/template`, `validator`, `mapstructure`, and `viper` are blocked explicitly).

Go roots certified in this path are `main`/`init` entrypoints, `library_public_api` exported symbols (with `internal/` and `cmd/`/`main` precision: only full-module-covered exported symbols there are exempted), the seven modeled frameworks above, external/stdlib `types.Implements` callbacks (for example `error`, `fmt.Stringer`, `http.Handler`, `json.Marshaler`), `file:<path>` package-level `var` initializer references, and Go `*_test.go` `test_only_consumers` (production-unreachable but test-reachable symbols are reported live with `test_only_consumers: true`, never as `unused`).

## Promotion Rule

Maturity is language scoped. Promoting one language to a stronger state does not
promote the full `code_quality.dead_code` capability.

Each promotion must update the query maturity map, the relevant parser and query
tests, the language page, this matrix, and the capability evidence in the same
pull request.
