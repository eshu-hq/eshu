# Read API Latency Gate: Seed Notes

Three steps in the [read API latency gate](read-api-latency-gate.md)'s seed phase
change what the sweep measures. Each is labelled in the seed log.

## Infra read model reconciliation

The seed phase runs `inventory.MirrorRepo` for each repository marked dirty by
`SeedContentEntities`'s bulk `COPY` into `content_entities`, deriving
`infra_resource_entities` and clearing `infra_resource_entity_dirty_repos`
before any core starts. `awaitInfraReadModel` and the truth-basis check guard
that `infra_resource_entity_dirty_repos` exists and holds zero dirty rows
before the sweep begins. The one-shot infra backfill runner was retired under
#12922 once all clusters completed `infra_resource_entities_v2`.

## Supports read model backfill (permanent stand-in)

The seed phase runs the product's `SupplyChainImpactSupportsBackfill` to
completion after the relational count check and before the winners rebuild,
then requires the supports read model to read ready. The reducer has owned this
backfill since the supports marker gated the findings serving route, but a real
reducer cannot run on the gate's seeded corpus. The seeded corpus holds no
finding facts in `fact_records` (a reject trigger refuses the kind), so the
sweep covers no pairs and the verification proves "no live finding fact lacks a
support" vacuously over `fact_records`; what makes that vacuous proof safe is
proved elsewhere, in the same seed: the supports were written by the production
maintainer (`SeedWinnersSupports` through
`WriteSupplyChainImpactFindingRows`), the count check pins the supports rows,
and the stand-in drains the fence, runs the product verify slices, and stamps
only through the fenced completion statement. The marker's `completed_at`
lands before the winners watermark, matching the production order (ready
supports, then winners). The report labels both legs' identity blocks
`supports_backfill: gate_stand_in`. The findings route numbers describe an
install that holds the marker. That the reducer records the marker is proved
elsewhere, by the product live suite for the backfill
(`TestSupplyChainImpactSupportsBackfillLive` in
`go/internal/storage/postgres`); that the stand-in drives this seeded corpus
to ready is proved by the gate's own live test,
`TestBackfillSeededSupportsReadModelDrivesSeededSupportsToReadyLive` in
`go/cmd/read-api-latency-gate`.

## VACUUM (ANALYZE) after the bulk seed

The seed ends with one statement, `VACUUM (ANALYZE)`, over every table it
bulk-writes: the seven relational tables the seed counts back
(`ingestion_scopes`, `scope_generations`, `fact_work_items`, `fact_records`,
`shared_projection_intents`, `content_entities`, `content_files`) and the three
read-model tables it fills first, `supply_chain_impact_finding_supports` (the
supports-backfill stand-in), `infra_resource_entities` (derived by
reconciling seeded dirty repositories) and `supply_chain_impact_canonical_winners` (the winners rebuild). It
runs after the last bulk Postgres write and before the sweep, and never as
`VACUUM FULL`. Tests pin the statement, the table list, the call order and that a
failure fails the seed.

The reason is the visibility map. The entity search walk's second arm is an Index
Only Scan over the first 1,000 index entries, and it visits the heap for every row
whose page is not marked all-visible. Autovacuum sets those bits asynchronously
after the bulk load, so before this step the walk's cost depended on how far
autovacuum had got when the sweep began: on one seeded database, 754 heap fetches
and 512 buffers as seeded, and 0 heap fetches and 32 buffers after a `VACUUM`,
with the same plan. That is the spread (396, 400, 642, 884 and 889 blocks across
five separately seeded runs) the entity row of the work tables could not hold
([#11224](https://github.com/eshu-hq/eshu/issues/11224)). A production database is
vacuumed in steady state, so the gate measures that state on purpose (#11170).
