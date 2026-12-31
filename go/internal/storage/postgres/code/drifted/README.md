# storage/postgres/code/drifted

`drifted` owns the Postgres candidate-pair evidence loader and active drifted
finding read store for the `code_drifted` near-duplicate detection domain.

## Ownership boundary

- `evidence.go` and `evidence_sql.go` (`PostgresCodeDriftedEvidenceLoader`)
  run the five per-repository nomination, member-hydration, exclusion-count,
  equality-duplicate-count, and band-bucket-stats queries over
  `code_fingerprint_band`, `code_function_fingerprint`, and `content_entities`
  without touching `source_cache`.
- `findings.go` (`PostgresCodeDriftedFindingStore`) reads active,
  non-tombstoned `reducer_code_drifted_finding` rows from `fact_records` joined
  to `ingestion_scopes.active_generation_id`, decoding payloads through
  `factschema.DecodeReducerCodeDriftedFinding`.

## Dependencies

Depends only on `array`, `db`, `facts/payload`, `internal/pgshared`, `facts`,
`contract/code/divergence`, `contract/code/divergence/suppress`, `telemetry`,
`sdk/go/factschema`, and `sdk/go/parsercontract/fingerprint`. Production code
never imports the parent `storage/postgres` package.

## Telemetry

`PostgresCodeDriftedEvidenceLoader.LoadCandidates` wraps the candidate load in
the `reducer.code_drifted_evidence_load` span when `Tracer` is set and logs
`WARN` (`code drifted member shingle decode failed`,
`failure_class=shingle_decode`) via `Logger` when a persisted shingle set fails
to decode.
