# Ecosystem Scaling Architecture

Status: Accepted architectural direction (ADR-007). This document sets the
long-term boundaries for scaling collectors, parsers, reducers, storage writers,
and repository governance. It does not approve repository consolidation, new
`eshu-sdk` module releases, or Postgres/Neo4j schema changes on its own; each
follow-up change requires its own specification, compatibility check, and
benchmarks where applicable.

**Eshu scales to dozens of collectors, languages, and infrastructure formats
without growing core complexity proportionally by mapping integrations onto
shared canonical fact families, keeping parsing out of core, evolving reducer
extensibility in three explicit tiers, defaulting to schema-driven storage
writers, and bounding the core-maintained repository footprint.** **Every
pillar below separates what exists today from the target direction so
contributors and operators never confuse proposed work with shipped code.**

## Exists Today vs Target Direction

| Pillar | Exists today | Target direction |
| --- | --- | --- |
| 1. Canonical fact families first | `github.com/eshu-hq/eshu-sdk/factschema` defines shared canonical fact families and `github.com/eshu-hq/eshu-sdk/collector` defines the collector contract; provider API logic lives in standalone collectors. | New community and first-party collectors map onto existing canonical fact families by default (design target estimate: ~80% of common integrations need zero core reducer pull requests; this is a target estimate, not a measured metric). |
| 2. Language and IaC parsing out of core | Out-of-tree `eshu-parser` parses 20 programming languages and 9+ infrastructure formats (per `REPOSITORIES.md`, tree-sitter over `collector-sdk/v1alpha4`) and provides `eshu-parser:scip` (`scip-*` CLI ingestion consumed by `eshu-collector-git`); `eshu-collector-git` also ingests prebuilt CI `.scip` artifacts (`ESHU_SCIP_ARTIFACT_PATHS` and repo-local discovery). Core forwards SCIP config, hashes SCIP binary/artifact digests into pre-parse identities, and consumes SCIP call/symbol facts in reducer call materialization (`MethodSCIP`) and reachability. Format-specific IaC extractors still live in core `go/internal/relationships/`. | Keep all programming-language parsing and SCIP indexing/ingestion permanently out of core in `eshu-parser` and `eshu-collector-git` (target direction: 30+ languages via expanded SCIP coverage), and progressively migrate format-specific IaC parsing out of `go/internal/relationships/` into `eshu-parser`. |
| 3. Three-tier reducer extensibility | Tier 1 built-in reducers run in `go/internal/reducer/`. Tier 2 foundations exist across sibling packages in `go/internal/correlation/` (`rules`, `engine`, `model`, and `admission`), shipping 14 first-party rule packs; `tests/fixtures/correlation_dsl/` is a verification fixture suite, not a standalone user DSL runtime. Tier 3 passed Decision Gate 3: `reducer-sdk/v1alpha1`, `eshu-sdk/reducer` `v0.1.0`, the core host in `go/internal/reducer/extensionhost`, the `templates/reducer/` template, and the IAM role-chain pilot in `examples/reducers/iam-role-chain`; runtime wiring and reducer package installs are not shipped. | Keep Tier 1 for core cross-domain reduction, evolve Tier 2 into user-loadable declarative correlation rule packs over `go/internal/correlation/` (`rules`, `engine`, `model`, `admission`), and open the optional Tier 3 out-of-process `eshu-sdk/reducer` plugin boundary to operators (runtime wiring, package installs, grant issuance, signed provenance) once its GA unlock criteria are proven. |
| 4. Schema-driven Postgres and Neo4j writers | `go/internal/storage/cypher` provides `CanonicalNodeWriter` (`NewCanonicalNodeWriter` / `NewCanonicalNodeWriterWithDialect`) and `go/internal/storage/cypher/edge/writer` provides `EdgeWriter` (`NewEdgeWriter`), alongside per-domain Cypher writers and per-domain Postgres read-model tables. | Evolve `CanonicalNodeWriter` and `EdgeWriter` toward a schema-driven generic edge writer (proposed) and generic indexed fact tables as the default path for new fact families; bespoke Postgres tables or custom Cypher writers require benchmark-proven need. |
| 5. Solo-maintainable repository governance | `REPOSITORIES.md` lists 41 product repositories across `eshu-hq`, including 23 collectors and `eshu-registry`; ADR-004, `collector-extraction-policy.md` ("One Collector, One Repository"), and `eshu-ecosystem-repository-migration.md` currently govern new collectors. | Keep the core maintained footprint bounded at ~8–10 core service and contract repositories, keep one repository per collector, host third-party collectors in each publisher's GitHub organization by default, allow an optional `eshu-contrib` community organization (one repository per collector; not yet created), and use `eshu-hq/eshu-registry` (metadata-only discovery index) for discovering community collectors (collectors 24 through 100+). The policy amendment is accepted in ADR-004 and `collector-extraction-policy.md`. Registry CI now verifies entries and publishes the signed index as the `index-latest` pre-release. |

