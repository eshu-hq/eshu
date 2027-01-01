# reducer/retirement/graphadapter

Package `graphadapter` adapts Eshu's production graph writers, Cypher
retirement builders (`storage/cypher`), and `querycontract.GraphQuery`
reader to the `runner.GraphPort` seam (S3).

## Ownership boundary

- Maps every `RetireDomainRetractByRepo` domain in `reducer/retirement`
  to the exact `evidence_source` values its production writer stamps and
  the row shape (`repo_id`, `scope_id`, or whole-scope `refresh` row)
  its `EdgeWriter.RetractEdges` branch binds.
- Drives dedicated graph writers (`SemanticEntityWriter`,
  `CodeTaintEvidenceWriter` reading UIDs from Postgres without pruning
  the ledger until S4 finalize, `GenericNodeWriter`/`GenericEdgeWriter`
  for `RuntimeDeclaration` repo-anchored retracts,
  `IncidentRoutingEvidenceWriter`, `ProvenanceEdgeWriter`, and
  `InfrastructurePlatformMaterializer`).
- Builds and executes the `G5`, `G5f`, `G5w`, `G5s`, `G5p`, and `G6`
  Cypher statements and the anchored `2z` residue-census arms.
- Wraps every graph error through `sourcecypher.WrapRetryableNeo4jError`
  so transient connectivity errors classify cleanly into
  `graph_unavailable` parks (unless the parent lease context itself is
  done).

## Telemetry

This package emits no metrics of its own. Graph statements stay on
`eshu_dp_neo4j_query_duration_seconds`, taint-ledger reads stay on
`eshu_dp_postgres_query_duration_seconds`, and stage outcomes are
recorded by `reducer/retirement/runner` on
`eshu_dp_repository_retirement_runner_stages_total`.
