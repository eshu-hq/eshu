# Collector Repository Migration Policy

This page defines how Eshu moves non-default collectors into independently
owned and released repositories.

The destination is settled: every non-default collector moves. The gate below
controls when a collector cuts over and when its old in-tree implementation can
be removed.

Collectors observe source truth and emit versioned facts. Eshu core owns fact
admission, canonical identity, projection, persistence, recovery, graph truth,
and retraction.

## Target Boundary

Each collector repository contains one source collector, its private source
client, fixtures, conformance tests, build, release, security response, and
operator documentation. That one-repository rule holds in `eshu-hq`, in a
publisher's own GitHub organization, and in the optional `eshu-contrib`
community organization (see
[Community Registry and Collector Hosting](#community-registry-and-collector-hosting)).

Collector repositories depend only on published contracts. They never receive
Postgres, graph, queue, lease, reducer, API, MCP, or workflow implementation
handles. They submit a bounded result containing validated facts and an explicit
outcome.

The default Git collector, repository discovery, parser, and reducer core remain
in `eshu`. Public collector and fact-schema contracts move to independently
versioned modules in `eshu-sdk`.

The internal design
`docs/internal/design/eshu-ecosystem-repository-migration.md` records the
complete repository map.

## One Collector, One Repository

Each non-default collector has its own destination repository. Provider source
clients, collection logic, and private helpers move with that collector.
Provider-specific parsing, reduction, and canonical projection remain with the
core owner. Shared public fact shapes belong to the fact-schema module.

New non-default collectors start in their destination repository. They are
never staged in `eshu` as temporary implementations.

Package nesting inside the current tree is preparation only. A directory level
does not create a repository, service, public API, or permission to share a
database.

A standalone single-collector repository stays the default and the model every
row in this policy assumes. The next section records where those repositories
may live and adds a discovery-only community registry (`eshu-registry`).
Hosting location does not change where a collector is staged, who owns the
core contracts, or what grants a collector runtime authority. Every collector
keeps its own repository.

## Community Registry and Collector Hosting

This amendment is recorded in ADR-004 and builds on ADR-007
(`docs/internal/design/ecosystem-scaling-architecture.md`). It lets the
collector count grow past what one maintainer can release repository by
repository, without opening a core pull request for each new extension.

### Repository models

One repository per collector is required everywhere.

| Host | What it holds | When to use it |
| --- | --- | --- |
| Standalone collector repository | One collector, its source client, fixtures, conformance tests, build, and release. | Default. Required for any collector whose maintainers want an independent release and security response. |
| `eshu-hq` | Core, first-party collector repositories (one collector each), and `eshu-hq/eshu-registry`. | First-party collectors that `eshu-hq` maintains. |
| Publisher GitHub organization | One third-party collector repository. | Default for third-party collectors. |
| `eshu-contrib` (optional organization) | Community-maintained collector repositories, one collector per repository, in the Crossplane / Argo / Prometheus style. | Optional host for community-maintained collectors that should stay out of `eshu-hq`. The organization is not created yet. Each collector still gets its own repository, and new work that belongs in `eshu` is never staged here. |
| `eshu-registry` | Metadata about published extensions. No extension source code, no binaries, no credentials. | Every extension a community publisher wants operators to discover, regardless of which organization hosts its source repository. |

Rules for every collector repository, including those in `eshu-contrib`:

- Each collector stays a separate component: its own `metadata.id`, version,
  `compatibleCore` range, digest-pinned artifact, signature, and provenance.
  Hosting organization never shares a release, a signature, or a trust
  decision.
- Every Extraction Criteria row below applies to each collector
  individually. Organization membership is not evidence for any row.
- Collectors receive the same handles a standalone collector
  receives: none. They never get Postgres, graph, queue, lease, reducer, API,
  MCP, or workflow implementation handles.
- Moving an existing standalone collector between hosting organizations needs
  its own migration plan and rollback rehearsal, following Cutover and
  Rollback. Existing `eshu-collector-*` repositories stay in place until that
  plan lands.
- New collectors still start outside `eshu`. The hosting organization is the
  destination repository, and `eshu` is not a temporary implementation
  location.

### `eshu-registry`

`eshu-hq/eshu-registry` is initialized as the host of the planned
`CommunityExtensionIndex`
(`apiVersion: eshu.dev/community-extension-index/v1alpha1`) as sharded
entry files, one per publisher, component ID, and version. Its CI is planned
to compile the entries deterministically into a single Cosign-signed
index document published as a release bundle. The
[Plugin Trust Model](../../public/reference/plugin-trust-model.md#community-registry-eshu-registry)
names the file layout.

The bullets below are the registry contract that `eshu-registry` CI must
enforce once it ships. The repository exists and currently holds a license
and README. Sharded entries, the signed release bundle, and registry CI are
still follow-up work (see
[Status of this amendment](#status-of-this-amendment)); only the offline
`eshu-admin component index verify` verifier is live today.

- **Extension types.** The registry namespace covers `collector`, `rule-pack`,
  and `reducer` entries. Core admits `collector` and `rule-pack` today.
  `reducer` stays reserved: `eshu-admin component index verify` reports
  `reserved_component_type` until the reducer package install path ships, so
  the registry cannot publish a reducer entry before then. ADR-007 Decision
  Gate 3 has passed for the reducer protocol and host, not for installs.
- **Zero core pull requests.** Once it ships, a submission is one pull
  request against `eshu-registry`. It needs no change in `eshu`, and no `eshu`
  maintainer merges it. The registry's maintainers review the submission.
- **Pull-request-only gates.** Once it ships, registry CI runs the same
  verifier core ships (`eshu-admin component index verify`), Cosign signature
  and SLSA provenance checks against the `eshu.component.*` annotations, the
  SDK conformance suite for the entry's type against its declared
  `compatibleCore` range, and duplicate component ID, fact-kind, and namespace
  collision checks across the whole registry. The shipped verifier covers
  only a narrower slice of the collision checks: `duplicate_component_id` and
  `duplicate_fact_kind` within one index file (allowing distinct `eshu-hq`
  `first-party` entries to share emitted fact kinds while still rejecting
  within-entry duplicates and any collision involving a non-first-party entry),
  and `ungranted_namespace`,
  which checks only that a rule-pack component ID sits in its publisher's
  namespace. Registry-wide collision checks are part of the planned CI.
- **Derived badges only.** Once registry CI ships, it derives compatibility
  badges from entry metadata and check results, and a submission cannot supply
  its own badge. Today the shipped verifier instead requires each entry to
  carry `compatibilityBadge` fields (`missing_compatibility_badge` when
  omitted).
- **Append-only revocation.** Once registry CI and the tombstone layout
  ship, a revoked version stays in the registry as a tombstone, and nothing
  deletes or rewrites a historical entry.
- **Key rotation.** Index and publisher signing keys will rotate under the
  policy in [Plugin Trust Model](../../public/reference/plugin-trust-model.md#signing-key-rotation).

Registry contents are reviewed metadata, not source of truth for trust. The
registry repository may grow its own contributor rules, but it may not loosen
any rule in this section.

### Index membership is discovery-only

Appearing in the index, carrying a `verified` or `first-party` channel, or
holding an `installable` badge never grants runtime trust. It does not install,
enable, or authorize a collector, rule pack, or reducer, and it does not issue
a producer grant or widen an allowlist.

Operators keep explicit control:

- Local trust stays operator-configured: `disabled` by default, then
  `allowlist` or `strict` with explicit component IDs, publishers, and (for
  strict mode) a Sigstore certificate identity and OIDC issuer.
- Core-owned fact kinds still need an operator-issued producer grant from
  `eshu-admin component grant`.
- Local and hosted runtimes re-verify every package at install, on readback,
  and before claim (`component enable` records activation and checks producer
  grants without re-running the trust policy). A revoked entry, a digest
  mismatch, or an incompatible core range fails closed at install and before
  claim even if the index still lists the package.

A change that lets index state substitute for any of these checks is a trust
change. It needs its own design, an ADR-004 amendment, and arbiter review.

### Status of this amendment

| Piece | State |
| --- | --- |
| Index verifier, `collector` and `rule-pack` entries, reserved `reducer` type | Shipped in `eshu` (`go/internal/collector/discovery/component`, `eshu-admin component index verify`). |
| Cosign signature and SLSA attestation checks for a single artifact | Shipped in strict trust mode (`go/internal/workflow/component`). |
| `eshu-registry` repository | Initialized at `eshu-hq/eshu-registry` (license and README). |
| Sharded entries, signed release bundle, registry CI | Designed here; follow-up work. |
| Signature verification of the compiled index file by the CLI | Not shipped. `index verify` checks metadata offline and does not verify a signature on the index file. |
| `eshu-contrib` organization | Optional; not created. If created, it hosts one repository per collector. No collector has moved. |

## Extraction Criteria

A collector can enter `ready_for_cutover` only when every applicable row is
proven.

| Criterion | Required evidence |
| --- | --- |
| Source boundary | The collector imports only external source dependencies and published Eshu contracts. |
| Fact contract | Every emitted kind, schema, stable key, confidence, provenance field, redaction rule, and downstream consumer is documented. |
| Producer authority | The first-party producer identity and allowed fact kinds are explicit, versioned, revocable, and rejected when invalid. |
| Scope and generation | Durable source scope and generation support retry, replay, stale input, idempotency, and out-of-order delivery. |
| Runtime safety | Claims are bounded; credentials are read-only where possible; retries, cancellation, dead letters, and partial failures are deterministic. |
| Trust and release | Artifact identity, publisher, compatible core range, immutable digest, revocation, vulnerability response, and ownership are recorded. |
| Truth proof | Fixtures agree with reducer, graph, API, and MCP truth before support is claimed. |
| Typed payload schemas | Every fact kind the family emits has a registered typed payload schema, so an extracted producer's payloads validate fail-closed. |
| Operations | Health, readiness, metrics, traces, structured logs, status, resource bounds, and operator procedures are proven. |
| Rollback | Authority can return to the prior supported producer without duplicate authority, lost facts, or an ambiguous generation. |

Passing manifest validation or fixture conformance is necessary but not
sufficient. It proves a package and result shape, not production graph truth or
operational safety.

## Migration States

The target roadmap vocabulary is:

| State | Meaning |
| --- | --- |
| `core_by_design` | The default Git collector. It remains in `eshu`. |
| `planned` | Destination and owner are assigned. |
| `contract_blocked` | A named SDK, schema, authorization, state, or compatibility contract blocks cutover. |
| `ready_for_cutover` | Repository, release, parity, operational, and rollback proof pass. |
| `external` | Production uses the external repository and the old implementation has been removed. |

The current `eshu component extraction-readiness` command still reports its
legacy advisory classifications: `keep_in_tree`, `extraction_candidate`,
`blocked`, and `external_ready`. Until its wire contract is deliberately
updated, read them as diagnostics rather than the ecosystem migration state.
Do not claim the target state names are live CLI output.

The migration mapping is:

| Current diagnostic | Roadmap interpretation |
| --- | --- |
| `keep_in_tree` | Historical policy result; Git maps to `core_by_design`, while every other collector remains scheduled to move. |
| `extraction_candidate` | Usually `planned`; proof may satisfy some cutover rows. |
| `blocked` | `contract_blocked` when the diagnostic names the missing contract. |
| `external_ready` | At most `ready_for_cutover` until deployed cutover and in-tree removal prove `external`. |

Changing the diagnostic vocabulary requires a separate CLI/API contract change
with compatibility tests and documentation updates.

## First-Party Producer Delegation

An extracted first-party collector can emit a core-owned fact kind only through
explicit producer delegation.

Admission validates:

- producer identity and source scope;
- allowed fact kinds and schema versions;
- stable key, generation, and payload bounds;
- confidence, citation, and provenance requirements; and
- redaction and secret-handling policy.

Delegation does not transfer canonical ownership. Collectors cannot write graph
edges, choose incompatible canonical identities, mutate queues, or access core
storage. Authorization must fail closed when it is missing, expired, revoked,
or does not cover the submitted kind.

## Claim and Result Contract

The public collector SDK boundary is a bounded exchange:

1. The host supplies a claim identifier, source scope, configuration, supported
   contract versions, deadline, and permitted work.
2. The collector reads the external source and returns facts plus a typed
   outcome.
3. The host authenticates the producer and validates size, schema, identity,
   generation, redaction, and compatibility.
4. Eshu core owns admission, persistence, reducer queue transitions, and
   projection. Workflow claim transitions remain owned by `eshu-workflow`.

The contract must distinguish successful empty collection, retryable source
failure, permanent rejection, cancellation, partial source visibility, and an
ambiguous transport result. Duplicate delivery must be safe.

## Compatibility

Every collector repository tests a declared matrix of collector SDK,
fact-schema, and Eshu core versions. At minimum it covers the newest collector
against the oldest supported core and the oldest supported collector against
the newest core.

A schema release cannot silently change stable keys, source scope, generation
meaning, redaction, or downstream materialization. Breaking changes require a
new version and an overlap or migration plan.

## Cutover and Rollback

Production cutover follows #4047.

Before cutover:

- the external artifact and exact configuration are recorded;
- in-tree and external outputs are compared on the same representative inputs;
- core graph and read truth agree;
- operator dashboards and alerts identify the producer version; and
- rollback has been rehearsed.

During cutover, only one producer may hold authority for a source scope and
generation. Stop new claims, drain or expire in-flight leases, switch producer
authority, and verify accepted facts before removing the old implementation.

Rollback reverses the authority transition, restores the last supported
producer, replays from the last committed generation, and verifies exact fact,
projection, graph, and read truth.

The [collector cutover truth checks](https://github.com/eshu-hq/eshu/blob/main/docs/internal/runbooks/collector-cutover-truth-checks.md)
record how to prove that only one producer holds authority for a source
scope and the read-truth queries to compare per fact family. The
[satellite collector cutover runbook](https://github.com/eshu-hq/eshu/blob/main/docs/internal/satellite-cutover-runbook.md)
covers the producer-authority sequence for a satellite cutover (the in-tree
rollback helper script was retired in `#13372` once in-tree cloud collectors
were removed).

## Extraction Readiness Diagnostics

The existing component diagnostic is advisory. It never moves code, changes
authority, disables an in-tree collector, or changes runtime behavior.

Read it with:

```bash
eshu component extraction-readiness
eshu component extraction-readiness pagerduty
eshu component extraction-readiness jira --verbose --json
```

Its result is evidence for the migration issue, not the cutover itself. Missing
criteria fail closed and are reported as blockers.

## PagerDuty Reference Path

<!-- capability-state: id=component_extensions.diagnostics state=ga issue=2700 -->
<!-- capability-state: id=component_extensions.inventory state=ga issue=2700 -->

PagerDuty is the completed reference proof for the out-of-tree execution
boundary. A trusted component package uses `collector-sdk/v1alpha1`, receives no
core handles, claims bounded work through the component-extension host, and
returns validated facts through the normal claimed-service boundary.

The proof covers packaging, trust, claim execution, result validation, fixture
parity, Compose execution, redaction, and operator evidence.

| Stage | State | Proof |
| --- | --- | --- |
| Reference package | Complete | `examples/collector-extensions/pagerduty/manifest.yaml` |
| Trust boundary | Complete | `go/internal/runtime` Helm contract tests and [Plugin Trust Model](../../public/reference/plugin-trust-model.md) |
| Claim-capable execution | Complete | `go/cmd/collector-component-extension` and `go/internal/collector/extensionhost` |
| Fact-shape parity | Complete for the example contract | Satellite CI and extraction verification records |
| Remote Compose proof | Complete | `eshu-deploy` compose/docker-compose.component-extension-pagerduty.yaml and `scripts/verify/remote-e2e-pagerduty-component-extension.sh` |
| Private-data proof | Complete | Remote proof redaction canary and reference component redaction test |
| Operator evidence | Complete | `specs/remote-validation-proofs.v1.yaml` (`prod-component-extension-inventory` and `prod-component-extension-diagnostics`); health, readiness, metrics, logs, and status endpoints. |
| Production reducer/read truth | In-tree only | `go/internal/reducer/incident/routing_evidence_rows.go`, `go/internal/storage/cypher/edge/writer/incident/routing.go`, and `eshu-api` go/internal/query/incident_context_routing.go. |

The two capability-state markers above are backed by the named production
validation artifacts. The diagnostics artifact records a live authenticated
`GET /api/v0/component-extensions/{id}/diagnostics` response with trust,
policy, scheduler, read-model, and conformance state. The inventory artifact
records the matching deployed registry readback.

The reference package emits namespaced example facts such as
`dev.eshu.examples.pagerduty.*`. Those facts are not interchangeable with the
core `incident_routing.*` and `incident.record` kinds. The reducer, graph
writer, API, and MCP paths do not consume the example kinds.

Therefore the boundary proof does not mean PagerDuty has cut over. Disabling the
in-tree collector today would commit evidence that the incident-routing read
path skips. First-party producer delegation and production-kind compatibility
must land before that cutover.

The Helm component-extension path is also default-off. Enabling it remains an
explicit operator action. Broader live PagerDuty configuration coverage and
alert-route comparison remain follow-up work.

See [PagerDuty Evidence Contract](../../public/reference/pagerduty-evidence.md) for the detailed proof.

## Verification Gates

Use the smallest gate that proves the touched boundary.

| Change | Required gate |
| --- | --- |
| Policy or docs only | Strict MkDocs build, collector-authoring gate when guidance changes, package-doc gate, `git diff --check`, and sensitive-string scan. |
| SDK or schema contract | SDK tests, schema compatibility, component inspect/verify/conform tests, and package-doc gate. |
| Producer delegation | Admission tests for identity, allowlists, revocation, schema, scope, retries, duplicates, and stale generations. |
| Extension host or worker | Focused host, workflow, retry, cancellation, identity-mismatch, status, and resource-bound tests. |
| Collector cutover | Fixture conformance, deployed proof, reducer/graph/API/MCP truth, performance evidence, operations evidence, and rollback rehearsal. |

## Related Docs

- `docs/internal/design/eshu-ecosystem-repository-migration.md`
- [Community Extension Authoring](../../public/extend/community-extension-authoring.md)
- [Collector Authoring](../../public/guides/collector-authoring.md)
- [Component Package Manager](../../public/reference/component-package-manager.md)
- [PagerDuty Evidence Contract](../../public/reference/pagerduty-evidence.md)
- [Plugin Trust Model](../../public/reference/plugin-trust-model.md)
- [Ecosystem Scaling Architecture](../design/ecosystem-scaling-architecture.md)
- [Architecture Decisions](../../public/decisions/index.md) (ADR-004 and ADR-007)
- [Local Testing](../../public/reference/local-testing.md)
