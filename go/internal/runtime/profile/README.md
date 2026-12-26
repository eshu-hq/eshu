# Runtime Profile

## Purpose

Defines the closed `QueryProfile` and `GraphBackend` configuration enums and
strict parsers shared by the reducer, CLI commands, and local supervisor.

## Ownership boundary

Owns the canonical enum constants (`ProfileLocalLightweight`,
`ProfileLocalAuthoritative`, `ProfileLocalFullStack`, `ProfileProduction`,
`GraphBackendNeo4j`, `GraphBackendNornicDB`) and parsers
(`ParseQueryProfile`, `NormalizeQueryProfile`, `ParseGraphBackend`). Does not
own query HTTP handlers or graph driver setup.

## Exported surface

- `QueryProfile` — supported runtime evidence tier enum
- `GraphBackend` — supported graph backend adapter enum
- `ParseQueryProfile`, `NormalizeQueryProfile` — strict parser and normalizing helper for `ESHU_QUERY_PROFILE`
- `ParseGraphBackend` — strict parser for `ESHU_GRAPH_BACKEND`

See `doc.go` for the full godoc contract.

## Dependencies

- Standard library only (`fmt`, `strings`).

## Telemetry

None.

## Gotchas / invariants

- `ParseQueryProfile("")` returns `("", nil)` so callers can distinguish unset from invalid values.
- `ParseGraphBackend("")` returns `GraphBackendNeo4j` to match the canonical deployment and process default; managed local-embedded CLI commands still opt in to `GraphBackendNornicDB` explicitly.

## Related docs

- `docs/public/reference/source-layout.md`
