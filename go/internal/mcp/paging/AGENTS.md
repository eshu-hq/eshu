# paging: contributor notes

- A walk from the first page must return every tool once, in input order. Keep
  `TestListBoundsPageByBytes` and `TestListBoundsPageByToolCount` proving it.
- Invalid cursors fail with `ErrInvalidCursor`. Never fall back to the first
  page.
- A changed cursor payload needs a new `cursorVersion`.
- Keep the package a leaf: it imports only `internal/mcp/contract/tool`.
