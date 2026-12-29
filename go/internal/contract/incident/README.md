# go/internal/contract/incident

Dependency-neutral incident routing, repository correlation, and incident URL
contracts shared between `go/internal/storage/postgres`,
`go/internal/storage/postgres/incident`, `go/internal/reducer/incident`, and
`go/internal/reducer/workitem/graphmodel`.

## Exports

- `IncidentRoutingDeclaredEvidence`, `DecodeIncidentRoutingDeclaredEvidence`,
  `IncidentRoutingRawEvidence[E any]`.
- `AppliedPagerDutyServiceRouting`, `BackendRepositoryResolution`.
- `IncidentURL`.

## Subpackages

- `finding/` — incident-to-security-finding evidence and key-row records.
