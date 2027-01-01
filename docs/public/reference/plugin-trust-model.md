# Plugin Trust Model and Component Producer Grants

This document defines the trust, provenance, revocation, and core-fact producer-grant rules for optional Eshu components and OCI-packaged collector plugins.

## Trust Model and Activation Modes

Before activating a plugin, Eshu verifies artifact identity, artifact provenance, fact-schema compatibility, and operator allowlist/revocation policy. Installing a component into the local registry does not activate it or enable claim-capable execution.

- **`disabled`:** Plugins are ignored (default for `verify` and `install`).
- **`allowlist`:** Only explicitly approved component IDs and publishers may load.
- **`strict`:** Allowlist plus Cosign OCI signature and `slsaprovenance1` attestation verification with operator-configured Sigstore certificate identity and OIDC issuer (separate from manifest `metadata.publisher`). Required signature annotations bind component ID, publisher, version, compatible core range, SDK protocol, runtime adapter, collector kinds, emitted fact kinds, schema versions, source-confidence values, reducer phases, and telemetry prefix. Missing signatures, digest mismatches, revoked IDs/publishers, or incompatible core ranges fail closed.

### Publication Policy and Compatibility Badges

Community index publication is a maintainer-reviewed discovery signal, never a runtime trust grant. Rule-pack index entries follow the same rule: a verified listing does not install, enable, or authorize graph writes. Eligibility requires digest-pinned signed artifacts, bound provenance, declared capabilities (egress, credential-reference classes, resource limits, adapter, scope class), credential handles only (no secret values or private endpoints), non-colliding namespaced fact kinds (or explicit core producer grants), declared provenance-only vs. core consumer contracts, and explicit revocation state. The offline community index verifier checks metadata only; local and hosted runtimes always re-verify before install, enable, or claiming.

Compatibility badges must be machine-derived from the same structured metadata (`installable`, `blocked`, `revoked`, `incompatible`, `missing_proof`, `unsupported_runtime`), never hand-authored from README prose.

### CLI Policy Precedence and Revocation

`eshu component verify`, `install`, and `list` read policy from flags and environment variables:
- **Flag over env:** `--trust-mode`, `--allow-id`, and `--allow-publisher` override `ESHU_COMPONENT_TRUST_MODE`, `ESHU_COMPONENT_ALLOW_IDS`, and `ESHU_COMPONENT_ALLOW_PUBLISHERS` (passing `--trust-mode disabled` beats env).
- **Union for revocations:** `--revoke-id` and `--revoke-publisher` union with `ESHU_COMPONENT_REVOKE_IDS` and `ESHU_COMPONENT_REVOKE_PUBLISHERS`, so no flag can weaken a shell deny list.
- Provenance/Cosign settings stay flag-only on the CLI. `component list` with no trust flags or env vars reports stored lifecycle state only without re-verifying.
- Publisher key rotation requires an explicit trust-transfer procedure, never silent key replacement.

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