## Three-Tier Reducer Extensibility

```mermaid
flowchart LR
  Collectors["Standalone collectors & eshu-parser\ngithub.com/eshu-hq/eshu-sdk/collector"] -->|"canonical facts\n(factschema)"| Facts[("Postgres\ndurable fact store")]

  Facts --> T1["Tier 1 (exists today)\nCore reducers\ngo/internal/reducer/"]
  Facts --> T2["Tier 2 (in part -> evolving)\nDeclarative rule packs\ngo/internal/correlation/rules"]
  Facts -.->|"bounded facts in"| T3["Tier 3 (Gate 3 passed)\neshu-sdk/reducer plugin\nno SQL/Cypher handles"]

  T1 --> Admit["Core admission & ownership"]
  T2 --> Admit
  T3 -.->|"admitted write intents"| Admit

  Admit --> GraphWriters["Cypher graph writers\nCanonicalNodeWriter, EdgeWriter\n(future generic edge writer)"]
  Admit --> PgWriters["Postgres read-model writers\ngeneric fact & read-model tables"]
  GraphWriters --> Graph[("Neo4j\ncanonical graph")]
  PgWriters --> ReadModels[("Postgres\nfact & read-model tables")]
```

Core admission remains the single gatekeeper for graph mutations across all
three tiers. Neither collectors nor out-of-process reducer plugins write
directly to Neo4j or Postgres.

## The Five Pillars

### Pillar 1: Canonical Fact Families First

**Exists today.** `github.com/eshu-hq/eshu-sdk/factschema` publishes versioned
canonical fact families and `github.com/eshu-hq/eshu-sdk/collector` defines the
collector execution and emission contract. Provider-specific API clients,
pagination, rate limiting, and credential handling already live outside core in
standalone collector repositories. Core ingests versioned fact generations into
Postgres and reduces them without importing provider SDKs.

**Target direction.** New community and first-party collectors should target
existing canonical fact families first (for example, workload, cloud resource,
package, advisory, incident, or delivery evidence) rather than inventing a
provider-specific fact kind and requesting a matching core reducer. The design
target estimate is that roughly 80% of common integrations can ship with zero
core reducer pull requests; this figure is a design target estimate, not a
measured metric. New fact families remain valid when a domain genuinely lacks a
canonical representation, but they go through explicit schema review and
versioning in `github.com/eshu-hq/eshu-sdk/factschema`.

### Pillar 2: Language and IaC Parsing Out of Core

**Exists today.** Out-of-tree `eshu-parser` parses 20 programming languages and
9+ infrastructure formats (per `REPOSITORIES.md`) using tree-sitter over
`collector-sdk/v1alpha4`, and ships `eshu-parser:scip` for external `scip-*`
CLI ingestion (consumed by `eshu-collector-git`). Prebuilt CI `.scip` protobuf
artifact ingestion (repo-local discovery and `ESHU_SCIP_ARTIFACT_PATHS`) also
already ships in `eshu-collector-git`. Core does not execute SCIP indexers or
parse language ASTs; instead, core forwards SCIP runtime config and hashes SCIP
binary and artifact digests into pre-parse identities
(`githost`/`gitsatellite`/`preparse`) and consumes `function_calls_scip` and
`scip_symbol` facts in reducer code-call materialization (`MethodSCIP`) and
supply-chain reachability. Format-specific Infrastructure-as-Code (IaC)
relationship extractors still live inside core `go/internal/relationships/`,
including `argocd_document_parse.go`, `terraform_evidence.go`,
`helm_kustomize_precision.go`, `kustomize_yaml_evidence.go`,
`docker_compose_evidence.go`, `ansible_evidence.go`, and sibling files.

