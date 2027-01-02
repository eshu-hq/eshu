# Plugin Trust Model and Component Producer Grants

This document defines the trust, provenance, revocation, and core-fact producer-grant rules for optional Eshu components and OCI-packaged collector plugins.

## Trust Model and Activation Modes

Before activating a plugin, Eshu verifies artifact identity, artifact provenance, fact-schema compatibility, and operator allowlist/revocation policy. Installing a component into the local registry does not activate it or enable claim-capable execution.

- **`disabled`:** Plugins are ignored (default for `verify` and `install`).
- **`allowlist`:** Only explicitly approved component IDs and publishers may load.
- **`strict`:** Allowlist plus Cosign OCI signature and `slsaprovenance1` attestation verification with operator-configured Sigstore certificate identity and OIDC issuer (separate from manifest `metadata.publisher`). Required signature annotations bind component ID, publisher, version, compatible core range, SDK protocol, runtime adapter, collector kinds, emitted fact kinds, schema versions, source-confidence values, reducer phases, and telemetry prefix. Missing signatures, digest mismatches, revoked IDs/publishers, or incompatible core ranges fail closed.

### Publication Policy

Community index publication is a maintainer-reviewed discovery signal, never a runtime trust grant. Rule-pack index entries follow the same rule: a verified listing does not install, enable, or authorize graph writes. Eligibility requires digest-pinned signed artifacts, bound provenance, declared capabilities (egress, credential-reference classes, resource limits, adapter, scope class), credential handles only (no secret values or private endpoints), non-colliding namespaced fact kinds (or explicit core producer grants), declared provenance-only vs. core consumer contracts, and explicit revocation state. The offline community index verifier (`eshu-admin component index verify`) checks metadata only; local and hosted runtimes always re-verify before install, on readback, and before claiming (`component enable` records activation and checks producer grants without re-running the trust policy).

### Community Registry (`eshu-registry`)

`eshu-hq/eshu-registry` is the initialized public home of the planned community extension index. The repository currently holds a license and README. Publishers will submit one entry file per version, and registry CI will compile the entries into a single signed document.

**Status: repository initialized; index, signing, and CI not yet shipped.** The sharded entry layout, the compile step, Cosign signing of the compiled index, and the pull-request CI described below are not live yet (see ADR-004 in [Architecture Decisions](../decisions/index.md)). What ships today is the offline verifier: `eshu-admin component index verify` reads one local YAML or JSON index file and checks entry metadata. It does not compile shards, does not derive badges, and does not verify any signature on the index file.

```text
entries/<publisher>/<id>/<version>.yaml   one reviewed entry per published version
        |  deterministic compile (sorted, no timestamps in the body)
        v
community-extension-index.yaml            kind: CommunityExtensionIndex
        |  Cosign signature over the exact bytes
        v
release bundle                            index + signature + verification material
```

