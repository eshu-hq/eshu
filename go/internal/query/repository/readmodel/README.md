# Repository read-model package

## Purpose

`readmodel` holds the repository identity and page-shaping reads for the
repository handler family (Issue #6060, lane B; nested under `repository/`
for #6642 Part D): repository ref/branch resolution (`refs.go`),
cursor-paged ref reads (`refs_page.go`), repository name lookup
(`name_lookup.go`), and bounded list-page shaping (`list_page.go`). These
reads sit below the handler orchestration in `repository` and beside the
ContentReader read-model files that stay in the query root.

## Layout

- `doc.go` — the godoc contract.
- `list_page.go` — the bounded list-page type and its constructors/response
  builder (`ListPage`, `ListPageFromRequest`, `ListResponse`,
  `PageRepositoryMaps`).
- `name_lookup.go` — `QueryRepositoryNamesByID`, the graph name lookup by id.
- `refs.go` — the `Ref` alias and ref/branch resolution
  (`Refs`, `RefsDefaultBranch`, `RefEntry`, `ValidateSelectedRepositoryRef`),
  plus the ref selector verdict (`RefVerdict`, `RefNotIndexedCode`,
  `RefMetadataUnavailableCode`).
- `refs_page.go` — the cursor-paged ref stream (`RefPageCursor`,
  `EncodeRepositoryRefPageCursor`/`DecodeRepositoryRefPageCursor`,
  `RefSortKey`, `RefKeyLess`, `SortRepositoryRefsForPaging`,
  `RefPageWindow`, `RefWindowEntries`, `RefsContainTag`).
- `tree_page.go` — keyset cursor pagination for `GET /api/v0/repositories/{repo_id}/tree`
  (`TreePageDefaultLimit`, `TreePageMaxLimit`, `TreePageCursor`,
  `EncodeRepositoryTreePageCursor`/`DecodeRepositoryTreePageCursor`,
  `TreeEntryKeyLess`, `TreePageWindow`).

## Ref selector verdict

`ValidateSelectedRepositoryRef` returns a `RefVerdict`. The zero value accepts
the selector: a blank selector, the indexed commit itself, or any captured ref
whose head is the indexed commit. A rejected verdict carries the status to
answer (`404` when no captured ref names the selector, `409` otherwise), the
stable conflict code, a fixed message, the trimmed selector, the indexed
commit, and the head of the first stale ref the selector matched.
`ConflictDetails` renders the `409` packet the handler writes. A name shared
by a branch and a tag is accepted when either sits at the indexed commit.

## Ownership boundary

This package owns read shaping, not handler orchestration: pages, cursors,
and identity resolution. It imports only the standard library, `net/http`,
and `querycontract`. It never imports `repository`, `repositoryartifacts`,
or the query root, including its own parent package `repository`: package
`repository` imports this leaf, so a back-import cycles. Both `repository`
and the staying root package consume it; the dependency arrow points one
way.

## Exported surface

The exported surface is described in [doc.go](doc.go). The page type and
its constructors, the ref readers, and name lookup are exported because the
`repository` package and staying root callers use them. Unexported helpers
stay unexported; cross-package test pins go through `testutil` or
`querycontract`.

## Move evidence (#6642 Part D)

This package nested here verbatim from a glued top-level compound-name
package (`repositoryreadmodel`), splitting it into a directory per
`docs/internal/naming.md` rules 2, 3, and 4: only the package clause, the
file names (`repository_list_page.go` -> `list_page.go`,
`repository_name_lookup.go` -> `name_lookup.go`, `repository_refs.go` ->
`refs.go`, `repository_refs_page.go` -> `refs_page.go`, dropping the
package-name stutter), the destuttered exports that repeated the
`repository`/`readmodel` package-name pair (`RepositoryRef` -> `Ref`,
`RepositoryRefs` -> `Refs`, `RepositoryRefEntry` -> `RefEntry`,
`RepositoryRefsDefaultBranch` -> `RefsDefaultBranch`,
`RepositoryRefPageCursor` -> `RefPageCursor`, `RepositoryRefPageDefaultLimit`
-> `RefPageDefaultLimit`, `RepositoryRefPageMaxLimit` -> `RefPageMaxLimit`,
`RepositoryRefPageCursorVersion` -> `RefPageCursorVersion`,
`RepositoryRefSortKey` -> `RefSortKey`, `RepositoryRefKeyLess` ->
`RefKeyLess`, `RepositoryRefPageWindow` -> `RefPageWindow`,
`RepositoryRefWindowEntries` -> `RefWindowEntries`,
`RepositoryRefsContainTag` -> `RefsContainTag`, `RepositoryListPage` ->
`ListPage`, `RepositoryListDefaultLimit` -> `ListDefaultLimit`,
`RepositoryListMaxLimit` -> `ListMaxLimit`, `RepositoryListMaxOffset` ->
`ListMaxOffset`, `RepositoryListPageFromRequest` -> `ListPageFromRequest`,
`RepositoryListResponse` -> `ListResponse`), and the eight importers' import
paths differ. Exported identifiers that contain `Repository` mid-name
rather than as a leading stutter were left unchanged
(`EncodeRepositoryRefPageCursor`, `DecodeRepositoryRefPageCursor`,
`SortRepositoryRefsForPaging`, `ValidateSelectedRepositoryRef`,
`QueryRepositoryNamesByID`) -- out of the Part D destutter scope, which
targeted identifiers beginning with `Repository`; a follow-up may revisit
these for full rule-4 compliance. No read behavior, response envelope,
paging bound, or cursor semantics changed.

## Dependencies

Standard library, `net/http`, `pagination`, and `querycontract` only, plus
`testutil` in tests. No handler packages, no graph drivers.

## Verification

Run focused `readmodel` tests, then `repository` and root `query` suites.
Changes here touch only read shaping: response envelopes, bounds, and
truncation semantics must not change.