**Target direction.** Keep all programming-language parsing and SCIP indexing
and ingestion permanently out of core inside `eshu-parser` and
`eshu-collector-git` (target direction: expanding SCIP language coverage toward
30+ languages without adding language-specific AST dependencies to `eshu`).
Progressively migrate format-specific IaC document parsing out of core
`go/internal/relationships/` into `eshu-parser` so parsers emit normalized
structural evidence facts and core focuses strictly on cross-source evidence
correlation, admission, and graph projection.

### Pillar 3: Three-Tier Reducer Extensibility

Scaling integrations breaks down if every new source requires custom Go code in
core or if core gives plugins unrestricted database access. Eshu structures
reducer extensibility into three tiers:

- **Tier 1 — Built-in core reducers (exists today).** Core reducers under
  `go/internal/reducer/` consume canonical facts and materialize cross-domain
  graph truth (such as code calls, inheritance, workloads, supply chain, cloud
  ownership, and incidents). Integrations that emit existing canonical fact
  families get Tier 1 correlation automatically.
- **Tier 2 — Declarative correlation rule packs (exists in part -> evolving
  direction).** Core already houses the rule-pack schema, evaluation engine,
  model, and admission layers as sibling packages under
  `go/internal/correlation/` (`rules`, `engine`, `model`, and `admission`),
  shipping 14 first-party rule packs across container, IaC, CI/CD, Terraform
  config-vs-state drift, AWS cloud-runtime drift, and multi-cloud runtime
  drift. Note that `tests/fixtures/correlation_dsl/` is currently a multi-repo
  verification fixture corpus for deployable-unit correlation and delivery
  evidence, not a standalone user-authored DSL runtime. The target direction
  evolves `go/internal/correlation/` (`rules`, `engine`, `model`, `admission`)
  into user-loadable declarative rule packs so operators and contributors can
  express domain matching and admission rules without writing custom Go
  reducers.
- **Tier 3 — Out-of-process reducer plugins (Decision Gate 3 passed).** For
  reduction that declarative rules cannot express, such as a transitive
  closure, plugins speak `reducer-sdk/v1alpha1` through the
  `eshu-sdk/reducer` `v0.1.0` module. They run out of process under the core
  host in `go/internal/reducer/extensionhost` (`process` or digest-pinned
  `oci` runner), receive one claim's facts, and return graph write intents
  that core admits under three-gate `ReducerGrant` checks and writes through
  the generic writers. Plugins never receive raw Postgres SQL or Neo4j Cypher
  handles. The IAM role-chain pilot (`examples/reducers/iam-role-chain`, see
  `13758-tier3-reducer-pilot.md`) is the end-to-end proof. Not shipped yet:
  wiring the host into a reducer runtime, `componentType: reducer` package
  installs, a grant-issuing command, signed reducer provenance, and storing
  namespaced surfaces.

### Pillar 4: Schema-Driven Postgres and Neo4j Writers

**Exists today.** Core already centralizes significant write machinery in
`go/internal/storage/cypher`: `CanonicalNodeWriter`
(`NewCanonicalNodeWriter` for test/default Neo4j wiring and
`NewCanonicalNodeWriterWithDialect` for production wiring) handles phased
canonical node materialization, and `go/internal/storage/cypher/edge/writer`
provides `EdgeWriter` (`NewEdgeWriter`) for batched `UNWIND` domain edge
writes. At the same time, many cloud and domain subsystems maintain bespoke
per-domain Cypher node and edge writers (for example under
`go/internal/storage/cypher/cloud/`) and dedicated Postgres read-model tables.

**Target direction.** Make schema-driven generic node and edge writers
(evolving `CanonicalNodeWriter` and `EdgeWriter` toward a schema-driven generic
edge writer, proposed) and generic indexed Postgres fact tables the default
persistence path for new fact families. New integrations should not add bespoke
Cypher writer packages or custom Postgres tables by default. A bespoke Postgres
read-model table or custom Cypher writer is justified only when benchmark
evidence on realistic corpus shapes shows the generic path misses latency,
memory, or throughput budgets.

### Pillar 5: Solo-Maintainable Repository Governance

