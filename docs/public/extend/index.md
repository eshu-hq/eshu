# Extend Eshu And SDK Compatibility

Use this page when adding a source family, parser behavior, language support,
relationship extractor, or out-of-tree collector extension, or when evaluating
whether an optional community extension may run in a hosted Eshu deployment.

The short rule: collectors observe source truth and emit versioned facts.
Reducers and graph writers own canonical graph truth.

## Extension Paths

| Need | Start here |
| --- | --- |
| Author or review a community extension | [Community Extension Authoring](community-extension-authoring.md) |
| Copy a working collector extension package | [Reference Scorecard Extension](reference-scorecard-extension.md) |
| Compare an out-of-tree PagerDuty extension with the collector contract | [Reference PagerDuty Extension](reference-pagerduty-extension.md) |
| Understand package ownership | [Source Layout](../reference/source-layout.md) |
| Author a collector | [Collector Authoring](../guides/collector-authoring.md) |
| Author a correlation rule pack | [Correlation Pack Authoring](../guides/correlation-pack-authoring.md) |
| Author a Tier-3 reducer plugin | [Reducer Plugin Authoring](../guides/reducer-plugin-authoring.md) |
| Design GCP or Azure runtime collection | [Multi-Cloud Runtime Collector Contract](../reference/multi-cloud-collector-contract.md) |
| Emit facts and version schemas | [Fact Envelope Reference](../reference/fact-envelope-reference.md), [Fact Schema Versioning](../reference/fact-schema-versioning.md) |
| Package and trust plugins | [Plugin Trust Model](../reference/plugin-trust-model.md) |
| Add language parsing or query support | [Language Support](../contributing-language-support.md), [Language Query DSL](../reference/language-query-dsl.md) |
| Add relationship extraction | [Relationship Mapping](../reference/relationship-mapping.md) |

### Boundary Rules

- New collectors write facts, not canonical graph rows.
- New fact kinds need schema versions and a consumer contract.
- Out-of-tree collector SDKs emit `collector-sdk/v1alpha1` records validated by
  a core host before fact commit; unknown or incompatible plugin facts fail
  closed.
- Parser and relationship changes need fixtures; runtime behavior changes need
  telemetry and a verification gate.

## SDK Compatibility (`eshu-hq/eshu-sdk`)

