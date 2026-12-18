# internal/mcp/result/page

Budget paging and truncation hints for MCP tool responses.

## Contract

- `Collection` returns the array a response's offset addresses, or refuses.
  Refusal keeps the `mcp_response_over_budget` error. It refuses cursor-paged
  responses (only an object cursor holding `offset` alone is accepted), a
  `rank_walk` page, two candidate arrays, a `count` that matches no array, and
  keys outside the known row keys.
- The caller must also prove the tool forwards `offset` to its route.
- `Trim` keeps a prefix of the offset order (or keyset order when
  `Input.KeysetCursor` is set, such as `list_cloud_resources`) and rewrites
  `count`, `truncated`, `next_offset` (removed for keyset), `next_cursor`,
  `pagination.returned`, `has_more`, `next_args`, `budget_page`,
  `response_hints`, and `truth.omissions`. It never emits an offset above the
  tool's maximum and fails closed if a keyset cursor cannot be minted.
- Aggregates the handler computed over the full page (other than the clip
  counts) are not recomputed; `budget_page` states how many rows were cut.
- `Annotate` adds `response_hints` to a response that reports
  `truncated: true` by itself.