**Exists today.** As documented in `REPOSITORIES.md`, `eshu-hq` currently spans
41 product repositories (42 active public repositories including `.github`),
including 23 collector repositories. While splitting out core services and
collectors established clean contract boundaries (ADR-004), maintaining
separate CI workflows, dependency bumps, and releases for every collector does
not scale linearly for a small or solo maintainer team as collector count grows.

**Target direction.** Bound the core maintained footprint to roughly 8–10 core
service and contract repositories (`eshu`, `eshu-sdk`, `eshu-api`, `eshu-mcp`,
`eshu-cli`, `eshu-parser`, `eshu-workflow`, `eshu-webhook`, `eshu-deploy`, and
key companion runtimes). Keep one repository per collector everywhere.
`eshu-hq` holds core, first-party collectors, and `eshu-hq/eshu-registry`.
Third-party collectors live in each publisher's own GitHub organization by
default. An optional `eshu-contrib` community organization may host
community-maintained collectors, still one repository per collector in the
Crossplane / Argo / Prometheus style, so those repositories stay out of
`eshu-hq`. Existing policy in
`docs/internal/gates/collector-extraction-policy.md` ("One Collector, One
Repository"), `docs/internal/design/eshu-ecosystem-repository-migration.md`, and
ADR-004 keep one dedicated repository per non-default collector as the default.
The amendment recorded there and in that policy authorizes that hosting
model; moving any collector still needs a migration plan. For the long tail
of community collectors (collectors 24 through 100+), `eshu-hq/eshu-registry`
is a metadata-only discovery index so operators can discover
community collectors, rule packs, and (once the reducer package install path
ships) reducers and verify signatures, without pulling their source repositories into
`eshu-hq` maintenance. Registry CI publishes the signed index as the
`index-latest` pre-release.
Index membership is discovery-only: operators still configure explicit local
trust, grants, and revocation (see `docs/public/reference/plugin-trust-model.md`).

## Non-Goals

- **No direct database handles outside core.** Collectors, parsers, and
  Tier 3 reducer plugins never write directly to Neo4j or Postgres.
- **No immediate repository consolidation.** This decision does not merge or
  archive existing `eshu-collector-*` repositories. Each collector keeps its
  own repository. Any move between hosting organizations requires a separate
  migration plan.
- **No Tier 3 plugin for work a pack can express.** `eshu-sdk/reducer`
  shipped only after the Tier 2 migration showed a domain a pack cannot
  express (the IAM role-chain closure). New plugins carry the same burden:
  prefer Tier 1 canonical families and Tier 2 packs, and reach for an
  out-of-process plugin only when neither fits.
- **No change to the canonical graph backend.** Neo4j remains the single
  canonical deployment graph backend (ADR-001).

## Decision Gates

Each target-direction step stays gated until its concrete proof lands:

| Proposed step | Gate before implementation or cutover |
| --- | --- |
| IaC parser migration out of `go/internal/relationships/` | Fixture parity tests showing `eshu-parser` emits equivalent evidence facts with zero regression on deployable-unit and delivery correlation suites. |
| Tier 2 user-loadable correlation rule packs | Versioned rule-pack schema, strict `RulePack.Validate` bounds (priority, match limits, selectors), and positive/negative/ambiguous admission tests. |
| Tier 3 `eshu-sdk/reducer` plugin boundary | **Passed.** Written protocol specification, deterministic intent validation, replay/idempotency tests, and explicit trust/sandbox execution model, proven by the core host in `go/internal/reducer/extensionhost` and the IAM role-chain pilot (`13758-tier3-reducer-pilot.md`). Package installs, runtime wiring, and signed provenance stay behind the GA unlock criteria in `reducer-sdk-v1alpha1-spec.md`. |
| Schema-driven generic edge writer | Retract/replay contract parity with `EdgeWriter` and before/after throughput benchmarks showing no regression on the canonical edge corpus. |
| One repository per collector, optional `eshu-contrib`, and `eshu-registry` | Explicit amendment to `collector-extraction-policy.md` ("One Collector, One Repository") and ADR-004 (landed), maintainer governance sign-off, signed-manifest verification format, key-rotation and append-only revocation policy (landed in `plugin-trust-model.md`), and compatibility matrix policy tying registry entries to `eshu-sdk` major versions. `eshu-hq/eshu-registry` exists and its CI publishes the signed index as a pre-release. The optional `eshu-contrib` organization is not created. |
