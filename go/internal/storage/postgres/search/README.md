# Search document and vector stores

## Purpose

Owns the Postgres stores that read curated search documents and drive the
search-vector build. The document store lists a scope's active documents,
overlaying a delta generation over its verified base lineage in SQL. The
pending stores list scopes that still owe a document projection or a vector
build. The projection-state and vector scope-state stores hold the
fence-and-CAS build state, and the vector metadata and value stores persist
embedding rows with fenced batch writes.

## Ownership boundary

This leaf owns its SQL, query builders, and row scanning. It does not decide
when builds run: the reducer's search handlers and the vector builder call
these stores, and the projector sweep enqueues pending scopes. It never
writes BM25 index rows; the reducer projection writer owns
`eshu_search_index_terms` and `eshu_search_index_documents`, and the nested
`search/index/retention` leaf owns their deletion lifecycle.

Callers import this leaf directly; the `postgres` root package keeps no
aliases for these stores.

## Exported surface

- Documents: `EshuSearchDocumentStore`, `NewEshuSearchDocumentStore`,
  `NewEshuSearchDocumentReader`, `EshuSearchDocumentFilter`,
  `EshuSearchDocumentRow`, `EshuSearchDocumentFactKind`,
  `EshuSearchVectorDocumentFilter`, `EshuSearchVectorDocumentScope`,
  `EshuSearchVectorDocumentBatchFilter`, `BuildEshuSearchDocumentQuery`,
  `BuildEshuSearchDocumentDeltaOverlayQuery`,
  `NormalizeEshuSearchDocumentFilter` (query builders exported so live
  EXPLAIN proofs plan-check the shipped statements)
- Pending scopes: `EshuSearchDocumentPendingStore`,
  `NewEshuSearchDocumentPendingStore`, `EshuSearchVectorPendingRequest`,
  `EshuSearchVectorPendingScope`
- Projection state: `EshuSearchDocumentProjectionState`,
  `EshuSearchDocumentProjectionStateStore`,
  `NewEshuSearchDocumentProjectionStateStore`,
  `EshuSearchDocumentProjectionStateSchemaSQL`
- Source loading: `EshuSearchDocumentSourceLoader`,
  `NewEshuSearchDocumentSourceLoader`
- Vector scope state: `EshuSearchVectorIdentity`,
  `EshuSearchVectorScopeState`, `EshuSearchVectorScopeStateStore`,
  `NewEshuSearchVectorScopeStateStore`,
  `EshuSearchVectorScopeStateSchemaSQL`, `SeedSearchVectorScopeState`,
  `SeedSearchVectorScopeStateResult`
- Vector build readiness: `EshuSearchVectorBuildIdentity`,
  `EshuSearchVectorBuildReadyStore`, `NewEshuSearchVectorBuildReadyStore`
- Vector metadata: `EshuSearchVectorBuildState` and its closed constants,
  `EshuSearchVectorMetadata`, `EshuSearchVectorMetadataFilter`,
  `EshuSearchVectorStatusRequest`, `EshuSearchVectorStatus`,
  `EshuSearchVectorMetadataStore`, `NewEshuSearchVectorMetadataStore`,
  `EshuSearchVectorMetadataReader`, `NewEshuSearchVectorMetadataReader`,
  `EshuSearchVectorMetadataSchemaSQL`
- Vector values: `EshuSearchVectorValue`, `EshuSearchVectorValueFilter`,
  `EshuSearchVectorValueStore`, `NewEshuSearchVectorValueStore`,
  `EshuSearchVectorValueReader`, `NewEshuSearchVectorValueReader`,
  `EshuSearchVectorValuesSchemaSQL`

See `doc.go` for the contract.

## Dependencies

- `internal/storage/postgres/db` for the database contracts every store
  takes.
- `internal/storage/postgres/deltachain` for delta lineage resolution and
  the search-document chain overlay query.
- `internal/storage/postgres/array` for float-vector column handling.
- `internal/storage/postgres/internal/pgshared` for filter normalization.
- `internal/search/docs` for the search document payload contract.
- `internal/contract/projector` and `internal/telemetry` for pending-scope
  identity and the source loader's log keys.
- Tests only: `internal/storage/postgres` for bootstrap in live proofs, and
  `internal/storage/postgres/fake` for hermetic store tests.

## Gotchas / invariants

- A delta-active document read must resolve its lineage through deltachain
  and fail closed when no usable base exists; never fall back to reading the
  delta generation alone.
- Every scope-state mutation is a compare-and-swap on scope, generation,
  embedding identity, projection revision, and build fence. A stale fence
  loses quietly (false, no error) by design; callers must not retry it as a
  fresh build without taking a new fence.
- Fenced batch writes revalidate the fence in the write statement, on the
  writer, even when the pending read ran on a standby.
- Pending-scope queries must stay off `fact_records` scans; they read the
  projection and scope-state tables joined to scope generations.