**Use the GA Go modules in [`eshu-hq/eshu-sdk`](https://github.com/eshu-hq/eshu-sdk)**
for all new collectors, clients, and extensions. The older
`github.com/eshu-hq/eshu/sdk/go/*` path inside the core repository is legacy.

`eshu-hq/eshu-sdk` publishes independent Go modules with directory-prefixed GA
tags that resolve through the public Go module proxy with no `replace`
directives and no dependency on `github.com/eshu-hq/eshu/go/internal/...`:

| Module path | Published GA tag | Purpose | Wire / schema line |
| --- | --- | --- | --- |
| `github.com/eshu-hq/eshu-sdk/collector` | `collector/v0.6.1` | Collector types, redaction helpers, validator, conformance harness | `collector-sdk/v1alpha1` (default); `v1alpha2`/`v1alpha3` opt-in |
| `github.com/eshu-hq/eshu-sdk/factschema` | `factschema/v0.4.0` | Versioned fact envelopes, typed decoders, package identity normalization, payload schemas | Payload schema major `1` |
| `github.com/eshu-hq/eshu-sdk/runtimecontract` | `runtimecontract/v0.6.1` | Shared runtime health, status, and lifecycle contract types | Runtime contract `v1` |
| `github.com/eshu-hq/eshu-sdk/reducer` | `reducer/v0.1.0` | Reducer plugin request and intent types, `Guard`, NDJSON `stream`, conformance harness | `reducer-sdk/v1alpha1` |
| `github.com/eshu-hq/eshu-sdk/rulepack` | `rulepack/v0.2.0` | Declarative `correlation-pack/v1` types, strict decoder, evaluator, `rule-pack-manifest/v1` loader, six-cell conformance harness | `correlation-pack/v1`, `rule-pack-manifest/v1` |
| `github.com/eshu-hq/eshu-sdk/registry` | `registry/v0.1.0` | Community extension registry entry, signed index, compatibility badge, and verifier types (`eshu-registry`) | `eshu.dev/community-extension-index/v1alpha1` |
| `github.com/eshu-hq/eshu-sdk/wirecontract` | `wirecontract/v0.3.1` | Thin-client wire shapes and HTTP envelope helpers (`wirecontract/httpwire`, envelopes, profiles, MCP tools, client env registry) | Client wire contract `v1` (`application/eshu.envelope+json`) |
| `github.com/eshu-hq/eshu-sdk/apicontract` | `apicontract/v0.1.1` (deprecated) | Deprecated in favor of `github.com/eshu-hq/eshu-sdk/wirecontract/httpwire` | `application/eshu.envelope+json` |

```bash
go get github.com/eshu-hq/eshu-sdk/collector@v0.6.1
go get github.com/eshu-hq/eshu-sdk/factschema@v0.4.0
```

Pin exact versions in `go.mod` rather than `@latest`. Core `eshu` (`go/go.mod`)
pins exact `eshu-sdk` module versions directly and does not import the
deprecated `apicontract` module. All new external collectors, satellites, and
clients should target the current published GA tags (`collector/v0.6.1`,
`factschema/v0.4.0`, `runtimecontract/v0.6.1`, and `wirecontract/v0.3.1`).

### Published Launch Releases (`core v0.1.0`)

`eshu` `v0.1.0` (`6e394e1a61`, image `ghcr.io/eshu-hq/eshu:0.1.0`) satisfies
every published collector component's `spec.compatibleCore: ">=0.0.5 <0.2.0"`
natively (no `coreVersion` `"dev"` override needed, unlike earlier `v0.0.x`
tags).

| Group | Published launch releases |
| --- | --- |
| Core | `eshu v0.1.0` (`ghcr.io/eshu-hq/eshu:0.1.0`) |
| Satellites | `eshu-api v0.7.0`, `eshu-mcp v0.3.0`, `eshu-cli v0.2.0`, `eshu-ingester v0.2.0`, `eshu-webhook v0.2.0`, `eshu-workflow v0.3.0`, `eshu-extension-host v0.4.11` |
| SDK GA modules (`eshu-sdk`) | `collector/v0.3.0`, `factschema/v0.2.0`, `runtimecontract/v0.1.0`, `wirecontract/v0.2.0` (`apicontract/v0.1.1` deprecated) |
| Collectors | All 20 published `eshu-collector-*` repositories (`compatibleCore: ">=0.0.5 <0.2.0"`) |

### Legacy Core Module Path (`eshu/sdk/go/*`)

All checked-in templates and worked examples under `templates/collector/` and
`examples/collector-extensions/` now pin the published
`github.com/eshu-hq/eshu-sdk/*` modules (`collector/v0.6.1`,
`factschema/v0.4.0`, `runtimecontract/v0.6.1`). External collectors still
referencing legacy `github.com/eshu-hq/eshu/sdk/go/{collector,factschema}`
should migrate imports to `github.com/eshu-hq/eshu-sdk/*`: Go treats legacy
and GA paths as distinct named types, and new collectors must never start on
legacy paths.

### Support, Deprecation, Security, And N/N-1 Policy

- **Version support:** The active `eshu-sdk` modules are on `v0.x`; pin exact versions and review release notes before minor bumps. Latest tagged minor is supported (older minors get security fixes only when needed). Release builds enforce `spec.compatibleCore` and fail closed on unknown fact kinds or unsupported schema majors.
- **N/N-1 window:** The reducer decodes payload schema major `N` and `N-1` (older payloads are quarantined); the host dual-accepts wire protocol `N` and `N-1` for at least two minor core releases after a bump (currently payload major `1`, `collector-sdk/v1alpha1` default with `v1alpha2`/`v1alpha3` opt-in).
- **Deprecation & security:** Wire/schema major bumps ship alongside the prior major and are announced in module changelogs, this page, and [Community Extension Authoring](community-extension-authoring.md) with replacement, last supporting release, and removal release. Additive Go APIs are never deprecated in the release that adds them. Report vulnerabilities privately per root `SECURITY.md`; fixes ship as patch releases with a `### Security` entry calling out fail-closed tightenings.

### Choosing A Pin For New Or Migrated Collectors

1. Pin `github.com/eshu-hq/eshu-sdk/collector` (`collector/v0.6.1`) and `github.com/eshu-hq/eshu-sdk/factschema` (`factschema/v0.4.0`).
2. Declare `payloadSchemaRef` for every emitted fact reusing a core payload shape and run `conformance.Run` with `Request.PayloadSchemas` ([Community Extension Authoring](community-extension-authoring.md#validate-payload-shape-against-pinned-fact-schemas)).
3. Set `spec.compatibleCore: ">=0.1.1 <0.2.0"` in `manifest.yaml` (the floor `templates/collector` and `eshu component init collector` declare for this SDK pair) and re-run conformance in CI before bumping pins. The `>=0.0.5 <0.2.0` range in the launch table above records what already-published collectors declare; new collectors start at the `>=0.1.1` floor.

## Hosted Extension Operator Policy

Current status: the workflow coordinator consumes the narrow `ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON` claim-planning gate; the Helm chart runs the component-extension collector (`componentExtensionCollector` and per-activation `componentExtensionCollector.activations` for extracted collectors — see [Run An Extracted Collector](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/run-an-extracted-collector.md)); the coordinator plans claim-capable activations; and the PagerDuty reference extension has a remote Compose proof. Full hosted policy documents remain private operator review input translated into chart values and Secret/workload-identity wiring.

### Three Separate Decisions

Do not collapse package state into runtime permission. Installed is not enabled; enabled is not claim-capable; claim-capable is always operator opt-in and revocable.

| Decision | What it allows | What it does not allow |
| --- | --- | --- |
| Install | Manifest is verified and recorded in component state. | No runtime activation and no source collection. |
| Enable | Named instance has bounded config and credential references. | No workflow claims unless hosted policy also approves it. |
| Claim-capable | Workflow coordinator may create work for the enabled instance. | No graph writes by the extension; reducers own graph truth. |

### Policy Evaluation, Scope Ownership, and Failure Sub-Reasons

Evaluate policy in order:
1. Revocation wins over allowlists, index membership, installation, and prior enablement.
2. `disabled` rejects all optional components.
3. `allowlist` requires the exact component ID and publisher.
4. `strict` also requires Cosign signature verification, configured Sigstore certificate identity and OIDC issuer, digest-claim checking, and a supported SLSA provenance attestation for every manifest artifact.
5. Compatible core range, SDK protocol, declared fact kinds, and reducer consumer contracts must match the running Eshu core.
6. Enabled instances need bounded source scope, credential references, resource limits, network isolation, and a service account or workload identity.
7. Claim-capable instances need active workflow coordination and an approving hosted policy revision.

Bounded reason classes for tickets and runbooks: `revoked_policy`, `disabled_policy`, `untrusted_publisher`, `provenance_required`, `provenance_invalid`, `unsupported_provenance`, `incompatible_core`, `invalid_config`, `credential_reference_missing`, `isolation_profile_denied`, `tenant_scope_denied`, `claim_capability_denied`.

- **Failure-class sub-reasons (`<class>.<reason>`):** An extension may refine a class with one dot-separated token (e.g., `invalid_config.target_scope_mismatch`; lowercase letters, digits, underscores; <=96 chars) since SDK status has no free-text field. Eshu records the full token verbatim in `failure_class` metric labels, `component extension result` logs, and `last_failure_class`/`last_failure_message`. Each process admits at most 64 distinct `failure_class` metric label values before folding later classes to `other` (logs and claim rows keep the full token). Dashboards and alerts matching a base class must match the prefix (`invalid_config(\..*)?`).
- **Single-scope and distinct `host.scope.id` rules:** A generic activation plans one scope (`host.scope.id`, or synthetic `component:<stable-id>` without a `host` block) — run one activation per scope; collectors receiving an out-of-scope target should refuse it as `invalid_config.target_scope_mismatch` (exception: `vulnerability_intelligence` also plans derived scopes; see [Environment Variables](../reference/environment-variables.md#subsystem-contracts)). Active claiming activations must declare distinct `host.scope.id` values across all collector kinds (derived-only activations exempt; duplicates fail startup closed). `aws:`-prefixed activations must match `aws:<12-digit-account>:<region>` or `aws:<12-digit-account>:<region>:<slice>` (`[a-z0-9-]+`), with distinct `<slice>` slugs and disjoint `allowed_services` across sibling activations in the same account and region ([AWS Collector](../services/collector-aws-cloud.md)).

### Revocation, Credential References, and Isolation

- **Revocation:** Revoke by component ID, publisher, artifact digest, version range, or policy revision without deleting package history. Stop new coordinator claims, mark pending work ineligible with a bounded reason, re-check policy before launch and before fact commit (rejecting commits if revoked mid-run), and surface component ID, instance ID, reason class, policy revision, and effective time in diagnostics. For compromise-class revocations, terminate the extension workload and let claim leases expire or be reaped.
- **Credential references only:** Never place provider keys, bearer tokens, private keys, signed URLs, credential values, private provider responses, or source payloads in facts, logs, metrics, docs, manifests, or public values files; metric labels use credential-source classes, not raw handle names.

| Reference kind | Example handle | Use |
| --- | --- | --- |
| Environment variable | `SCORECARD_API_TOKEN` | Local shell, private Compose env file, or Secret-backed pod env. |
| Kubernetes Secret ref | `scorecard-token/token` | Helm or GitOps Secret wiring (`kubectl create secret generic ... --from-env-file=...`). |
| External secret ref | `vault://platform/eshu/scorecard` | Vault or External Secrets integration. |
| Workload identity | `scorecard-reader` | Cloud provider APIs supporting identity-based auth. |
| Local dev profile | `scorecard-local` | Local experiments only. |

- **Hosted isolation checklist:** Separate process/container for out-of-tree code; no direct Postgres, graph, reducer, API, MCP, or workflow store handles; non-root user, dropped capabilities, runtime-default seccomp, and read-only root filesystem where supported; CPU, memory, timeout, input-size, and fact-count limits; deny-by-default or allowlisted egress; scoped service account/workload identity; `/healthz`, `/readyz`, `/metrics`, `/admin/status` with safe status fields (policy revision, component ID, instance ID, collector kind, scope class, failure reason). Prove in remote Docker Compose before EKS/GitOps rollout.

### Local CLI, Compose Egress Gate, and Helm Rollout

Local package-manager commands (prove local registry state only; store credentials as references and keep private scopes out of public repos):

```bash
eshu component verify ./manifest.yaml --trust-mode allowlist \
  --allow-id dev.example.collector.scorecard --allow-publisher example
eshu component install ./manifest.yaml --component-home ./.eshu-components \
  --trust-mode allowlist --allow-id dev.example.collector.scorecard --allow-publisher example
eshu component enable dev.example.collector.scorecard --component-home ./.eshu-components \
  --instance scorecard-local --mode scheduled --claims --config ./scorecard.local.yaml
```

Compose workflow-coordinator egress policy (from an `eshu-deploy` checkout; missing policy denies component-extension claims, derived scopes such as OSV targets, and owned-package reads; in `restricted` mode a matching allow rule is required and deny rules win; `broad` mode must be explicit and forbids extension-specific rules):

```bash
export ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON='{"mode":"restricted","extensions":[{"component_id":"dev.example.collector.scorecard","decision":"allow"}]}'
docker compose -f compose/docker-compose.yaml --profile workflow-coordinator up --build workflow-coordinator
# Explicit broad mode:
export ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON='{"mode":"broad"}'
```

For Kubernetes/Helm, translate reviewed `HostedExtensionPolicy` specs (`trustMode`, `allow.components`, `instances`, `isolationProfiles`, `tenantScope`) into `componentExtensionCollector` values plus Kubernetes Secrets (`kubectl create secret generic scorecard-extension --from-env-file=./private/scorecard.env`), and run `helm template` and `helm lint` against `$ESHU_DEPLOY_CHECKOUT/helm/eshu` before applying.

### Security Review Posture and Operator Checklist

Before marking a community extension hosted-ready, complete security sign-off on: (1) whether allowlist + digest pinning suffices when strict Cosign/SLSA provenance is absent, (2) approved egress and service-account isolation profile, (3) whether status exposes credential-source classes only, (4) compromise-class immediate pod termination triggers, and (5) audit retention for denied policy decisions and revocations.

Operator readiness checklist: verify manifest, digest, publisher, compatible core, and emitted facts; confirm install, enable, and claim-capable stay separate in status; leave `claimCapable` false until isolation, credentials, and revocation are reviewed; use credential references only; set resource limits and egress allowlists; document tenant/workspace scope without promising API read isolation; prove remote Docker Compose before Kubernetes rollout; require strict MkDocs and `git diff --check` for docs plus runtime gates for code.

## Related Docs

- [eshu-sdk repository](https://github.com/eshu-hq/eshu-sdk)
- [Plugin Trust Model](../reference/plugin-trust-model.md)
- [Component Package Manager](../reference/component-package-manager.md)
- [Release Log](../releases/index.md)
