<!-- docs-catalog
title: Decisions
description: Durable public architecture decisions that shape Eshu's storage, runtime boundaries, query semantics, repository layout, and privacy posture.
type: project
audience: contributor, practitioner, operator
entrypoint: false
landing: true
-->

# Architecture Decisions

This page summarizes the durable architecture decisions that shape how Eshu
stores evidence, projects graph truth, answers queries, splits repositories,
and runs inside your environment. Deeper implementation notes live in the
repository under
[docs/internal/design/](https://github.com/eshu-hq/eshu/tree/main/docs/internal/design/).

## Published Decision Records

| Decision | Choice | Status |
| --- | --- | --- |
| [ADR-001: Graph backend](#adr-001-neo4j-as-canonical-deployment-graph-backend) | Neo4j is the supported canonical deployment graph backend; the earlier embedded backend is retired and not supported. | Accepted |
| [ADR-002: Write pipeline](#adr-002-facts-first-postgres-durable-queue-before-graph-projection) | Intake commits immutable facts to Postgres and enqueues durable work; only the resolution engine projects graph truth. | Accepted |
| [ADR-003: Query contract](#adr-003-read-only-mcp-and-http-api-surfaces-with-explicit-truth-and-freshness-labels) | HTTP API and MCP expose bounded, read-only answers carrying explicit truth, provenance, and freshness labels. | Accepted |
| [ADR-004: Repository boundaries](#adr-004-satellite-repository-boundaries-for-collectors-deploy-api-and-mcp) | Core owns facts, reduction, and shared contracts; collectors, deployment assets, API, and MCP sit in focused satellite repos. Amended: one repository per collector, optional `eshu-contrib` hosting, and a signed `eshu-registry` for discovery only. | Accepted (amended) |
| [ADR-005: Privacy posture](#adr-005-self-hosted-zero-vendor-telemetry-posture) | Eshu runs self-hosted with zero vendor phone-home telemetry; operators own all metrics, traces, and logs. | Accepted |
| [ADR-006: Derived-target planning](#adr-006-core-read-side-derived-target-planning-over-workflowv1) | `eshu-derived-planner` stays a thin core read-side planner over `workflow.v1`; `eshu-workflow` owns claim/lease state and static target planning. | Accepted |
| [ADR-007: Ecosystem scaling](#adr-007-ecosystem-scaling-architecture) | Scale collectors, parsers, reducers, writers, and repositories across five boundaries without multiplying core complexity. | Accepted |

### ADR-001: Neo4j as Canonical Deployment Graph Backend

- **Context:** Eshu originally carried both an embedded graph backend and Neo4j behind a shared
  Cypher/Bolt interface. Production-scale workloads and read-latency profiling
  exposed permanent Cypher semantic divergences and concurrent write defects
  in the embedded backend compared to Neo4j.
- **Decision:** Neo4j is the supported canonical graph backend for shared and
  production deployments. Correctness contracts, Cypher compliance checks, and
  performance budgets are defined against the pinned Neo4j version. The earlier
  embedded backend is retired: it is not supported for deployment or for local
  workspace runs, and retired backend settings fail closed.
- **Consequences:** Operators get a proven transactional graph store with
  predictable query plans and operational tooling. New query and writer code
  targets standard Neo4j Cypher without maintaining backend-specific variants.
  Local workflows that want zero container setup use the `eshu-local` SQLite
  code-graph instead of an embedded graph backend.
- **Alternatives:** Maintaining full parity across two graph engines imposed
  high CI and query-rewrite costs without closing upstream semantic gaps.
- **Status:** Accepted. See [Architecture](../architecture.md),
  [Graph Backend Installation](../reference/graph-backend-operations.md#backend-selection-matrix), and
  [7331-neo4j-primary-graph-backend-decision.md](https://github.com/eshu-hq/eshu/blob/main/docs/internal/design/7331-neo4j-primary-graph-backend-decision.md).

### ADR-002: Facts-First Postgres Durable Queue Before Graph Projection

- **Context:** Direct graph writes from collectors or webhooks intertwine
  source scraping with cross-source correlation, making retries non-idempotent
  and leaving no clean way to rebuild or repair canonical graph truth after a
  bug fix or outage.
- **Decision:** Every intake surface (repository ingester, webhook listener,
  and external collectors) observes a bounded source scope, commits versioned,
  immutable fact generations into Postgres, and enqueues durable work items in
  the same transactional boundary. Only the resolution engine claims queued
  work, resolves cross-source relationships, and writes canonical graph nodes,
  edges, and read models.
- **Consequences:** Projection is retryable, inspectable, and replayable from
  durable facts. Operators can diagnose lag or dead letters in Postgres and
  rebuild the canonical graph without re-scraping upstream systems. The
  tradeoff is an extra hop between intake and graph visibility, which Eshu
  surfaces explicitly through index completeness and freshness status.
- **Alternatives:** Writing directly from collectors into Neo4j would reduce
  write hops but break deterministic replay, cross-scope ownership arbitration,
  and graph rebuilds from facts.
- **Status:** Accepted. See [Architecture](../architecture.md),
  [Reducer Guarantees](../reference/fact-schema-versioning.md#reducer-guarantees-for-collectors), and
  [Rebuild the Graph From Facts](../operate/graph-rebuild-from-facts.md).

### ADR-003: Read-Only MCP and HTTP API Surfaces With Explicit Truth and Freshness Labels

- **Context:** Engineers and AI assistants querying a context graph need to
  know whether an answer came from direct observed evidence, a high-confidence
  correlation, or a partial/stale index. Allowing arbitrary graph mutations
  from read surfaces would also bypass fact provenance and auditability.
- **Decision:** The HTTP API and MCP server expose bounded, read-only query
  surfaces (with one narrow exception: vulnerability-suppression policy writes,
  which still commit an immutable fact generation into Postgres rather than
  mutating the graph directly). Responses carry structured truth, provenance,
  truncation, and freshness metadata instead of silently omitting incomplete
  coverage.
- **Consequences:** Assistants and operators can distinguish "not found in a
  complete index" from "source is stale or truncated" and can trace answers
  back to underlying source facts. Callers must pass bounded scopes and handle
  explicit partial or stale labels rather than assuming infinite results.
- **Alternatives:** Returning bare graph rows without truth envelopes is
  simpler on the wire, but hides stale generations, truncated scans, and
  unverified correlations from human and AI consumers.
- **Status:** Accepted. See [Truth Label Protocol](../reference/truth-label-protocol.md),
  [Reading Answers](../reference/investigation-evidence-packet.md#reading-eshu-answers), and
  [MCP Reference](../reference/mcp-reference.md).

### ADR-004: Satellite Repository Boundaries for Collectors, Deploy, API, and MCP

- **Context:** Keeping every cloud collector, deployment manifest, and surface
  adapter inside one repository couples release cadences, bloats dependencies,
  and blurs which contracts are public versus internal.
- **Decision:** The core `eshu` repository owns the durable fact store,
  resolution engine, shared Go SDK contracts (`sdk/go/factschema`,
  `sdk/go/collector`, `sdk/go/apicontract`), and conformance tooling.
  Deployment stacks (`eshu-deploy`), standalone collectors, and extracted
  service surfaces live in dedicated satellite repositories that integrate only
  through versioned contracts — never by importing `go/internal/...`.
- **Consequences:** Collectors and deployment manifests release independently
  and stay small enough for operators and extension authors to inspect. Schema
  changes require explicit version discipline and compatibility shims in the
  contracts module.
- **Alternatives:** Keeping all collectors and deployment packaging monolithic
  avoids cross-repo coordination but entangles third-party SDK dependencies and
  prevents clean third-party extension boundaries.
- **Amendment (community extension governance, follows ADR-007):** One
  repository per collector is required everywhere. `eshu-hq` holds core,
  first-party collectors, and `eshu-hq/eshu-registry`. Third-party collectors
  live in each publisher's own GitHub organization by default. An optional
  `eshu-contrib` GitHub organization may host community-maintained collectors,
  still one repository per collector in the Crossplane / Argo / Prometheus
  style; that organization is not created yet. `eshu-hq/eshu-registry` is
  initialized as a metadata-only discovery index and will host a sharded,
  Cosign-signed `CommunityExtensionIndex` for `collector`, `rule-pack`, and
  `reducer` entries so community extensions can publish with no pull request
  against `eshu`. Core admits `collector` and `rule-pack` today. `reducer`
  stays reserved until the reducer package install path ships: ADR-007
  Decision Gate 3 has passed for the reducer protocol and host, not for
  installs. Index membership is
  discovery-only and never a runtime trust grant: operators keep explicit
  local trust policy, producer grants, and revocation lists, and core
  re-verifies every package at install, on readback, and before claim
  (`component enable` records activation and checks grants without re-running
  trust policy, so a revoked package never claims work). The registry will
  keep revocations as append-only tombstones and rotate index and publisher
  signing keys under a grace-window policy. Registry CI, the signed index,
  and the optional `eshu-contrib` organization are not shipped yet. No
  existing collector has moved; each move needs its own migration plan.
- **Status:** Accepted, amended for community extension governance. See
  [Collector Repository Migration Policy](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/collector-extraction-policy.md#community-registry-and-collector-hosting),
  [Plugin Trust Model](../reference/plugin-trust-model.md#community-registry-eshu-registry),
  [ADR-007](#adr-007-ecosystem-scaling-architecture),
  [SDK Compatibility](../extend/index.md#sdk-compatibility-eshu-hqeshu-sdk), and
  [eshu-ecosystem-repository-migration.md](https://github.com/eshu-hq/eshu/blob/main/docs/internal/design/eshu-ecosystem-repository-migration.md).

### ADR-005: Self-Hosted, Zero-Vendor-Telemetry Posture

- **Context:** Eshu indexes source code, infrastructure state, cloud topology,
  secrets metadata, and vulnerability findings — some of the most sensitive
  engineering data an organization holds.
- **Decision:** Eshu is built to run self-hosted inside the operator's own
  infrastructure with zero vendor phone-home telemetry, analytics beacons, or
  external license check-ins. All observability (Prometheus metrics,
  OpenTelemetry traces, structured logs, and admin status endpoints) stays
  strictly within the operator's own telemetry stack, and hosted deployments
  enforce explicit redaction and retention controls.
- **Consequences:** Organizations can deploy Eshu in restricted or air-gapped
  networks without outbound data leakage. Operators own their own monitoring
  infrastructure (for example, importing Eshu's Grafana dashboard into their
  own Prometheus/Grafana stack) and decide when to share redacted diagnostic
  reports.
- **Alternatives:** Shipping opt-out SaaS telemetry or requiring a hosted
  control plane would simplify vendor diagnostics but conflicts with Eshu's
  self-hosted security boundary.
- **Status:** Accepted. See [Why Eshu](../why-eshu.md),
  [Telemetry Reference](../reference/telemetry/index.md), and
  [Hosted Governance Posture](../operate/hosted-governance.md).

### ADR-006: Core Read-Side Derived-Target Planning Over workflow.v1

- **Context:** Some collector targets are static: configuration already names
  them. Others are derived from facts core already holds, such as
  vulnerability windows, Go reachability scopes, and scanner images. Derived
  planning needs core PostgreSQL facts, cursors, and checkpoints, while claim
  and lease state lives in `eshu-workflow` after the claim-plane split.
  Without a stated boundary, derived planning could grow shadow copies of
  workflow state inside core, or static planning could drift toward core
  reads it cannot make from its side of the boundary.
- **Decision:** `eshu-derived-planner` stays a thin core read-side planner.
  It reads core PostgreSQL facts, cursors, and checkpoints, decides which
  derived targets are due, and submits runs and work items exclusively over
  the versioned `workflow.v1` protocol. `eshu-workflow` owns claim, lease,
  fencing, and reaping state, plus static collector target planning. The
  split follows the claim-plane boundary (ADR-0001 in `eshu-workflow`): the
  two sides share zero workflow tables, and core keeps zero shadow cursor
  state for workflow-owned planning.
- **Consequences:** Derived-target logic reads the facts it plans from
  directly, with no second copy of claim state to keep consistent. Every
  submission crosses one versioned protocol, so the claim plane stays the
  single authority for leases and fencing. The cost is a network hop per
  submission and a rule contributors must respect: new derived families
  register in the planner, and new static planning belongs in
  `eshu-workflow`.
- **Alternatives:** Planning derived targets inside `eshu-workflow` would
  force core fact reads, or a fact replica, across the repository boundary.
  Planning everything in core would rebuild the claim and lease state the
  split deliberately removed.
- **Status:** Accepted. See [Architecture](../architecture.md) and the
  [eshu-derived-planner boundary](https://github.com/eshu-hq/eshu/blob/main/go/cmd/derived-planner/README.md).

### ADR-007: Ecosystem Scaling Architecture

- **Context:** Eshu already spans 40 product repositories across `eshu-hq`
  (including 23 collectors per `REPOSITORIES.md`), 20 programming languages and
  9+ infrastructure formats in `eshu-parser`, and a growing matrix of reducers,
  Cypher writers, and Postgres read models. Adding every new integration,
  language, or infrastructure format as bespoke core code and a new
  `eshu-hq`-maintained repository does not scale linearly for a small
  maintainer team.
- **Decision:** Scale the ecosystem along five explicit boundaries that
  separate what exists today from the target direction:
  1. **Canonical fact families first:** Today `github.com/eshu-hq/eshu-sdk/factschema`
     and `github.com/eshu-hq/eshu-sdk/collector` keep provider API logic in
     standalone collectors. Going forward, new collectors map onto existing
     canonical fact families by default (design target estimate: roughly 80% of
     common integrations require zero core reducer pull requests; this is a
     design target estimate, not a measured metric).
  2. **Language and IaC parsing out of core:** Today `eshu-parser` handles 20
     programming languages and 9+ infrastructure formats (tree-sitter over
     `collector-sdk/v1alpha4`) and provides `eshu-parser:scip` (`scip-*` CLI
     ingestion consumed by `eshu-collector-git`), while `eshu-collector-git`
     also ingests prebuilt CI `.scip` artifacts (`ESHU_SCIP_ARTIFACT_PATHS` and
     repo-local discovery). Core forwards SCIP config, hashes SCIP
     binary/artifact digests into pre-parse identities, and consumes SCIP
     call/symbol facts in reducer call materialization (`MethodSCIP`) and
     reachability, while format-specific IaC extractors still live in core
     `go/internal/relationships/`. Going forward, all language parsing and SCIP
     indexing/ingestion stay permanently out of core in `eshu-parser` and
     `eshu-collector-git` (target direction: 30+ languages via expanded SCIP
     coverage), and format-specific IaC parsing migrates out of
     `go/internal/relationships/` into `eshu-parser`.
  3. **Three-tier reducer extensibility:** Tier 1 (exists today) runs built-in
     reducers in `go/internal/reducer/`. Tier 2 (exists in part, evolving
     direction) builds user-loadable declarative correlation rule packs on
     sibling packages under `go/internal/correlation/` (`rules`, `engine`,
     `model`, and `admission`, shipping 13 first-party rule packs across
     container, IaC, CI/CD, Terraform drift, and cloud-runtime drift;
     `tests/fixtures/correlation_dsl/` is currently a verification fixture
     suite, not a standalone user DSL runtime). Tier 3 (Decision Gate 3
     passed) is an optional out-of-process boundary over
     `reducer-sdk/v1alpha1` and `eshu-sdk/reducer` `v0.1.0`: plugins receive
     bounded facts and return graph write intents that core admits and
     writes, with no raw SQL or Cypher handles. See the Tier 3 status below.
  4. **Schema-driven Postgres and Neo4j writers:** Today core provides
     `CanonicalNodeWriter` (`go/internal/storage/cypher`) and `EdgeWriter`
     (`go/internal/storage/cypher/edge/writer`) alongside per-domain writers
     and Postgres read-model tables. Going forward, schema-driven generic node
     and edge writers (evolving toward a proposed generic schema-driven edge
     writer) and generic indexed fact tables are the default path for new fact
     families; bespoke Postgres tables or custom Cypher writers require
     benchmark-proven need.
  5. **Solo-maintainable repository governance:** Today `eshu-hq` maintains 40
     product repositories (23 collectors), and ADR-004 plus
     `collector-extraction-policy.md` ("One Collector, One Repository") govern
     new collectors. Going forward, keep the core maintained footprint bounded
     (~8–10 core service and contract repositories), keep one repository per
     collector, host third-party collectors in each publisher's GitHub
     organization by default, allow an optional `eshu-contrib` community
     organization (one repository per collector) and a signed-manifest
     `eshu-registry` to discover community collectors (collectors 24 through
     100+) without pulling them into `eshu-hq` maintenance. The ADR-004
     amendment authorizes that hosting model. `eshu-hq/eshu-registry` is
     initialized; registry CI and the optional `eshu-contrib` organization
     are not shipped yet.
- **Consequences:** Core stays focused on durable facts, evidence correlation,
  admission, and canonical graph projection while external integrations expand
  without requiring raw database access or per-collector core PRs. The tradeoff
  is stricter contract discipline on canonical fact schemas, explicit parity
  gates when migrating IaC parsing or edge writers, and deferral of reducer
  package installs and registry tooling until their prerequisites are proven.
- **Tier 3 status (Decision Gate 3 passed):** The gate asked for four proofs.
  All four now exist:
  - A written protocol: `reducer-sdk/v1alpha1`, published as
    `eshu-sdk/reducer` `v0.1.0`.
  - Deterministic intent validation: the SDK guard and the core host's
    admission plan reject unknown fields, raw queries, secret-like values,
    undeclared surfaces, and plugin-supplied `writer_key` values.
  - Replay and idempotency: an IAM role-chain pilot
    (`examples/reducers/iam-role-chain`) reproduces its golden edge set,
    its retractions between generations, and one converged edge set after
    concurrent retries, on an in-memory graph model and on Neo4j 5.
  - Trust and sandbox: three-gate `ReducerGrant` checks, quotas, a
    `process` runner, and a digest-pinned `oci` runner with no network, a
    read-only root, no capabilities, and a non-root user.

  The [reducer template](https://github.com/eshu-hq/eshu/tree/main/templates/reducer)
  and the [Reducer Plugin Authoring](../guides/reducer-plugin-authoring.md)
  guide are shipped. Still open:
  - Wiring the host into a core reducer runtime.
  - `componentType: reducer` installs, which still fail closed in the
    package manager.
  - A grant-issuing command.
  - Signed reducer provenance.
  - Storing namespaced nodes, edges, and findings.
- **Phase 2 inventory (reducer domain migration):**
  - 13 bundled Tier-2 YAML packs now run on the shared rule-pack handler and
    generic writers: 11 AWS packs and 2 code-metadata packs (CODEOWNERS
    ownership and runtime-declaration projection).
  - The remaining candidates were audited and ruled to stay Tier 1: 5 cloud,
    Terraform state, Crossplane, and Kubernetes join domains, 3 AWS domains,
    and 12 code, documentation, and repository metadata, observability,
    incident, and SBOM domains. Each needs Postgres or graph reads, locks,
    fencing, or read-model writes outside a pack's read-facts, write-graph
    boundary.
  - `hashicorp/hcl/v2` is removed from core: relationship and Terraform-state
    code consumes structured `eshu-parser` payloads instead.
  - `eshu-hq/eshu-registry` is stood up as the metadata-only discovery index.
- **Alternatives:** Keeping all parsing, per-provider reducers, and bespoke
  writers inside core couples every integration to core releases; granting
  third-party collectors or reducers direct Postgres or Neo4j handles breaks
  replay, ownership arbitration, and retraction safety.
- **Status:** Accepted. See [Architecture](../architecture.md) and
  [ecosystem-scaling-architecture.md](https://github.com/eshu-hq/eshu/blob/main/docs/internal/design/ecosystem-scaling-architecture.md).

## Format for a New Decision Record

When a choice is expensive to reverse, write it down where the next person
will look. Keep it short and plain:

1. **Context** — what forced the choice, in a few sentences.
2. **Decision** — what we chose, in one clear statement.
3. **Consequences** — what gets easier, what gets harder, and what we
   accepted knowingly.
4. **Alternatives** — what we considered and why we did not pick it.
5. **Status** — proposed, accepted, or superseded, with a link to whatever
   replaced it.

Detailed design notes live under
[docs/internal/design/](https://github.com/eshu-hq/eshu/tree/main/docs/internal/design/)
and are named with the driving issue number (living cross-cutting contracts may
omit a numeric prefix). When a decision changes public architecture or
contracts, add an entry here and update [Architecture](../architecture.md) in
the same change.
