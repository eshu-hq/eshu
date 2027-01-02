# Component

## Purpose

`component` owns Eshu's local component package metadata model. It validates
component manifests, applies local trust policy, records installed packages,
and tracks whether an installed package is activated for a collector instance.

This package does not pull runnable artifacts, start collectors, mutate core
storage schemas, or write customer documentation. It is the read/write boundary
for package-manager state and the policy boundary for optional provenance
verification.

## Where this fits in the pipeline

```mermaid
flowchart TB
  A["Component manifest"] --> B["LoadManifest"]
  B --> C["Manifest.Validate"]
  C --> D["Policy.Verify"]
  D --> E["Registry.Install"]
  E --> F["Registry.Enable"]
  F --> G["Collector instance config"]
```

The CLI in `go/cmd/eshu-admin` calls this package for `eshu component inspect`,
`verify`, `install`, `list`, `enable`, `disable`, and `uninstall`.

## Internal flow

1. `LoadManifest` reads a YAML component manifest from disk and validates its
   top-level contract.
2. `Policy.Verify` evaluates the manifest against the selected trust mode,
   allowlists, revocation lists, compatible-core range, and optional
   provenance verifier.
3. `Registry.Install` persists the manifest under the component home and records
   the manifest digest in `registry.json`.
4. `Registry.PlanEnable` validates an activation without writing state.
5. `Registry.Enable` records an activation only after a component is installed.
   Installed packages are inert until activated, and duplicate instance
   activations are rejected instead of updated in place.
6. `Registry.Disable` removes an activation without deleting the installed
   package or its manifest digest.
7. `Registry.Uninstall` removes an inactive installed package version and
   rejects removal while any activation references the component.

## Exported surface

- `Manifest`, `Metadata`, `Spec`, `Artifact`, `FactFamily`,
  `RuntimeContract`, `ConsumerContracts`, and `Telemetry` model the component
  manifest contract. `RuntimeContract` declares the supported collector SDK
  protocol and adapter before a host can consider an activation claim-capable.
  Each `FactFamily` declares a fact kind, schema versions, the non-unknown
  source-confidence values the component emits, and optionally a fixture-pack
  payload schema. Kinds are normally namespaced; a core-owned kind requires a
  live core-issued producer grant covering the declaration.
- `LoadManifest(path)` loads and validates a manifest from disk without
  producer grants, so a core-owned fact kind is always rejected.
- `Registry.LoadGrantedManifest(path)` is the read-only loader for inspect,
  verify, and conformance: it resolves core-owned declarations against the
  registry's durable producer grants and reads the registry only when the
  manifest declares such a kind. It returns the grants it used so callers can
  pass them to `Policy.VerifyWithGrants`. `LoadGrantedManifestAt(path, now)`
  uses an explicit evaluation time when a caller must validate the returned
  snapshot again, including fixture conformance.
- `Policy`, `ProvenancePolicy`, `ProvenanceVerifier`, and
  `VerificationResult` implement local trust checks and expose stable failure
  classes for invalid manifests, incompatible core ranges, revoked packages,
  untrusted publishers, and unavailable, invalid, or unsupported provenance.
- `CosignProvenanceVerifier` shells out to the operator-selected Cosign binary
  to verify digest-pinned artifact signatures and SLSA attestations without
  executing component code.
- `NewRegistry(home)` creates a file-backed installed component registry.
- `Registry.Install`, `List`, `Readback`, `PlanEnable`, `Enable`, `Disable`,
  and `Uninstall` manage local install and activation state.
- `InstalledComponent` records the manifest, digest, install time, verification
  metadata, and activations.
- `Activation` records the collector instance, execution mode, claim behavior,
  and optional configuration for an enabled package.
- `ActivationConfigHandle` derives the stable non-secret handle shared by the
  coordinator and component extension worker for one activation config.
- `ActivationHostClaimMetadata` and `ActivationHostClaimScope` hold the
  optional non-secret `host` block from an activation config: only source
  system, scope ID, and scope kind.
- `ActivationRuntimeFile` and `LoadActivationRuntimeFile` read an activation
  config file once for the coordinator, without exposing the file path in read
  errors: the `host` block, the optional top-level
  `scan_interval` string (trimmed, uninterpreted; the coordinator validates it), and the activation's `config` block, which `ConfigJSON` re-encodes as one JSON object the way the worker
  decodes it (a YAML mapping into `map[string]any`). The block stays opaque
  here; a non-mapping block is an error only when `ConfigJSON` is called, so a
  caller that reads `host` alone behaves as before.