- **Entry shape.** Each entry file is one element of `entries` in `eshu.dev/community-extension-index/v1alpha1`, the shape `eshu-admin component index verify` validates. The verifier requires `componentId`, `publisher`, `version`, `lifecycleChannel`, `manifestDigest`, `compatibleCore`, `componentType`, digest-pinned `artifacts`, `telemetry.metricsPrefix`, `source.repository`, `conformance`, `publication.status`, `compatibilityBadge`, and `review.pr`, plus `provenance` (required for `published` entries and whenever `provenance.required` is set), `collectorKinds`, `emittedFacts`, and `consumerContracts` for collectors, and `consumedFacts` and `emittedGraph` for rule packs. `revocation` and `installable` carry the revoked state. See the [Component Package Manager](component-package-manager.md#community-extension-index) reference for the verifier behavior.
- **Types.** The registry namespace covers `collector`, `rule-pack`, and `reducer`. Core admits `collector` and `rule-pack`. `reducer` is reserved, and the verifier reports `reserved_component_type` until the reducer package install path ships. The Tier-3 decision gate has passed for the reducer protocol and host, not for installs (see [Architecture Decisions](../decisions/index.md#adr-007-ecosystem-scaling-architecture) and [Reducer Plugin Authoring](../guides/reducer-plugin-authoring.md)).
- **Determinism (planned).** The same entry files will always compile to the same bytes, so a reviewer or operator can rebuild the index and compare digests before trusting a signature.
- **Badges are derived (planned).** Once registry CI ships, it will write the `compatibilityBadge` block from check results, and a submitted badge value that disagrees with the derived value will fail the pull request. Until then, the shipped verifier works the other way: it requires every submitted entry to carry the `compatibilityBadge` fields and reports `missing_compatibility_badge` when any are omitted or inconsistent with the entry.
- **Not a package host.** The registry holds metadata and digests. Artifacts stay in the publisher's OCI registry and are referenced by digest.

Once the registry ships, the compiled index file will be signed, but `eshu-admin component index verify` does not verify an index signature today; it validates entry metadata from a single local file offline. When a signed release bundle exists, verify its signature with Cosign against a pinned key before you read the index.

### Signing Key Rotation

Two kinds of signing identity are in play, and neither is learned from the index itself. The index key rotation below is a planned procedure that takes effect once the registry signs a release bundle; no signed index exists today.

| Identity | What it signs | How a verifier pins it |
| --- | --- | --- |
| Index signing key | The compiled `community-extension-index.yaml` release bundle. | The consumer pins the public key (or certificate identity and OIDC issuer) out of band. |
| Publisher signing identity | Each digest-pinned artifact and its SLSA attestation. | In `strict` mode the operator sets `--provenance-certificate-identity` and `--provenance-oidc-issuer` (flag-only on `eshu-admin`) or, for workers and other runtimes, the `ESHU_COMPONENT_PROVENANCE_*` variables. This is separate from manifest `metadata.publisher`. |

**Planned rotation of the index key.**

1. The registry publishes the new public key or identity in release notes, at least one full grace window before the old key stops signing.
2. Grace window: 30 days. Every release bundle in the window carries two signatures, one from the old key and one from the new key.
3. A verifier that pins either key accepts the bundle. A verifier that pins both accepts a bundle with either signature. A bundle where no pinned key verifies fails closed.
4. When the window ends, the registry stops signing with the old key. A verifier still pinned only to the old key now fails closed; it never falls back to an unsigned or unpinned read.

**Planned rotation of a publisher identity** is an explicit trust transfer, never silent key replacement.

1. The publisher opens a registry pull request that records the old and new identities. Where the old identity is still controlled, the record is signed by it.
2. Maintainers review the record. The review confirms the publisher still controls the source repository and the new identity.
3. Versions released during the same 30-day grace window may be signed by either identity. An entry whose signing identity changes without a rotation record fails CI and is badged `blocked`.
4. The registry record does not change any operator policy. Each operator adds the new certificate identity to their own strict-mode settings. Until they do, new versions fail `provenance_invalid`.

**Compromise** skips the grace window. The registry retires the affected key immediately and publishes a bundle signed only by the replacement key. For a publisher identity, it adds tombstones for every version signed since the suspected compromise (see below). Operators re-pin out of band; a rotation notice inside an index signed by a compromised key proves nothing.

| Situation | Verifier result |
| --- | --- |
| Bundle signed by a pinned key | Accept for discovery. |
| Bundle signed by an unpinned key only | Fail closed. |
| Bundle with old and new signatures during a grace window | Accept if either key is pinned. |
| Artifact signed by an identity that differs from the configured certificate identity | `provenance_invalid`; fail closed. |
| Rotation record present, operator has not pinned the new identity | `provenance_invalid`; fail closed. |

### Append-Only Revocation Tombstones

The registry tombstone layout and schema below are planned and take effect once registry CI and that layout ship; the initialized `eshu-hq/eshu-registry` repository has no tombstone records today.

Under that design, revoking an extension version adds a record and never deletes or rewrites one. The registry will keep every historical entry, including revoked versions, so a digest that was once published can always be looked up and shown as revoked.

A tombstone will be stored as a separate record under `tombstones/<publisher>/<id>/` with these fields:

| Field | Meaning |
| --- | --- |
| `scope` | `version`, `component`, or `publisher`. `component` and `publisher` match the granularity of the local revoke lists. |
| `publisher`, `componentId`, `version` | The revoked target. `componentId` and `version` are omitted for wider scopes. |
| `reasonCode` | A closed code such as `key_compromise`, `malicious_behavior`, `vulnerability`, or `policy_violation`. |
| `reason` | A short public explanation. Never contains credentials, private endpoints, or reporter details. |
| `revokedAt` | RFC 3339 time the revocation takes effect, set by the approving maintainer. |
| `review.pr` | The maintainer review that approved the tombstone. |

Once registry CI ships, it will enforce the append-only rule:

- A pull request cannot modify or delete a merged entry or tombstone file.
- A tombstone cannot be lifted. To restore service, the publisher ships a new version under a new entry.
- A later tombstone can widen scope or add detail. It cannot narrow an existing one.
- The compile step sets `revocation.revoked` and `revocation.reason` on each matching compiled entry, forces `installable: false`, and derives the `revoked` badge. An entry marked revoked and installable fails verification with `revoked_installable`.

**Runtime enforcement stays local and fails closed.** A revoked component ID or publisher returns `revoked_package` before any allowlist, compatible-core, or provenance check runs, so revocation overrides an allowlist, an installed state, an enabled instance, index membership, and a prior successful verification. Operators feed the tombstone targets into `--revoke-id` and `--revoke-publisher` or the matching `ESHU_COMPONENT_REVOKE_*` variables. Eshu does not import tombstones from the index automatically, and the local revoke lists match component ID and publisher, not a single version. A version-scoped tombstone therefore changes the index and its badge, and an operator who needs to block one version today revokes the component ID.

### Compatibility Badges

Badges are designed to be machine-derived from entry metadata and registry CI results, never hand-authored from README prose. Automatic derivation, including the `blocked` and `unsupported_runtime` badges, takes effect only once `eshu-registry` CI ships. Today the shipped `eshu-admin component index verify` requires every submitted entry to carry `compatibilityBadge` fields and reports `missing_compatibility_badge` when they are omitted, so badges are submitted metadata the verifier checks, not values it computes.

| Badge | Derived when | Shipped signal it maps to |
| --- | --- | --- |
| `installable` | The entry passes the verifier, is `published`, has signed and verified provenance, a passed conformance proof, and is not revoked. | `compatibilityBadge.policyResult: installable` |
| `missing_proof` | Signature, provenance, or conformance evidence is pending, absent, or failed. | `compatibilityBadge.policyResult: missing_proof`; verifier codes `missing_provenance_signature`, `missing_conformance_proof`, `failed_conformance_proof`, `missing_compatibility_badge` |
| `revoked` | A tombstone matches the entry. | `compatibilityBadge.policyResult: revoked`; `revocation.revoked`; `revoked_package`; readback state `revoked` |
| `incompatible` | The entry's `compatibleCore` range excludes a core version in its declared test matrix. | `incompatible_core`; readback state `incompatible` |
| `unsupported_runtime` | The entry declares an SDK protocol, runtime adapter, or `componentType` the running core does not admit. | Manifest runtime validation (`collector-sdk/v1alpha1` through `v1alpha4`; adapters `oci` and `process`); `reserved_component_type` |
| `blocked` | Any other verifier issue or registry check failure, such as a mutable tag, a namespace or fact-kind collision, or a signing-identity change without a rotation record. | Any issue in the `index verify` report; `fact_kind_collision`; `provenance_invalid` |

When more than one badge applies, planned registry CI will report the first that matches this order: `revoked`, `unsupported_runtime`, `incompatible`, `blocked`, `missing_proof`, `installable`.

Only `installable`, `missing_proof`, and `revoked` exist as `policyResult` values in the verifier today (revoked entries require `installable: false` and `policyResult: revoked`; non-revoked published entries require `policyResult: installable`). The other three are planned derivations for registry CI from the signals in the right-hand column, and `index verify` does not emit them by name.

### Discovery Versus Runtime Trust

Index membership is discovery-only for every extension type: `collector`, `rule-pack`, and `reducer`. A listing, a lifecycle channel (`experimental`, `community-maintained`, `verified`, `first-party`), a published status, or an `installable` badge never installs, enables, or authorizes anything.

| Extension type | What the index may say | What only the operator's local policy grants |
| --- | --- | --- |
| `collector` | Emitted fact kinds, schema versions, reducer phases, digest-pinned artifacts. | Allowlist or strict trust, activation, claims, and any producer grant for a core-owned fact kind. |
| `rule-pack` | Consumed fact kinds, emitted graph intents, a `correlation-dsl` conformance proof. | Allowlist or strict trust and activation. Graph writes still pass core admission. |
| `reducer` | Nothing admitted. The type is reserved and rejected. | Nothing through the index. The core reducer extension host checks operator-recorded `ReducerGrant` rows, but no shipped runtime wires it yet. |

Core re-verifies identity, digest, provenance, revocation, and compatible core at install, on `component list` and diagnostics readback, and again in the worker before claim; `component enable` records the activation and checks producer grants without re-running the trust policy, so a revoked or incompatible component can be enabled but cannot claim work. Strict mode checks annotations that bind the package to what the operator approved: for collectors, component ID, publisher, version, compatible core, SDK protocol, adapter, collector kinds, fact kinds, schema versions, payload schema references, source confidence, reducer phases, and metrics prefix; for rule packs, component ID, publisher, version, compatible core, `eshu.component.type`, consumed facts, emitted graph intents, conformance schema and proof, and metrics prefix. The index cannot widen any of these checks, so a tampered or stale index can hide a package from discovery but cannot make an untrusted package run.

### CLI Policy Precedence and Revocation

`eshu component verify`, `install`, and `list` read policy from flags and environment variables:
- **Flag over env:** `--trust-mode`, `--allow-id`, and `--allow-publisher` override `ESHU_COMPONENT_TRUST_MODE`, `ESHU_COMPONENT_ALLOW_IDS`, and `ESHU_COMPONENT_ALLOW_PUBLISHERS` (passing `--trust-mode disabled` beats env).
- **Union for revocations:** `--revoke-id` and `--revoke-publisher` union with `ESHU_COMPONENT_REVOKE_IDS` and `ESHU_COMPONENT_REVOKE_PUBLISHERS`, so no flag can weaken a shell deny list.
- Provenance/Cosign settings stay flag-only on the CLI. `component list` with no trust flags or env vars reports stored lifecycle state only without re-verifying.
- Publisher key rotation requires an explicit trust-transfer procedure, never silent key replacement. See [Signing Key Rotation](#signing-key-rotation).

## Component Producer Grants

Core owns the meaning, schemas, stable identities, and join keys of core-owned fact kinds. A **producer grant** authorizes a trusted first-party producer (`producer@version`) to emit a core-owned fact kind for specific schema versions and a source scope with a bounded expiry. Anything outside a live grant fails closed at install, activation, and every emission.

### Commands and Issuance Rules

```bash
eshu component grant dev.eshu.collector.aws \
  --component-home ~/.eshu/components --version 0.1.0 \
  --kind aws_resource --schema-version 1.0.0 --scope aws --expires-in 720h
eshu component grants --component-home ~/.eshu/components [--producer dev.eshu.collector.aws]
eshu component revoke-grant dev.eshu.collector.aws \
  --component-home ~/.eshu/components --version 0.1.0 --kind aws_resource --scope aws
```

All subcommands support `--json` (`schema_version: eshu.component.cli.v1`, RFC 3339 `expires_at`, error codes `invalid_input` and `grant_not_found`) and write the registry file atomically.

- Version must be valid semver (normalized on storage/lookup so `v0.1.0` == `0.1.0`).
- `--kind` must be core-owned (namespaced kinds need no grant and are rejected as invalid input).
- One or more `--schema-version` values are required; declared manifest versions must be a subset and supported by core.
- `--scope` must match a manifest-declared collector kind at admission.
- `--expires-in` must be positive (no non-expiring grants). Re-issuing replaces the existing record for `(producer, version, kind, scope)`.
- Supports **grant-first-then-install** for cutover. Revoking a missing grant fails with `grant_not_found`.

### Enforcement Points

Grants are read strictly from durable registry state (`--component-home` -> `ESHU_COMPONENT_HOME` -> `ESHU_HOME/components` -> `~/.eshu/components`), never from the component package:
- **Install, enable, readback, coordinator planning:** Resolve registry grants so granted core-kind manifests pass admission and ungranted ones fail closed.
- **`inspect`, `verify`, `conform`:** Read registry grants only when a manifest declares core-owned fact kinds (`conform` supplies core reducer phases and payload schemas). Keep the component home owned and writable only by the operator.
- **Collector startup and per-emission recheck:** Loads grant snapshot at activation and re-reads the registry on every emission (~39 us re-read + ~1 us/fact); a revoked, expired, or unreadable grant terminates the result with `InvalidResult` and commits zero facts.

### Grant-Decision Telemetry

Full reference: [Producer-Grant Decisions](telemetry/logs.md#producer-grant-decisions). Every core-kind decision emits:
- **Counter:** `eshu_dp_component_producer_grant_decisions_total{decision,stage,reason,fact_kind}` (closed labels; producer ID stays out of metric labels to bound cardinality; unknown kinds fold to `other`).
- **Span event:** `component.producer_grant.decision` (adds `eshu.producer_grant.producer_id` and `eshu.producer_grant.version`).
- **Logs:** `producer grant denied` (WARN) / `producer grant allowed` (INFO) with `producer_grant.*` keys.

Stages: `install` (CLI has no observer), `readback` (worker + coordinator), `activation` (extension host + coordinator), `emission` (worker, once per distinct core kind per result). Closed deny reasons: `no_matching_grant`, `revoked`, `expired`, `scope_mismatch`, `schema_not_covered`, `grants_unreadable` (allow uses `granted`).

## Non-Goals

- Guaranteeing safety of arbitrary plugin code beyond stated trust checks, automatic publisher approval, or executing component code during verification/installation.
