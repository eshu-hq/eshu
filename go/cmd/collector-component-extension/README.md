# Component Extension Collector

## Purpose

`collector-component-extension` runs trusted, claim-capable component
activations through the collector SDK host. It consumes workflow
claims planned by the workflow coordinator, launches the manifest-declared
adapter (process or OCI) with a bounded JSON request, validates the SDK result,
and commits accepted facts through the normal claimed collector boundary.

## Ownership boundary

This binary owns component activation readback, process-runner configuration,
and claim-aware host wiring for public collector SDK extensions. It does not
install components, publish packages, embed an OCI registry client, verify
Sigstore provenance, write graph truth, or expose API/MCP inventory. The OCI
adapter delegates the digest-pinned image pull and run to the host container
runtime (`docker`/`podman`). Reducers remain the only owner of graph nodes and
relationships derived from extension facts.

## Exported surface

The command package exposes no library API. Its internal wiring centers on
`loadRuntimeConfig`, `buildClaimedService`, `buildCassetteService`, and
`newClaimID`; godoc in `doc.go` describes the binary contract. Passing
`-mode=cassette -cassette-file=<path>` runs credential-free cassette replay
through `collector.Service` for the golden-corpus gate.

## Dependencies

- `internal/component` for registry readback, trust policy, manifests, and the
  shared activation config handle.
- `internal/collector/extensionhost` for SDK request/result validation and
  process execution.
- `internal/collector` for `ClaimedService` claim, retry, heartbeat, and commit
  behavior.
- `internal/storage/postgres` for workflow claim mutation and durable fact
  commits, and `internal/storage/postgres/collectorcursor` for generic per-scope
  collector cursors (`collector_scope_cursors`).
- `internal/runtime`, `internal/app`, and `internal/telemetry` for hosted
  process wiring.

## Telemetry

