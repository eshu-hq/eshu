# go/internal/contract/incident/finding

Dependency-neutral incident-to-security-finding side-table contracts shared
between `go/internal/storage/postgres/incidentfinding` and
`go/internal/reducer/incidentfinding`.

## Exports

- `IncidentEvidence` — incident-side evidence fields read by the finding matcher.
- `KeyRow` — extracted finding key paired with its incident evidence.
