# Reducer extension host

`internal/reducer/extensionhost` runs out-of-process reducer plugins that speak
`reducer-sdk/v1alpha1`. The host owns the claim, the grants, and every graph
write. A plugin only reads facts and proposes intents.

## Flow

```mermaid
flowchart LR
  claim[Claim + facts] --> act[Activation gate]
  act --> run[Runner: OCI or process]
  run --> read[Strict NDJSON read]
  read --> plan[Admission plan]
  plan --> emit[Emission gate]
  emit --> write[Generic node and edge writers]
  read -.->|terminal telemetry| replay[runtime/replay]
```

Any error before the write step commits nothing.

## Surfaces and grants

| Class | Rule | Authorization |
| --- | --- | --- |
| core | Registered label, registered edge type, or finding kind with no `.` | Live `internal/contract/reducer` `ReducerGrant` for producer, version, surface, name, claim domain, and scope kind |
| namespaced | Label or edge type starts with the producer prefix (`dev.acme.widgets` becomes `dev_acme_widgets_`); finding kind is `<producerID>.<rest>` | Manifest declaration only |
| denied | Anything else | Never allowed |

- Grant reasons: `no_matching_grant`, `revoked`, `expired`, `domain_mismatch`,
  `scope_mismatch`, `grants_unreadable`, `not_namespaced`, and the allows
  `granted` and `namespaced`.
- A missing grant file means zero grants. A corrupt or unreadable store denies
  the entire run, including namespaced-only manifests.
- A claim domain that is a built-in reducer domain is refused.
- `CheckInstall` is the install gate. Reducer components are not yet
  installable: `componentType: reducer` is not accepted through `component.Registry.Install`.

## What reaches the graph

| Intent | Core surface | Namespaced surface |
| --- | --- | --- |
| Node upsert or retract | Generic node writer | Admitted, counted, not written |
| Edge upsert or retract | Generic edge writer | Admitted, counted, not written |
| Finding | Admitted, counted, not written | Admitted, counted, not written |

- Node upserts use `PreserveForeignOwner`; node retracts use `OrphanOnly`.
  Scope, `evidence_source` (`reducer/plugin/<producerID>`), and `rule_pack`
  come from the host.
- Identities must match a registered key group. Identity keys that are numeric
  in the graph (`line_number`, `function_line_number`, `order_index`) are
  refused because intent identities are strings.
- Edge upserts MERGE on `writer_key`, which the host stamps with
  `reducer/plugin/<producerID>` and refuses from a plugin
  (`WriterKeyProperty`). A core writer of the same type that keys on its own
  `writer_key` (the bundled `iam_can_assume` pack uses `iam_can_assume`) keeps
  a separate relationship on the same pair. Grant a core edge type only while
  every core writer of it is keyed; `pilot/writers_test.go` enforces this for
  `CAN_ASSUME`.
- Edge upserts also use `PreserveForeignOwner`: a relationship another writer
  owns between the same endpoints keeps its properties and provenance.
- Edge retract is exact-pair (`RetractEdgesByPairs`). It removes only the
  plugin-owned edge between the named source and target, fenced by scope,
  `evidence_source`, and `rule_pack`. A sibling edge from the same source to
  another target is never touched, and composite identities are supported.
- Two intents on the same node or the same exact edge (source, type, target) in
  one claim are an `ErrIntentCollision`. The comparison key length-prefixes
  every label, key, and value, so delimiters inside an identity value cannot
  make two different targets look equal.
- Truth level: confidence `>= 0.8` is derived, else heuristic. Never exact.
  `Input.InputTruthCeiling` of heuristic clamps everything.

## Telemetry

| Signal | Labels |
| --- | --- |
| `eshu_dp_reducer_extension_runs_total` | `outcome` |
| `eshu_dp_reducer_extension_grant_decisions_total` | `stage`, `decision`, `reason`, `surface` |
| `eshu_dp_reducer_extension_intents_total` | `intent_type`, `outcome` |
| `eshu_dp_reducer_extension_run_duration_seconds` | none |
| `eshu_dp_extensionhost_reducer_telemetry_drops_total` | `reason` |
| Span `reducer.extension.run` | component, domain, scope kind, attempt, outcome, `retract` events with the retraction key |

`retraction_key` is plugin-supplied free text. It appears in span events and
logs, never as a metric label. Metrics are counted per claim outcome, not per
key.

When a plugin exits with an error, the host logs `stderr_bytes` and
`stderr_truncated` only. The stderr text stays out of logs because a plugin can
echo claim data; this matches the collector host.

Full metric documentation lives in `docs/public/reference/telemetry/`.

## Tests

Tests launch the test binary as a real plugin subprocess (`helper_test.go`),
so stdout framing, environment scrubbing, and trace propagation are exercised
for real. The OCI runner is tested through its exec seam. `OCIRunner.ExtraArgs` is an
allowlist (`runner_args.go`): resource limits, `--label`, `--init`,
and `--stop-timeout` (`--log-driver` and `--log-opt` are excluded because daemon
log drivers run on the host network and bypass `--network none`). Every other flag is refused.

`OCIRunner.User` accepts a numeric non-root `uid` or `uid:gid` and refuses
everything else with `ErrConfig` before launch: uid or gid `0`, names, blank
text, and flag-like or malformed values. An unset `User` runs as
`65532:65532`. A bare `uid` runs as `uid:uid`, because a container runtime
gives a uid that is absent from the image's `/etc/passwd` the root group.

The live graph proof (`neo4j_live_test.go`, build tag
`live_neo4j_answer_truth`) runs the real writers against Neo4j: foreign-owned
nodes and edges survive plugin writes and retracts, an edge retract removes only
its own pair, and replay is idempotent.

The `pilot` subpackage is the end-to-end proof for the Tier-3 pilot in
`examples/reducers/iam-role-chain`: it builds the pilot as a standalone binary
and runs it through this host. See `pilot/README.md`.

## Contributor notes

- Fail closed. A grant-store error, a malformed stream, or an admission error
  commits zero intents. Never add a fallback that writes anyway.
- Fences come from the host. Scope, `evidence_source`, `rule_pack`, and truth
  level are never read from a plugin intent.
- Core surface authorization goes through `ClassifyReducerSurface` in
  `internal/contract/reducer`. Do not re-implement grant matching here.
- The host never stamps exact truth and never routes namespaced nodes, edges,
  or findings to a writer yet. Persisting them needs its own design.
- Metric labels are closed sets. Producer ids, label names, scope ids, and
  retraction keys go in spans and logs only.
- Do not import `collector/extensionhost`. Shared launch and replay code lives
  in `runtime/sandbox` and `runtime/replay`.
- A new failure class needs a typed sentinel in `errors.go`, a mapping in
  `runOutcome` (`telemetry.go`), and a decision in `Retryable`.
- After an SDK pin bump, check that `reducer.Telemetry` still matches the
  collector shape (`TestReducerTelemetryMatchesCollectorShape`) and that
  `stream.Read` still gets claim, quotas, and contract together: nil options
  silently skip checks.