The binary uses service name `collector-component-extension`, status server
name `collector-component-extension`, and Postgres store name
`collector_component_extension`. It inherits `/healthz`, `/readyz`, `/metrics`,
`/admin/status`, OTEL spans, and collector commit metrics from shared runtime,
collector, and storage packages. The worker also attaches one
`extensionhost.GrantTelemetry` observer, so registry readback, extension-host
activation, and every per-emission recheck record
`eshu_dp_component_producer_grant_decisions_total` (labels `decision`, `stage`,
`reason`, `fact_kind`), a `component.producer_grant.decision` span event, and
`producer_grant.*` log keys. Producer id stays off metric labels. See
[Component Producer Grants](../../../docs/public/reference/plugin-trust-model.md#component-producer-grants).

The worker sets `extensionhost.StatusTelemetry` as the status recorder (#8908),
so each SDK status row and claim result records the
`eshu_dp_component_extension_*` instruments (labels `collector_kind`, `state`,
`status_class`, `failure_class`) and one `component extension result` log line
with `extension_status.*` keys. A retryable result's largest
`retry_after_seconds` (capped at one hour) paces the claim retry, as the larger
of the poll interval and that request, until the attempt budget is spent; the
counter `eshu_dp_workflow_claim_provider_throttle_total{outcome="retry_after_honored"}`
fires when the applied delay exceeds the poll interval. The status gauge and
log line record the request, not the applied delay.
`TestBuildClaimedServiceRecordsExtensionStatusAndHonorsRetryAfter` proves the
wiring end to end through the real process runner.

For the `vulnerability_intelligence` kind only, the worker also sets a
`extensionhost/vulnerability.Recorder` as the host's `ClaimOutcomeRecorder` (#9420),
built on `vulnerabilitystore.NewVulnerabilitySourceStateStore(database)` like the
retired in-tree command. It writes `vulnerability_source_states` under this
worker's instance id: the attempt or failure row from each claim outcome, then
the success row after the durable commit or a `partial` row when the commit was
refused (#10037), at most two single-row statements per claim. `next_retry_at`
and terminality come from `collector.ClaimRetryDelayForAttempt` and
`collector.ClaimAttemptBudgetExhausted` with this worker's poll interval and the
default attempt budget, the same helpers `ClaimedService` applies to the claim. Writes record the
`vulnerability_intelligence.source_state_checkpoint` span event; skipped stale
writes and store failures count on
`eshu_dp_vulnerability_source_state_stale_writes_skipped_total` and
`eshu_dp_vulnerability_source_state_write_failures_total` (labels `status`,
`result`), and refused commits on
`eshu_dp_vulnerability_source_state_refused_commits_total` (label `source`). A
success row never records a last-success time later than the host's processing
time: a future extension-reported `ObservedAt` is clamped and counted on
`eshu_dp_vulnerability_source_state_last_success_clamped_total` (label `source`)
(#10008). Every other kind gets no recorder.

For the `aws` kind only, `awsCarryForward` wires AWS transient carry-forward
(#12471): an `awscarry.Carrier` over `carry.NewStore(database)`, the same
database the ingestion committer uses, with this worker's instruments, logger,
and tracer, passed as `extensionhost.Config.AWSCarryForward`. A blank manifest
id refuses startup. The carrier's age bound comes from
`ESHU_AWS_CARRY_FORWARD_MAX_AGE`, a Go duration from `1h` to `720h` inclusive,
default `72h`. The worker reads it for the `aws` kind only, so an invalid
value is ignored by every other kind. A value outside the range, zero, a
negative value, or one that does not parse fails startup with an error naming
the variable: no value disables the bound. `awsCarryMaxAge` in
`aws_carry_config.go` holds the parse, and `aws_carry_config_test.go` pins it. `TestAWSCarryForwardIsWiredOnlyForAWS` pins the per-kind
wiring; the behavior is documented in
`go/internal/collector/extensionhost/awscarry/README.md`.

For the `scanner_worker` kind only, `scannerImageHostSeams` wires ADR-0001
split claim-plane derived image target lookup and scan-result receipt recording
(#13319): `extensionhost/scannerimage.DerivedImageTargetResolver` (composed
with `GoReachabilityTargetResolver` via `CombineDerivedTargetResolvers`) calls
`storage/postgres/scannerimage.Store.LookupAuthorizedTarget`
(`eshu_security.authorize_scanner_attempt_v2`) before launching an
`image://derived/` claim, and `extensionhost/scannerimage.OutcomeRecorder`
calls `Store.RecordScanResult` (`eshu_security.record_scanner_scan_result_v1`)
after `ClaimedService` durably commits the generation. Non-`image://derived/`
scopes (such as `go-reachability://`) bypass both seams with zero database
queries; `TestScannerImageHostSeamsWiredOnlyForScannerWorker` pins the wiring.

## Gotchas / invariants

- `ESHU_COMPONENT_HOME` is required and must point at the same registry the
  workflow coordinator used while planning work.
- Trust policy fails closed. The worker skips untrusted, revoked, incompatible,
  failed, disabled, or non-claim-capable activations.
- The process adapter reads a local activation config file. The raw path stays
  in registry state and is converted to a stable config handle before workflow
  rows or SDK claims see it.
- The optional activation `host` block is the only config content promoted into
  workflow planning. It may name `sourceSystem`, `scope.id`, and `scope.kind`
  so the SDK claim matches the external source instead of a synthetic component
  scope.
- The worker mints one host-owned GitHub App installation token per claim only
  when `ESHU_GITHUB_APP_ID`, `ESHU_GITHUB_APP_PRIVATE_KEY`, and
  `ESHU_GITHUB_APP_INSTALLATIONS` (a JSON object mapping scope IDs to
  installation IDs) are all set AND the claimed target opts in: a static target
  via `auth_mode: host_minted` on its `targets` entry (#10483), while a claim
  carrying a host-resolved derived target always consults the provider;
  otherwise the static config path applies with the provider never consulted.
  A derived Go reachability scope cannot be listed ahead of time, so it selects
  its installation through a `github-owner:<host>/<owner>` key, resolved from the
  remote in its run row. The host is part of the key because the token goes to
  that same remote. Unmapped static or derived pairs fail the claim as
  `auth_denied` with no mint.
  Malformed installations JSON fails startup closed. The App private key never
  crosses the extension stdio boundary. An activation must not define the
  `host_github_app_token` key itself while the provider is set: the host
  rejects that combination at startup, so the minted per-claim token is the
  only credential a host_minted target can spend.
- The worker supports `spec.runtime.adapter: process` and
  `spec.runtime.adapter: oci`. The OCI image is read only from the component's
  verified manifest artifact (digest-pinned and platform-matched); the
  activation config file supplies isolation knobs (`oci.network`, `oci.user`,
  `oci.env`, `oci.extra_args`, stdout/stderr limits) but never the image, so a
  config edit cannot repoint the worker at an unverified artifact. Publishing
  the reference image and remote-Compose execution proof are tracked separately
  (#1923/#2126).
- Claim retries, terminal failure, stale fencing, heartbeats, and completion
  are owned by `collector.ClaimedService`; do not bypass that boundary.
- `ESHU_COMPONENT_COLLECTOR_MAX_EXECUTION_DURATION` (default `30m`, or
  `ESHU_COMPONENT_COLLECTOR_CLAIM_LEASE_TTL` when larger) bounds satellite
  execution independently of `ESHU_COMPONENT_COLLECTOR_CLAIM_LEASE_TTL`
  (default `600s`), so heartbeating scans outlive a single lease TTL while
  heartbeat lease loss cancels the running satellite immediately (#12854).
- Detached component grandchildren (e.g. `setsid` telemetry sidecars that
  outlive their parent) reparent to this worker when it runs as container
  PID 1. `run()` wires `runtimecfg.StartOrphanReaper` before claiming work so
  adopted zombies are reaped instead of accumulating (#12408).

## Related docs

- `docs/public/extend/community-extension-authoring.md`
- `docs/public/reference/component-package-manager.md`
- `docs/public/deployment/service-runtimes.md`
- `docs/public/run-locally/docker-compose.md`

## Workflow Claim Store

By default this collector stays on the core Postgres workflow claim store.
It passes a `CoreOnlyReason` to `store.New` because its slot-scope resolver
reads `workflow_runs.requested_scope_set`, which only core Postgres holds.
Setting `ESHU_WORKFLOW_CLAIM_PLANE_URL` without the enabled flow below stops
startup with an error that names the variable and that reason (#8875).

### Enabled flow (eshu-hq/eshu#8877 leaf 1, default off)

Setting `ESHU_EXTENSIONHOST_CUTOVER_ENABLED` to a true Go boolean spelling
lifts the refusal for one designed path only, and only when every route is
bound:

- `ESHU_WORKFLOW_CLAIM_PLANE_URL` set: claims flow through the claim-plane
  client over `workflow.v1`, and commits take the plane commit fence pinned
  on that client.
- `ESHU_EXTENSIONHOST_CUTOVER_PRODUCER_ID` and
  `ESHU_EXTENSIONHOST_CUTOVER_PRODUCER_VERSION` set, both equal to the
  verified component manifest: the remote client proves under exactly that
  holder identity. A mismatch fails startup naming only the variable.
- Slot-scope, Go reachability derived-target, and Go reachability GitHub App
  installation-key run reads resolve `requested_scope_set` from the claim
  plane over `workflow.v1` `GetRunStatus` (mapping `not_found` to
  `workflow.ErrRunNotFound`), so derived runs admitted by
  `eshu-derived-planner` never consult core Postgres `workflow_runs`.
- Live-grant re-reads route through the cutover gate; the backing authority
  (the on-disk registry) is unchanged.

Any other URL-set state keeps the refusal, and any unrecognized flag
spelling fails startup. The grant-observer backing that makes seam grant
decisions visible to operators lands with the telemetry leaf (leaf 5):
the enabled client reports wiring (as activation) and emission decisions
to the worker's grant telemetry recorder, reusing
`eshu_dp_component_producer_grant_decisions_total` with no new metric or
label value, and a nil observer disables observation without changing any
outcome. Claim/commit lifecycle operations through
the cutover gate are exercised by the parity and concurrency leaves.
