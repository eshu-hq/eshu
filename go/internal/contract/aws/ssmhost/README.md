# go/internal/contract/aws/ssmhost

Decodes and assesses AWS SSM host inventory (`aws_ssm_host_application` and
`aws_ssm_host_platform`) fact envelopes into deterministic host stream verdicts.

Shared between `go/internal/storage/postgres/facts/ssmhost` and
`go/internal/reducer/ssmhost` without introducing an upward storage-to-reducer
dependency. Callers convert their durable fact envelopes into the narrow
Layer-0 `EnvelopeView` view at the boundary, so this package imports neither
`go/internal/facts` nor `go/internal/facts/cloud`; `facts/cloud` keeps the
fact-kind declarations and aliases the assessment types defined here.

## Exports

- `EnvelopeView`, `ApplicationFactKind`, `PlatformFactKind` — the narrow input
  view and the two fact kinds the decoders accept.
- `Application`, `Platform`, `DecodeApplication`, `DecodePlatform`,
  `ApplicationStableKey`, `PlatformUID`, `PlatformStableKey`,
  `CanonicalApplicationRowHash`.
- `Bounds`, `HostTuple`, `HostKey`, `ApplicationObservation`,
  `PlatformObservation`, `HostStreamAssessment`, `ExtractObservations`,
  `AssessHosts`, `AssessHostsWithSkipped`, `PlatformContentConflict`,
  `SkipTombstone`.
- `StreamAssessment`, `ApplicationViewRow`, `PlatformViewRow`,
  `AssessApplicationStream`, `AssessPlatformStream`, `SkewPairs` — the pure
  per-stream freshness/coherence verdicts `facts/cloud` re-exports as its
  `SSMHost*` names.
