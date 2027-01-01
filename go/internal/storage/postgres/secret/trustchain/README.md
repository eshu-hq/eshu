# storage/postgres/secret/trustchain

`trustchain` owns the Postgres evidence loader, anchor decoder, and
graph-projection follow-up writer for the `secrets_iam_trust_chain` reducer
domain.

## Ownership boundary

- `evidence_loader.go` (`EvidenceLoader`, `NewEvidenceLoader`,
  `SeedFactLister`) loads the triggering scope generation via `SeedFactLister`
  (wired to `facts/store.FactStore` in `internal/app/reducer/handlers/wiring.go`)
  and expands across active generations up to 4 frontier-only passes over the
  partial index `fact_records_secrets_iam_trust_chain_idx` (defined in
  `schema_fact_records_indexes.go` / `001_baseline.sql`).
- `anchor_decode.go` decodes secrets/IAM envelopes directly through
  `sdk/go/factschema` and `pgshared.FactschemaEnvelope`, returning
  `*pgshared.FactDecodeError` on invalid anchor payloads so malformed facts stay
  terminal and operator-visible.
- `graph_projection_followup.go` (`SecretsIAMGraphProjectionFollowUpWriter`,
  `NewSecretsIAMGraphProjectionFollowUpWriter`) enqueues one idempotent
  `secrets_iam_graph_projection` intent via `queue/reducer` once trust-chain
  read models commit.

## Dependencies

Depends only on `db`, `backfill`, `pgshared`, `queue/reducer`, `facts`,
`facts/identity`, `contract/domain`, `contract/projector`, `contract/secrets/iam`,
and `sdk/go/factschema`. Production code never imports the parent
`storage/postgres` package.

## Telemetry

This package emits no standalone metrics or spans; reducer handler telemetry
measures load and follow-up duration and outcomes.
