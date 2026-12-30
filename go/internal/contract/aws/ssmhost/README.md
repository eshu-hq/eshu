# go/internal/contract/aws/ssmhost

Decodes and assesses AWS SSM host inventory (`aws_ssm_host_application` and
`aws_ssm_host_platform`) fact envelopes into deterministic host stream verdicts.

Shared between `go/internal/storage/postgres/facts/ssmhost` and
`go/internal/reducer/ssmhost` without introducing an upward storage-to-reducer
dependency.

## Exports

- `Application`, `Platform`, `DecodeApplication`, `DecodePlatform`,
  `ApplicationStableKey`, `PlatformUID`, `PlatformStableKey`,
  `CanonicalApplicationRowHash`.
- `Bounds`, `HostKey`, `ApplicationObservation`, `PlatformObservation`,
  `HostStreamAssessment`, `ExtractObservations`, `AssessHosts`.