- `Error`, `ErrorCode`, and `ErrorSummary` carry stable operator-facing error
  classes, including installed fact-kind ownership conflicts, without embedding
  private filesystem paths in their messages.
- `RegistryReadbackComponent` reports deterministic states such as
  `installed`, `enabled`, `claim_capable`, `revoked`, `incompatible`, and
  `failed`.

## Invariants

- Git remains built in. Optional collectors and services must be installed and
  enabled explicitly.
- Installed does not mean enabled. Enabled does not mean claim-capable.
- Trust policy fails closed when provenance cannot be verified. Revocation wins
  over otherwise compatible or allowlisted packages.
- Manifest identifiers (`metadata.id`, `metadata.publisher`, collector kinds,
  fact kinds) are rejected when padded with whitespace, never trimmed. Policy, registry
  keys, grants, and signed provenance all compare the stored bytes, so a
  trimmed load would let a revoke entry miss the package it names.
- `Enable` and `PlanEnable` hold the component ID, `instance_id`, and `mode`
  to the same canonical rule for new activations. `Disable` does not: it
  matches the stored component ID and `instance_id` by exact bytes
  (`validateStoredIdentifier`), so an entry an older build stored padded can
  still be disabled and then uninstalled instead of stranding the version.
- Registry writes are atomic so a partial write cannot corrupt
  `registry.json`.
- Component manifests must pin artifact images by digest.
- Collector manifests must declare a supported collector SDK protocol and
  runtime adapter. The first supported protocol is `collector-sdk/v1alpha1`,
  and the first supported adapters are `oci` and `process`.
- Rule-pack manifests declare `componentType: rule-pack`, a digest-pinned
  bundle, `consumedFacts`, `emittedGraph`, a `correlation-dsl` conformance
  proof, and a component ID whose prefix is the publisher namespace
  (`<publisher>.`, `dev.<publisher>.`, or first-party `dev.eshu.` /
  `eshu.`). Collector-only `emittedFacts`, `collectorKinds`, and `runtime`
  fail closed. `componentType: reducer` fails closed until the reducer package
  install path ships; Tier-3 reducer plugins run through
  `go/internal/reducer/extensionhost` today. Index membership never grants
  runtime trust.
- Component manifests must declare source-confidence values per emitted fact
  family. `unknown` remains a storage compatibility fallback, not component
  output.
- `payloadSchemaRef`, when present, must name a schema shipped by the
  factschema fixture pack. A namespaced component fact with no schema ref stays
  provenance-only and is not payload-shape validated.
- Unknown or unsupported package behavior must remain inert at install time.
- Core-owned fact kinds remain owned by core. A component may declare one only
  when live core-issued grants cover its producer, version, kind, every declared
  schema version, and a declared collector kind. Emission checks the exact
  collector-kind/schema-version tuple again. Installed component fact-kind
  ownership stays unique except for compatible versions of the same component,
  or separately granted producers of a core-owned kind with matching schema
  major sets.
- Install, dry-run enable, and enable all use the same fact-kind ownership
  comparison so old registry state cannot bypass the manifest gate.
- Duplicate activations are explicit errors. Operators must disable an existing
  instance before enabling the same instance again.
- Replacement content is accepted only for inactive package versions. Active
  versions must be disabled before their manifest content can change.
- Readback derives manifest paths from the component home, ID, and version. It
  does not trust `manifest_path` values stored in `registry.json`.
- Producer-grant decisions are reported through the optional
  `GrantObserver` (`Registry.WithGrantObserver`) at install, readback, and
  enable, and by `LoadInstalledManifestForActivation` (the loader a caller
  that is about to run the component uses; `LoadInstalledManifest` stays
  silent), once per core-owned fact family, and `ClassifyEmission` names the
  closed deny reason (`no_matching_grant`, `revoked`, `expired`,
  `scope_mismatch`, `schema_not_covered`; the host adds `grants_unreadable`).
  Only the candidate component is reported at enable, `PlanEnable` reports
  nothing, and observation never changes the fail-closed admission result. The
  package imports no telemetry; the extension host's `GrantTelemetry` adapts
  decisions to metrics, spans, and logs.

## Tests

Run package tests with:

```bash
go test ./internal/workflow/component -count=1
```

The package has focused tests for manifest validation, trust policy decisions,
registry install/list/readback/enable/disable/uninstall behavior, inactive
replacement, active replacement rejection, duplicate activation, classified
errors, fact-kind namespace collisions, version-compatible shared ownership,
uninstall/reinstall ownership release, and active uninstall protection.
