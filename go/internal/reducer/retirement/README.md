# Retirement plan tables

This package holds the Deliverable 2 retirement plan tables (#8659): the
per-domain graph-retraction classification (`plan.go`), the per-table
Postgres disposition census (`census.go`), and the partition-lease domain
classification for the 2b' barrier wait (`plan.go`).

All three tables are closed. The tests fail when a reducer domain, a
schema table, or a lease writer is added without a classification, so new
writers cannot slip past the retirement path silently. When a test here
fails on a new row, classify the row with a reason that cites its source
check — a row without one is a guess.

## For agents

- Read `doc.go` for the package contract, then the table you are
  changing.
- The domain table's union is `KnownDomains` plus `ProjectionDomains`
  plus `DomainSearchVectorBuild` (see the test comment for why the last
  one is explicit).
- The Postgres dispositions live in `census.go`; the
  live census test in `go/internal/storage/postgres` proves coverage
  against the migrated schema.
- Keep files under 500 lines; split the table before it approaches the
  limit.
- `relationship_maintenance_backstop` (`go/internal/reducer/maintenance/backstop`) is classified under `RetirementLeaseMaintenance`: idle shards release partition leases immediately after each bounded window tick, and retirement never stalls behind transient backstop shard claims.
- Work item and documentation graph ownership (#12263) is scope-keyed. `DocumentationDocument` and `WorkItem` nodes carry one owning `scope_id` and `evidence_source`. Their writers remove them only through a fenced tombstone or a complete-generation sweep. Repository retirement purges the scope with no later generation, so neither path can run again. The G5s cascade (`BuildRetirementScopeNodeRetractStatements` in `go/internal/storage/cypher/retractable_node_labels.go`) DETACH DELETEs both labels per tombstone scope through the `documentation_document_scope_id` and `work_item_scope_id` indexes. The 2z census counts them as `documentation_document_residue` and `work_item_residue`. A `WorkItem` scope is a Jira site scope (`partition_key` `jira:...`) that `retirementScopesOfRepoSQL` never captures, so that arm is a no-op kept for a truthful census. `documentation_edges` retracts `DOCUMENTS` and `DOCUMENTS_REPO` over the tombstone scopes.
- Supply-chain ownership is bounded by anchor (#12258). `CIRun`, `CIDeployment`, and `SecurityAlert` carry the owning `repository_id`, so the G5w cascade (`go/internal/storage/cypher/retirement_retract.go`) deletes them with the repository, backed by the `*_repository_id` indexes. `SBOMDocument` and `Attestation` hang off digest-keyed `ContainerImage` nodes that several repositories share, so repository retirement leaves them alone and their own tombstone facts retract them.
