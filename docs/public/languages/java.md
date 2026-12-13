# Java Parser

This page describes the current Go parser and query contract for Java. Detailed
parser mechanics live in `go/internal/parser/java/README.md`.

## Parser Contract

| Field | Value |
| --- | --- |
| Language | `java` |
| Family | `language` |
| Parser | `DefaultEngine (java)` |
| Entrypoint | `go/internal/parser/java_language.go` |
| Package detail | `go/internal/parser/java/README.md` |
| Fixture repo | `tests/fixtures/ecosystems/java_comprehensive/` |
| Main parser tests | `go/internal/parser/engine_managed_oo_test.go`, `go/internal/parser/java/java_*_test.go` |
| Runtime validation | Compose-backed fixture verification; see [Local Testing](../reference/local-testing.md), plus the offline real-repo dogfood check `scripts/dogfood-java.sh` (see [Support Maturity](#support-maturity)) |

## Supported Surfaces

| Surface | Current contract |
| --- | --- |
| Source entities | Methods, constructors, classes, interfaces, enums, annotation types, local variables, fields, imports, method invocations, and object creation. |
| Call metadata | Method and constructor arity, local receiver type inference, argument counts, typed receiver variables, records, nested-class context, and same-class helper return types. |
| Annotation metadata | Applied annotations persist as first-class graph entities and remain graph-first on `code/language-query`, with content fallback when the graph is empty. |
| Dead-code roots | Parser metadata and reducer `REFERENCES` edges suppress parser-proven runtime and framework roots from cleanup candidates. |
| Gradle version catalog | `gradle/libs.versions.toml` emits one dependency row per `[libraries]` entry with `groupId:artifactId` identity, and one `gradle_plugin` row per `[plugins]` entry. A version is `resolved` only when the file spells out one exact version, either directly or through `version.ref` to a plain `[versions]` string; a rich version, a missing reference, an interpolation, or a selector (`1.+`, `latest.release`, a range, `1.0!!`, `1.0@jar`) stays `unresolved` with no value. Aliases match the way Gradle normalizes them (`-`, `_` and `.` are one separator), and an alias that collides with another in its table stays `unresolved`, because Gradle keeps only one of them. An alias written as a dotted entry (`alias.module = ...`) or a `[libraries.alias]` sub-table emits no row but still collides, and two aliases with one Gradle accessor name (`fooBar`, `foo-bar`) collide too. A construct outside the documented grammar yields no row and is counted, including a `version.ref` (dotted or table form) that is not a string or is empty, the same as `version = 123`, and a file TOML rejects, such as one that defines a key or table twice in any form, yields no rows. Rows declare a dependency without proving a build script uses it. The grammar is in `go/internal/parser/gradle/catalog/README.md`. |
| Gradle wrapper pin | `gradle/wrapper/gradle-wrapper.properties` emits one `gradle_distribution` row with the Gradle version and the `bin` or `all` distribution type, read from the archive name at the end of `distributionUrl` (`gradle-8.5-bin.zip`). A `distributionUrl` can carry `user:password@` userinfo, so the file is admitted under the `metadata` content-store policy (an empty-body row keeps the path and the source digest) and the row carries no URL, host, userinfo, query, or other property. A value outside the documented archive-name grammar, such as a repeated `distributionUrl`, a version-less `gradle-bin.zip`, or a custom archive name, yields no row and is counted in `gradle_wrapper_state.unsupported_count`. The row is not a package dependency and the package reducer ignores it. The grammar is in `go/internal/parser/gradle/wrapper/README.md`. |
| Maven POM manifest ownership and dependencies | `pom.xml` parsing (`go/internal/parser/maven`) extracts the normalized lowercase `groupId:artifactId` owner coordinate into `package_manifest` (`ecosystem: "maven"`), falling back to `<parent><groupId>` when top-level `<groupId>` is omitted and resolving file-local `<properties>` references while failing closed on missing coordinates or unresolved `${...}` placeholders (`ExtractPackageCoordinate`). Dependency rows are emitted for `<dependencies>`, `<dependencyManagement>`, and `<profiles>`. `go/internal/reducer/manifestdep` resolves declared dependencies against unique active in-tree Maven owners into repo-to-repo `DEPENDS_ON` edges (`MAVEN_MANIFEST_DEPENDENCY`, `evidence_source: "projection/manifest-dependencies"`, `source_tool: "maven"`, confidence `0.88`; #12707). `<dependencyManagement>` rows (version pins and BOM imports) are explicitly excluded from `DEPENDS_ON` projection, as are manifests under `node_modules*`, `vendor/`, or fixture directories (`test`, `tests`, `fixtures`, `testdata`, `examples`), ambiguous multi-repo owners, self-dependencies, and external coordinates. |
| Framework route entries | Literal Spring MVC/WebFlux, JAX-RS, and Micronaut route annotations emit exact `framework_semantics.<framework>.route_entries` with handler names. The shared reducer resolves each entry to a `HANDLES_ROUTE` edge, proven through the reducer's real `HANDLES_ROUTE` intent resolution and the `trace_route_callers` surface reading graph rows derived from that intent (a fake graph reader, not a materialized graph). |

Primary proof:

- `go/internal/parser/engine_managed_oo_test.go::TestDefaultEngineParsePathJava`
- `go/internal/parser/maven/owner_test.go`
- `go/internal/parser/java/java_dead_code_roots_test.go`
- `go/internal/parser/java/java_dead_code_framework_roots_test.go`
- `go/internal/parser/java/java_spring_route_semantics_test.go`
- `go/internal/parser/java/java_comprehensive_route_fixture_test.go::TestDefaultEngineParsePathJavaComprehensiveRouteFixtures`
- `go/internal/parser/java/java_reflection_test.go`
- `go/internal/reducer/code/call/java_reflection_test.go`
- `go/internal/reducer/code/call/materialization/routes_java_test.go`
- `go/internal/query/codequery/deadcode/java_roots_test.go`
- `go/internal/query/codequery/route_to_caller_java_test.go::TestHandleRouteToCallerResolvesJavaSpringHandler`

## Declared JVM versions

Admitted Maven `pom.xml` files declare Java versions through the direct
`maven.compiler.release`, `source`, `target`, and `java.version` properties.
Gradle build files declare Java toolchain `languageVersion`, literal
`sourceCompatibility`, and Kotlin `jvmToolchain` values as separate
`runtime_declaration.version` source kinds. Eshu reads literal, file-local
values without executing a build. It keeps aliases and unresolved placeholders
as such and drops credential-shaped values. `project/build.properties` supplies
an sbt launcher version under metadata-only content storage; other properties
are not retained in its parser output.

## Dead-Code Support

Java dead-code support is `derived`. Eshu suppresses parser-proven runtime
roots and uses reducer-produced `REFERENCES` edges when source or metadata
proves reachability. It does not claim whole-program exactness for broad
reflection or dependency injection.

Modeled roots and evidence include:

- JVM entrypoints: `main`, constructors, `@Override`, serialization hooks, and
  Externalizable hook signatures.
- Build and framework callbacks: Ant setters, Gradle plugin/task/DSL roots,
  Spring roots, JUnit roots, Jenkins/Stapler roots, and lifecycle callbacks.
- Java reference evidence: same-class method references, bounded literal
  reflection, ServiceLoader providers, Spring Boot AutoConfiguration imports,
  and legacy `spring.factories`.
- Overload-sensitive calls: parameter counts, argument counts, parameter types,
  class-literal argument types, typed lambda receivers, and same-class helper
  return types.

## Support Maturity

| Dimension | Status |
| --- | --- |
| Grammar routing | `supported` |
| Normalization | `supported` |
| Framework packs | Spring, Gradle, JUnit, Jenkins, Stapler, ServiceLoader, serialization, bounded reflection |
| Query surfacing | `supported` |
| Real-repo validation | `real-repo-validated` (#5399) |
| End-to-end indexing | `fixture-backed` |
| Dead-code exactness | `derived`, not cleanup-safe exact truth |

Real-Repo Validation earned `real-repo-validated` (#5399) through a committed,
offline-reproducible dogfood artifact: `scripts/dogfood-java.sh` runs the
standing `TestDogfoodJavaRealRepoSnapshot` regression test
(`go/internal/parser/java/dogfood_real_repo_test.go`) against the committed
app-shaped corpus at `tests/fixtures/dogfood/java_real_repo` (a synthetic
Spring Boot-style `src/main/java` + `src/test/java`
controller/service/model layout; no external repository or pinned SHA is
cited as provenance here, since this page never carried a specific
external-repo dogfood claim to preserve) and diffs the parser's bucket counts
against the checked-in snapshot at
`go/internal/parser/java/testdata/dogfood_real_repo_snapshot.txt`. The script
requires no network access or Docker. End-to-end indexing stays
`fixture-backed`: the corpus is not staged in `corpus_fixtures` in
`scripts/verify-golden-corpus-gate.sh` and has no B-12 attribution, so it does
not clear the `supported` bar (see
[Parser Support Matrix](support-maturity.md#grade-definitions)).

## Framework And Library Support

Supported today:

- Spring component classes, request-mapping methods, bean methods, scheduled
  methods, event listeners, and configuration properties are modeled as roots.
- Literal Spring MVC/WebFlux route annotations emit route entries only when the
  route path is source-literal and the handler is the annotated method. Class
  `@RequestMapping` literal prefixes and path variables are preserved. The
  reducer still emits `HANDLES_ROUTE` only when that handler name resolves
  exactly; ambiguous or unknown handlers are skipped.
- Literal JAX-RS `@Path` plus HTTP method annotations and Micronaut
  `@Controller` plus HTTP method annotations emit exact route entries when the
  path is source-literal and the handler is the annotated method.
- `HANDLES_ROUTE` materialization is framework-agnostic (the same reducer path
  every language uses) and is proven for Spring, JAX-RS, and Micronaut with
  positive, unknown-handler, and ambiguous-handler fixtures. Proven at parser,
  reducer, and query tiers: `TestHandleRouteToCallerResolvesJavaSpringHandler`
  parses a real Spring MVC fixture, resolves the handler through the reducer's
  real `HANDLES_ROUTE` intent resolution, and asserts `trace_route_callers`
  returns that handler from graph rows derived from the reducer's intent (a
  fake graph reader, not a materialized graph). The stages the case does not
  execute — intent-to-edge projection and the live-graph read — contain no
  per-framework code paths and are proven generically by
  `go/internal/reducer/handles_route_projection_process_test.go` (intent to
  `HANDLES_ROUTE` edge write with endpoint-presence gating),
  `go/internal/storage/cypher/edge/writer/handles_route_test.go` (edge Cypher
  dispatch), and `go/internal/query/codequery/route_to_caller_live_test.go` (live
  NornicDB read of a materialized `HANDLES_ROUTE` edge).
- Gradle plugin/task/DSL roots, JUnit tests and lifecycle methods,
  Jenkins/Stapler extension points, serialization hooks, ServiceLoader
  providers, and Spring Boot autoconfiguration metadata are modeled roots.
- Bounded literal reflection and method-reference evidence protect parser-proven
  references.
- Vulnerability reachability for Maven/Gradle findings can use Java imports and
  calls only after resolver evidence proves the dependency's package API prefix;
  this is a reachable prioritization signal, not a not-called or safe result.
- A `build.gradle` dependency declared with a Gradle selector (`1.+`,
  `latest.release`, `[1.0,2.0)`, `1.0!!`, `1.0@jar`) is `unresolved`, not an
  observed version, so package matching and alert version checks never
  compare against selector text.

Not claimed today:

- Arbitrary string-built reflection, runtime classpath scanning, generated
  code, broad dependency injection, annotation processors, and container
  behavior outside checked metadata remain exactness blockers.
- Spring composed/meta-annotations, non-literal route paths, multi-route
  expansion policy, external route configuration, runtime-discovered routes,
  generated handlers, and other JVM web frameworks are not claimed as exact
  route truth.

## Import Flags

Java import entries carry no `type_only`, `deferred`, or `inferred` flag (issue
#7344). Plain, `import static`, and on-demand (`.*`) imports are all retained,
and a static import is a compile-time dependency like any other. `import_type`
keeps the `static` spelling so a consumer can tell the forms apart. The decision
is pinned by `TestDefaultEngineParsePathJavaImportsCarryNoFlags`.

## Package Cycles

`file_import_cycles` answers Java at package level (`language=java`, issue
#7349): an import names a fully qualified class while a cycle node is a
package, so files collapse into packages. Each parsed file reports its declared
package (`package_name`, absent for default-package files); the projector stamps
it onto every `IMPORTS` edge the file emits as `source_package`, the statement
collapses edges to distinct package pairs (which keeps the flagship
repository's 34,563 file rows under the scan bound), and the cycle query
collapses packages with the same rule file cycles use. Same-package files
report as one node, a same-package edge closes nothing, and the file and module
slots carry package names. A single-type import loses its class name, an
on-demand import loses its `.*` suffix, an inner-class import
(`import com.acme.Outer.Inner`) trims to `com.acme.Outer`, and a static member
import trims to the enclosing class, which names no repository package: a cycle
closed only through such a leg is missed, conservatively. Edges from a graph
written before the mapping existed are pre-filtered by the statement and close
nothing; the key therefore reads 0 on production reads by construction. It
counts only file-level rows fed directly to the decoder, and it exists so the
trace shape stays stable across languages. It is reported as
`coverage.cycle_java_edges_missing_package`. The package identity is pinned by
`TestJavaPackageCyclesParserFlags`.

## Known Limitations

- Generic type bounds and wildcards are not captured as structured data beyond
  the receiver type leaf needed for local method-call resolution.
- Anonymous inner classes are not separately tracked.
- Lambda expressions are not individually modeled as functions.
- Dead-code does not infer arbitrary string-built reflection, container-driven
  dependency injection, runtime classpath scanning, or framework behavior that
  is not represented in source or checked metadata files.

## Parser Performance

The Java parser collapses independent full-tree tree-sitter walks into shared
passes: the Spring, JAX-RS, and Micronaut route detectors run in one
annotation walk, the declared-type-name counts are gathered during the
method-reference index walk (and classified afterward, once the counts are
complete), and the dataflow emit and interproc-effects passes share a single
traversal. This lowers the default-path full-tree walk count from 7 to 4 (and
the EmitDataflow add-on from 4 to 2) while keeping parser output byte-identical,
verified by a one-time old-vs-new `0/0` symmetric-diff over the fixture corpus
via the opt-in `JAVA_PARSE_DUMP` harness (`equivalence_dump_test.go`, a manual
differential — not a standing CI gate); standing regression protection comes
from the Java parser package tests and the B-12 golden snapshot (epic #4831,
#4838).
Contributors adding a new index builder should extend the relevant shared pass
rather than add another full-tree walk when the builder has no dependency on
another builder's completed output.
