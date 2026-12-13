# OpenAPI read-route conformance

## Purpose

This package is a test-only gate. It fails when a read-only HTTP route in the
served OpenAPI document returns a list without declaring bounded pagination,
and when a route is called scalar without proof. The MCP sibling,
`internal/mcp/conformance`, gates the read-only tools with the same facet
vocabulary and reads this package's scalar allowlist.

## What the gate measures

For every operation in `openapi.Spec()`:

- The route must have a row in `go/cmd/eshu-local-api/CUTOVER_OWNERSHIP.md`.
  Rows with `channel=mutation` are skipped. Only `GET /api/v0/docs` and
  `GET /api/v0/redoc` may have a row without an operation.
- A read route is compliant when it declares all of these:
  - a `limit` input (or the alias in `testdata/limit_aliases.json`) that is an
    integer with `minimum >= 1` and `maximum > 0`
  - a continuation input: `cursor`, `offset`, `rank_cursor`, `after_*`, or
    the alias in `testdata/continuation_aliases.json`
  - a 200 schema whose top-level `pagination` is
    `{"$ref": "#/components/schemas/PaginationMetadata"}`
- Inputs are query and path parameters plus top-level JSON request-body
  properties, with `$ref` and `allOf` resolved.

## Ledgers

All four files are canonical JSON (sorted keys, two-space indent, trailing
newline). The gate rejects any other formatting.

- `testdata/scalar_routes.json` lists the routes that return one item, a
  count, a probe, a non-JSON document, or a computation over the request.
  Each row has a `category`, a `reason`, and `arrays`: the array properties
  measured in the 200 schema at the top level and one level down. A row
  fails when its route declares any limit, continuation, or pagination input
  or output, or when its arrays differ from the measured ones. A row with
  arrays also needs a `bound` citation (`path:line` from the repository root)
  that names the code capping them.
- `testdata/pending_routes.json` maps each known gap to its exact missing
  facets: `limit_param_absent`, `limit_not_integer`, `limit_minimum_absent`,
  `limit_minimum_zero`, `limit_maximum_absent`, `limit_maximum_nonpositive`,
  `continuation_absent`, `response_pagination_absent`, or
  `nested_array_bound_unproven` (a route that declares nothing list-like but
  returns arrays whose bound has not been cited). A row that no longer
  matches its route fails, and so does a row whose route is fully fixed.
- `testdata/limit_aliases.json` names the page-size input of a route that
  does not call it `limit`, with a reason.
- `testdata/continuation_aliases.json` names the continuation input of a
  route that resumes by some other input, such as the `byte_offset` of a
  byte-window read, with a reason. The alias counts only for its own route.
  It must name a declared integer input with `minimum >= 0` that is not a
  canonical continuation name and not the route's limit input.

## Shrink-only rule

Adding a row to the pending ledger would also turn the gate green, so the
pending ledger may only shrink. When `ESHU_PAGINATION_LEDGER_BASE` names a
git revision, the shrink test compares the ledger with the copy at that
revision and fails on any new row or new facet. A ledger that does not exist
at the base is the landing case. When the variable is unset the test skips
and says why; CI must set it to the merge-base with `origin/main`.

## Fixing a pending route

Make the handler emit what the spec declares first, with a handler test that
proves it, then change the OpenAPI fragment, then delete or shrink the row.
Do not add a declaration the handler does not honor, and do not narrow a
published `minimum: 0` while the handler still accepts 0.

## Running it

```bash
cd go && go test -count=1 ./internal/query/openapi/conformance/
ESHU_PAGINATION_LEDGER_BASE="$(git merge-base HEAD origin/main)" \
  go test -count=1 -run TestPendingLedgerOnlyShrinksAgainstBase ./internal/query/openapi/conformance/
```

## Related docs

- [OpenAPI assembly](../README.md)
- [MCP tool conformance](../../../mcp/conformance/README.md)
