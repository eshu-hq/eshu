# query/deploy/config

`config` (`query/deploy/config`) owns the bounded HTTP query handler for
`POST /api/v0/deployment-config/query` under capability
`code_search.content_search`.

## Contract

- Filters by `repo_id` (via `selector.ResolveExactForAccess`),
  `service_id` / `service_name` (via Neo4j `(w:Workload)<-[:DEFINES]-(r:Repository)`
  and `w.repo_id`, intersected with `RepositoryAccessFilterFromContext`),
  optional `config_kind` (`datasource`, `jndi_resource`, `servlet_declaration`,
  `secret_reference`), optional `provider` (tolerant of unknown future enum
  values), `jndi_name`, and `host`.
- Returns standard `{data, truth}` envelopes via `querycontract.WriteSuccess`
  with keyset pagination (`limit` default 50, max 200) ordered deterministically
  by `(repo_id, relative_path, start_line, entity_id)`.
- Empty caller grants (`access.Empty()`) and empty service-to-repository
  intersections return empty pages without querying Postgres.
- Unconditionally withholds `source_cache` and rejects unknown request fields.
