# storage/postgres/deploy/config

`config` (`storage/postgres/deploy/config`) provides the bounded Postgres read store over
`content_entities` for `deploy_config` structural entities (`datasource`,
`jndi_resource`, `servlet_declaration`, `secret_reference`).

## Invariants

- Every SQL query anchors on the partial index predicate
  `entity_type = 'Variable' AND metadata->>'config_kind' IN ('datasource', 'jndi_resource', 'servlet_declaration', 'secret_reference')`.
- Queries always select `'' AS source_cache` and `Store.List` additionally
  clears `item.SourceCache = ""` in Go so no source body ever leaves the store.
- Tolerant provider reading: unknown `metadata->>'provider'` values on
  `secret_reference` rows are returned unfiltered unless the caller passes an
  explicit `provider` filter.
- Deterministic keyset order `(repo_id, relative_path, start_line, entity_id)`
  with `LIMIT limit + 1` pagination (`DefaultLimit = 50`, `MaxLimit = 200`).
