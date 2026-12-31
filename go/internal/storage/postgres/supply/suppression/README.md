# storage/postgres/supply/suppression

`suppression` owns the Postgres immutable-generation store for operator
vulnerability suppressions.

## Ownership boundary

- `store.go` (`VulnerabilitySuppressionStore`,
  `NewVulnerabilitySuppressionStore`, `VulnerabilitySuppressionMutation`,
  `VulnerabilitySuppressionMutationResult`) validates incoming
  `vulnerability.suppression` payloads through `factschema`, serializes updates
  behind `FOR UPDATE` on `operator:vulnerability_suppressions`, creates a
  deterministic successor generation when the suppression set changes or
  recovers from a failed generation, persists the complete suppression set via
  `facts/streaming`, and enqueues projector work via `queue/projector` in one
  transaction.

## Dependencies

Depends only on `db`, `facts/payload`, `facts/streaming`, `queue/projector`,
`facts`, and `sdk/go/factschema`. Production code never imports the parent
`storage/postgres` package.

## Telemetry

This leaf emits no metrics, spans, or logs directly; mutation spans and
outcome attributes are recorded by the caller layer around
`VulnerabilitySuppressionStore.Upsert`.
