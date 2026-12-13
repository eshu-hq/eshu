# MCP tool conformance

## Purpose

This package is a test-only gate over the MCP tool surface. Every check runs
through the exported `mcp.NewServer` transport (`POST /mcp/message`) against a
recording fake query API, so it measures what a client sees rather than
calling unexported dispatch code.

## Gates

- List pagination (`pagination_test.go`): every `mcp.ReadOnlyTools()` tool
  is compliant (an integer `limit` with `minimum >= 1` and `maximum > 0`, or
  the alias in `testdata/limit_aliases.json`, plus `cursor`, `offset`,
  `rank_cursor`, an `after_*` argument, or the alias in
  `testdata/continuation_aliases.json`), on the scalar allowlist, or on the
  pending ledger. A continuation alias counts only for its own tool and must
  name a declared integer argument with `minimum >= 0` that is neither a
  canonical continuation name nor the tool's limit argument. The gate calls each tool once and records the OpenAPI
  operation it reaches. A scalar row must name that operation as
  `backing_route`, and the operation must be on the HTTP scalar allowlist in
  `internal/query/openapi/conformance/testdata/scalar_routes.json`. A tool
  that declares no list argument but reaches a route that is not proven
  scalar is pending with `backing_route_not_scalar`.
- Annotations and schemas (`annotations_test.go`): all read-only tools plus
  `find_tool` and `call_tool` have a title, `readOnlyHint` true,
  `destructiveHint` false, `idempotentHint` true, `openWorldHint` false, no
  `outputSchema`, a `fields` array of strings, an object input schema with no
  top-level `oneOf`, `anyOf`, `allOf`, `enum`, or `not`, and no
  `minimum > maximum` or negative `maximum` anywhere.
- `tools/list` (`listing_test.go`): the full surface returns a first page with
  `nextCursor`. Every page on every surface holds at most `paging.MaxTools`
  tools and `paging.MaxBytes` bytes. Walking `nextCursor` reproduces
  `ReadOnlyTools()` in order. Cursors the server did not issue get JSON-RPC
  `-32602`.
- Response budget (`budget_test.go`): each tool that declares `offset` turns
  an oversized offset page into a cut page within 64 KiB. The cut page has
  `truncated`, `next_offset`, re-minted `pagination`, and `response_hints`. An
  oversized result with no row array, called directly or through
  `call_tool`, answers `mcp_response_over_budget` within the budget.
  `find_tool` at its largest limit, and `call_tool` rejections (unknown tool,
  invalid arguments, oversized name), also fit, and the rejections never
  reach the query API.

## Ledgers

The ledgers are canonical JSON and use the same facet names as the HTTP gate.
`testdata/pending_tools.json` must match the measured facets exactly. It may
only shrink against `ESHU_PAGINATION_LEDGER_BASE` (see the HTTP gate README).
`selectorSeeds` in `harness_test.go` supplies the one-of selector for tools
that check it in code instead of in `required`.

## Running it

```bash
cd go && go test -count=1 ./internal/mcp/conformance/
```

`ESHU_MCP_RESPONSE_BYTE_BUDGET` must be unset. The budget tests assume the
default 64 KiB.

## Related docs

- [MCP package](../README.md)
- [OpenAPI read-route conformance](../../query/openapi/conformance/README.md)
