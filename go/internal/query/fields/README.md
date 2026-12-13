# internal/query/fields

Sparse-fieldset projection shared by the HTTP API (`?fields=a,b.c`) and the MCP
`fields` tool argument.

## Contract

- `Parse` and `FromRequest` reject a path with characters other than letters,
  digits, `_`, `-`, and `.`, an empty segment, more than `MaxDepth` (4)
  segments, or more than `MaxFields` (64) paths.
- `Set.Project` takes a decoded JSON value and returns a copy. Rows of each
  collection key, and of each list inside a `buckets` or `*_buckets` object,
  are projected; every other top-level key stays. A response with no such rows,
  or whose requested roots all name present top-level keys and no row field, is
  projected there, keeping pagination, truncation, cursor keys, and empty
  collections. When nothing matches in that mode, the response is returned
  unchanged.
- Rows keep `page_position`, `source_cache_clipped`, and `docstring_clipped`,
  and `entity_id` on a `rank_walk` page, because the MCP response budget reads
  them.
- A path that matches nothing is omitted silently from each row, with no empty
  `{}` or `[]` left in its place. An empty source list stays, and a partly
  matched list keeps its length. Rows are never removed, so row counts stay
  visible.

## HTTP

`querycontract.WriteSuccess` applies the parameter to a 2xx response only when
it is present, and answers `400 invalid_argument` for a malformed value. Routes
that write with `WriteJSON` directly are not projected, and the parameter is not
listed per route in the OpenAPI document.

## Dependencies

Standard library only. Do not import other Eshu packages: `querycontract`
imports this package.
