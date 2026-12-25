# SDK Compatibility

**Use the GA Go modules in [`eshu-hq/eshu-sdk`](https://github.com/eshu-hq/eshu-sdk)**
for all new collectors, clients, and extensions. The older
`github.com/eshu-hq/eshu/sdk/go/*` module path inside the core repository is
legacy.

## Recommended GA modules (`eshu-hq/eshu-sdk`)

`eshu-hq/eshu-sdk` publishes five independent Go modules with directory-prefixed
GA tags (all five cut at `2ed3d06` on 2026-12-24). All five resolve through the
public Go module proxy with no `replace` directives and no dependency on
`github.com/eshu-hq/eshu/go/internal/...`.

| Module path | Published GA tag (`2ed3d06`) | Purpose | Wire / schema line |
| --- | --- | --- | --- |
| `github.com/eshu-hq/eshu-sdk/apicontract` | `apicontract/v0.1.0` | Shared API contract types and response envelope helpers | `application/eshu.envelope+json` |
| `github.com/eshu-hq/eshu-sdk/collector` | `collector/v0.2.0` | Collector types, redaction helpers, validator, and conformance harness | `collector-sdk/v1alpha1` (default); `v1alpha2`/`v1alpha3` opt-in |
| `github.com/eshu-hq/eshu-sdk/factschema` | `factschema/v0.1.0` | Versioned fact envelopes, typed decoders, and payload schemas | Payload schema major `1` |
| `github.com/eshu-hq/eshu-sdk/runtimecontract` | `runtimecontract/v0.1.0` | Shared runtime health, status, and lifecycle contract types | Runtime contract `v1` |
| `github.com/eshu-hq/eshu-sdk/wirecontract` | `wirecontract/v0.1.0` | Thin-client wire shapes (truth/error envelopes, profiles, MCP tool definitions, client env registry) | Client wire contract `v1` |

Install the collector and fact-schema modules directly from the public proxy:

```bash
go get github.com/eshu-hq/eshu-sdk/collector@v0.2.0
go get github.com/eshu-hq/eshu-sdk/factschema@v0.1.0
```

Pin exact versions in `go.mod` rather than `@latest`. The standalone satellites
(`eshu-api`, `eshu-mcp`, and `eshu-cli`) pin these GA tags, and all new
external collectors and clients should target them.

### Core `eshu/go/go.mod` current pins

Core `eshu` (`go/go.mod`) currently pins pre-GA release-candidate versions of
the standalone `eshu-sdk` modules while its in-repo adoption finishes:

- `github.com/eshu-hq/eshu-sdk/apicontract v0.1.0-rc.1`
- `github.com/eshu-hq/eshu-sdk/collector v0.2.0-rc.5`
- `github.com/eshu-hq/eshu-sdk/factschema v0.1.0-rc.30`
- `github.com/eshu-hq/eshu-sdk/runtimecontract v0.1.0-rc.1`

The wire protocol (`collector-sdk/v1alpha1`) and payload schema major (`1`)
match the GA tags above; external collectors do not need to pin RCs.

## Published launch releases: core `v0.1.0`

`eshu` `v0.1.0` (`6e394e1a61`, image `ghcr.io/eshu-hq/eshu:0.1.0`) is the
first 0.1.x core release (and the first release >= 0.0.5). Its version,
`0.1.0`, falls inside `>= 0.0.5 < 0.2.0`, so it satisfies every published
collector component's `spec.compatibleCore: ">=0.0.5 <0.2.0"` declaration
natively. Leave `coreVersion` unset — no `"dev"` override is needed — and a
`v0.1.0` release build is admitted on its own version. Earlier core tags
(v0.0.1, v0.0.2, and v0.0.3-pre-release-*) were all below 0.0.5, which is
why that override existed.

| Group | Published launch releases |
| --- | --- |
| Core | `eshu v0.1.0` (`ghcr.io/eshu-hq/eshu:0.1.0`) |
| Satellites | `eshu-api v0.7.0`, `eshu-mcp v0.3.0`, `eshu-cli v0.2.0`, `eshu-ingester v0.2.0`, `eshu-webhook v0.2.0`, `eshu-workflow v0.3.0`, `eshu-extension-host v0.4.11` |
| SDK GA modules (`eshu-sdk`) | `apicontract/v0.1.0`, `collector/v0.2.0`, `factschema/v0.1.0`, `runtimecontract/v0.1.0`, `wirecontract/v0.1.0` |
| Collectors | All 20 published `eshu-collector-*` repositories, each declaring `compatibleCore: ">=0.0.5 <0.2.0"` |

## Legacy core module path (`eshu/sdk/go/*`)

Before the standalone `eshu-sdk` repository shipped GA releases, collector SDK
modules lived inside the core repository under `github.com/eshu-hq/eshu/sdk/go/*`.
Existing worked examples under `examples/collector-extensions/` still reference
those legacy paths while migrating.

Go treats the legacy and GA import paths as distinct named types — they are not
drop-in aliases. Keep existing pins on legacy consumers until you migrate their
imports to `github.com/eshu-hq/eshu-sdk/*`, and do not start new collectors on
the legacy paths.

| Legacy module version | Core compatibility range | Wire protocol | Fact schema module | Status |
| --- | --- | --- | --- | --- |
| `github.com/eshu-hq/eshu/sdk/go/collector@v0.1.0` | Manifest `spec.compatibleCore` range (for example `>=0.0.5 <0.2.0`; dev builds skip the range check) | `collector-sdk/v1alpha1` | `github.com/eshu-hq/eshu/sdk/go/factschema@v0.1.0` | Legacy; published and proxy-verified. |
| `github.com/eshu-hq/eshu/sdk/go/collector@v0.2.0` | Same manifest range behavior as `v0.1.0` | `collector-sdk/v1alpha1` | `github.com/eshu-hq/eshu/sdk/go/factschema@v0.2.0` | Legacy; published and proxy-verified. Adds redaction helper exports, opaque-URI credential refusal, and `payloadSchemaRef` support. |

## Version support policy

- All five modules are currently on `v0.x` lines: per Go module semantics, pin
  exact versions in production collectors and review release notes before
  bumping a minor version.
- The **latest tagged minor** of each module is the supported line. Older
  minors receive security fixes only when needed to protect active deployments.
- A collector on an older supported SDK minor keeps interoperating while it
  speaks a supported wire protocol and payload-schema major (see the N/N-1
  window below).
- Newer collectors against older core versions are bounded by
  `spec.compatibleCore`: release builds reject manifests whose declared core
  range does not cover the running core, and admission rejects unknown fact
  kinds or unsupported schema majors.

## Deprecation policy

- A wire-protocol or payload-schema major bump ships the new major alongside
  the old one; the old major stays accepted for at least two minor core
  releases (the N/N-1 window below) before removal.
- Deprecations are announced in the affected module's changelog, in this
  compatibility page, and — for collector-visible behavior — in
  [Community Extension Authoring](community-extension-authoring.md). Each
  announcement names the replacement, the last supporting release, and the
  removal release.
- Additive Go API additions are never deprecated in the same release that
  introduces them.

## Security-fix policy

- Follow the repository Security Policy (`SECURITY.md` at the repository root):
  report security issues privately, never in a public issue.
- Security fixes ship as patch releases on the latest minor line with a
  `### Security` changelog entry describing the impact and upgrade action.
- Fail-closed validation tightenings may reject inputs an older minor accepted;
  those changes are called out explicitly in the release notes.

## Core's support window for payload schemas

The reducer decodes payload schema **major N and major N-1** for each fact kind;
a collector emitting a payload major older than N-1 is quarantined and stops
being authoritative. The same N/N-1 window applies to the collector wire
protocol: the host dual-accepts protocol N and N-1 for at least two minor core
releases after a protocol bump, and extensions pin one protocol version at a
time.

Today there is one payload major (`1`) and one wire-protocol major line
(`collector-sdk/v1alpha1` default, with `v1alpha2` and `v1alpha3` opt-in).

## Choosing a pin

For a new or migrated external collector:

1. Pin `github.com/eshu-hq/eshu-sdk/collector` at the latest GA tag
   (`collector/v0.2.0`).
2. Pin `github.com/eshu-hq/eshu-sdk/factschema` at the latest GA tag
   (`factschema/v0.1.0`), declare `payloadSchemaRef` for every emitted fact
   that reuses a core payload shape, and run `conformance.Run` with
   `Request.PayloadSchemas` (see
   [Validate payload shape against pinned fact schemas](community-extension-authoring.md#validate-payload-shape-against-pinned-fact-schemas)).
3. Declare `spec.compatibleCore` in `manifest.yaml` for the target core range
   (for core `v0.1.0`, `">=0.0.5 <0.2.0"`).
4. Re-run conformance in your collector's CI before bumping either pin so any
   schema mismatch fails closed before reaching a reducer.

## Related docs

- [Community Extension Authoring](community-extension-authoring.md)
- [eshu-sdk repository](https://github.com/eshu-hq/eshu-sdk)
- [Release Log](../releases/index.md)
