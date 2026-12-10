# Component activation

## Purpose

`activation` owns the parse and validation contract for the
generic component-extension activation configuration
(`eshu.component.instance.v1`) that a claim-capable component collector
instance carries in its `Configuration` field. It exists because that
configuration shape is a genuine cross-cutting contract, not scheduler
state: root constructs and checks it, the `planner/component/extension` child
consumes it, and two unrelated providers read it, so it needs a home none of them
owns. This package landed as its own commit before the scheduler extraction
(#6057) because it is that extraction's prerequisite, not an optional
follow-up: root already imports the child for its request type, so the
child cannot import root back, and this type cannot move into the
scheduler-owned child without forcing the two unrelated providers below to
depend on a scheduler-specific package.

## Ownership boundary

This package owns the JSON shape of the activation configuration and its
validation rules: required fields, the `schema_version` gate, the supported
SDK protocol and runtime adapter values, and host-claim normalization. It
does not resolve component artifacts, read the component registry, plan
workflow rows, or touch Postgres.

Five production files import this package. Root's
`component_activation_config.go` constructs and marshals `Config` values.
`component_extension_service.go` checks activation eligibility before calling
the planner. `planner/component/extension/planner.go` turns a parsed `Config`
into deterministic workflow rows. `pagerduty_service.go` excludes component
extensions from PagerDuty scheduling, and `governance_audit.go` reads the
component identity for denied-egress audit events. The sole test importer is
`component_activation_config_test.go`, which verifies root's written JSON
through `ParseConfig`. None of these consumers owns the shared contract.

## Exported surface

- `ConfigSchema` is the required `schema_version` value
  (`eshu.component.instance.v1`).
- `Config` is the parsed activation configuration: component identity,
  manifest digest, config handle, an optional host claim, and the runtime
  binding. Root's `component_activation_config.go` constructs one directly
  when it builds a collector instance's `Configuration` JSON; every other
  consumer gets one back from `ParseConfig`.
- `Config.ComponentConfig` is the activation's config block as one opaque
  JSON object (`component_config`). Root's readback fills it only for a
  component whose coordinator plans host-derived scopes or routes freshness
  triggers: every `vulnerability_intelligence` activation (#9311), every
  `terraform_state` activation (#12217), every `aws` activation (its
  `target_scopes`, #12470), and the Go reachability scanner (#10027). The
  coordinator's kind-scoped hook decodes it; every other consumer ignores it.
- `Config.ScanInterval` is the raw JSON value under the top-level
  `scan_interval` key (#12470). Root's readback stamps it from the activation
  file's top-level `scan_interval`, never from inside the config block. It is
  `json.RawMessage` so `ParseConfig` never fails on it: a wrong-typed value on
  an in-tree document must not flip `IsConfiguration` (and the
  `collector_instances.extension_hosted` projection derived from it).
  `schedule.ParseScanIntervalValue` interprets it with the rules every
  collector instance shares.
- `RuntimeConfig` is the collector-SDK runtime binding (`sdk_protocol`,
  `adapter`) nested under `Config.Runtime`.
- `ParseConfig` parses and validates raw configuration, reporting whether it
  is a component-extension activation configuration at all
  (`ok=false, err=nil` for a blank or unrelated configuration) and, when it
  is, whether it is complete and valid (`ok=false` with a descriptive `err`
  otherwise).

See `doc.go` for the godoc contract.

## Dependencies

- `internal/component` supplies `ActivationHostClaimMetadata`, the SDK
  protocol constant, and the adapter constants this package validates
  against. This is the only dependency; the package imports no
  `internal/coordinator` symbol.

## Telemetry

This package is a pure value parser. It emits no telemetry itself; every
consumer's own telemetry (coordinator reconcile metrics, planner package
docs) covers the paths that call into it.

## Gotchas / invariants

- `schema_version` must equal `eshu.component.instance.v1`; a blank
  configuration or one with neither `schema_version` nor `component_id` is
  "not a component-extension instance" (`ok=false, err=nil`), not an error.
- `component_id`, `component_version`, `manifest_digest`, and
  `config_handle` are all required once `schema_version` matches; a missing
  one is a validation error, not a miss.
- `runtime.sdk_protocol` must be `component.CollectorSDKProtocolV1Alpha1`,
  `component.CollectorSDKProtocolV1Alpha2`, or
  `component.CollectorSDKProtocolV1Alpha3`
  (compared after trimming surrounding whitespace), and `runtime.adapter`
  must be `oci` or `process`. The v1alpha1 default is unchanged.
- An optional `host` claim is normalized and validated when present; an
  empty normalized host clears the field rather than failing validation.
- `component_config` must be absent, `null`, or a JSON object; any other
  JSON value is a validation error. The package never reads a key inside it,
  so a component-specific setting (for example `derive_from_*` or
  `target_limit`) is never validated here.
- This package must never import `internal/coordinator` or any of its child
  packages. If a future change to `Config` needs coordinator-only context,
  that context belongs in the caller, not here — importing coordinator here
  would reintroduce the exact import cycle this package exists to avoid.

## Related docs

- `go/internal/coordinator/README.md`
- `go/internal/coordinator/planner/component/extension/README.md`
