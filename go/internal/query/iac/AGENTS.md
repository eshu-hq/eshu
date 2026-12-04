# AGENTS.md — internal/query/iac guidance for LLM assistants

## Read first

1. `doc.go` — package contract, import boundary (must not import root package
   `query`), and the routes this family owns.
2. `../iac_alias.go` — root's compatibility shim: every pre-move exported
   type, the two Part C capability-string mirrors, and thin forwarders for
   the symbols staying root files and tests still need.
3. `capabilities.go` — the nine owned capability IDs' `Support()` contracts
   and the two Part C mirror constants; `../capability_lockstep_iac_test.go`
   pins both sides equal.
4. `../contract/capability_matrix.go` (Part C, do not edit) — the canonical
   registration of seven of this family's nine owned capability rows
   (lines 200-248); `../contract/replatforming_ownership.go:15` and
   `../contract/replatforming_rollups.go:14` (also Part C, do not edit)
   register the other two owned rows (`ReplatformingOwnershipCapability`,
   `ReplatformingRollupsCapability`) — this family reads those two strings
   through root's forwarding consts in `iac_alias.go`.
   `../contract/replatforming.go:21,28` (also Part C, do not edit) registers
   the two capabilities this family gates but does not own
   (`ReplatformingPlanReadinessCapability`, `ReplatformingSelectorInventoryCapability`).

## Invariants this package enforces

- **This package MUST NOT import root package `query`.** Root's
  `iac_alias.go` imports this package for the compatibility aliases; the
  reverse import would cycle. Any symbol this family needs that still lives
  only in root (an `openapi*`/`contract_*` file, or genuine production auth
  middleware) stays a root-only caller reached through the alias file, never
  an import into this package.
- **Capability gate before any read** — every handler calls
  `querycontract.CapabilityUnsupported` (or the family's own capability
  constant) before touching a store or `Graph`/`Content`. On failure, call
  `querycontract.WriteContractError`.
- **The two Part C capability mirrors must stay byte-identical strings** —
  `ReplatformingPlanReadinessCapability` and
  `ReplatformingSelectorInventoryCapability` in `capabilities.go` copy root's
  unexported `contract/replatforming.go` constants by value because a leaf
  package cannot see an unexported root identifier.
  `../capability_lockstep_iac_test.go` (root, package `query`) pins the
  mirror equal to root's constant; changing one string without the other
  desyncs the gate silently.
- **`InventoryStore` implementers live outside this package too** —
  `InventoryCandidate`, `InventorySearch`, and `InventorySummary` are
  exported so a root test double can implement `IaCInventoryStore` (the root
  alias). Do not re-privatize them without checking
  `resources_scope_auth_fakes_test.go` (root) first.
- **Port boundary** — handler structs hold `querycontract.GraphQuery`/
  `querycontract.ContentStore` interface fields, never a concrete Neo4j or SQL
  driver type. `PostgresIaCInventoryStore` and `NewPostgresIaCInventoryStoreWithReadStore`, `PostgresIaCManagementStore`, and
  `PostgresIaCReachabilityStore` are this package's only adapters that touch
  `storage/postgres` directly.

## Common changes and how to scope them

- **Add a new route** → add the `mux.HandleFunc` call in `handler.go`'s
  `Mount`, add the capability constant and its `Support()` constructor in
  `capabilities.go`, register it in `main_test.go`'s `TestMain`, add the
  matching `openapi_paths_*.go` fragment in root (a Part C surface;
  coordinate with that lane), and update
  `docs/public/reference/http-api.md`. Run `go test ./internal/query/iac/...
  ./cmd/eshu-local-api ./internal/mcp -count=1` and
  `bash scripts/verify-route-coverage.sh`.
- **Rename or move a symbol this move exported only for a root
  forwarder/test double** (see README.md's Naming section for the list) →
  update the matching forwarder in `../iac_alias.go` or the matching fixture
  in `../resources_scope_auth_fakes_test.go` /
  `../replatforming_management_store_fake_test.go` /
  `../replatforming_rollups_handler_test.go` in the same change; a rename
  here without the root counterpart breaks the root build.
- **Add or change a capability this family owns** → add the ID constant near
  the route it gates, add a `Support()` constructor in `capabilities.go`,
  register it in `main_test.go`, and add the matching literal row to root's
  `contract/capability_matrix.go` (Part C) plus
  `specs/capability-matrix.v1.yaml` or its per-capability fragment; run
  `go test ./internal/query/iac/... -count=1` (the family's own capability
  gate) and `go test ./internal/query/ -run CapabilityLockstep -count=1`
  (the cross-package pin).

## Failure modes and how to debug

- Symptom: `go test ./internal/query/iac` fails every handler test with
  `unsupported_capability` → likely cause: a capability this family owns
  isn't registered in this test binary → check `main_test.go`'s `TestMain`
  registers it; production registers the same capability through root's
  `contract/capability_matrix.go`, which never links into this package's own
  test binary (see `main_test.go`'s file doc comment).
- Symptom: root package `query` fails to build with `undefined: <SomeName>`
  after a rename here → likely cause: `../iac_alias.go` (or a root test
  fixture file) still spells the pre-rename name → grep root for the old
  name and update every forwarder/fixture in the same change.
- Symptom: `internal/queryplan`'s `TestHotCypherManifestCoversEveryProductionQueryCall`
  fails with a stale/unregistered callsite naming a file in this package →
  likely cause: a hot-path query method moved or was renamed here without
  re-pinning `internal/queryplan/testdata/query-source-coverage.yaml`'s
  matching row (path, symbol, and `source_sha256` -- see README.md's Move
  evidence for the pattern this move followed).

## Postgres reader failures (#7523)

`handleDeadIaC` routes every reader and content failure through
`writeIaCReadFailure` (and the selector failure through
`querycontract.WriteGraphReadError`) so a stale guarded PostgreSQL reader, or one
whose connection acquisition (pool wait or dial) or identity check timed out
inside the replay window (a reader failure that is not a timeout stays a 500),
answers a retryable 503 `backend_unavailable` with `Retry-After`.

## Failed reads (#7674)

Every store or graph read failure goes through `writeIaCReadFailure`
(`handler_tracing.go`): `querycontract.WriteGraphReadError` first (fence 503,
graph 503/504), then `tracing.WriteServerFailure` with a fixed message
constant for that route step (500, or 499 for a client cancel). Declare a new
step's message as a `const` next to its handler. The selector inventory keeps
its contract envelope: build it with `tracing.ServerFailureEnvelope` and add
the profiles, never `WriteContractError` with a 500. Fixed-text 500s with no
`err` (the inventory/graph mismatch, the plan contract check) still go through
`tracing.WriteServerFailure` so the span is marked. Never write `err.Error()`
or a message formatted with `err` to a 5xx body; the query error-text guard
holds every file in this package at zero sites. `server_failure*_test.go`
covers each route and step with a canary fault, a client cancel, and a stale
reader.

The dead-IaC selector branch keeps the shared selector order (#7626):
`querycontract.WriteGraphReadError` (fence, 503), then
`selector.WriteLookupFailure` (any other failed catalog read: 500, fixed
`selector.LookupFailureMessage` body, error on the handler span), then 400
for an unmatched or ambiguous selector. The 400 for not-found is this route's
existing contract; do not change it here. Never write a `LookupError`'s
`err.Error()` to a body: it carries backend text.

## Dead-IaC request bounds

`dead_bounds.go` holds the three bounds (#12048) on
`POST /api/v0/iac/dead`: a 1 MiB whole body, read in full before decoding
so trailing bytes count (400 `invalid JSON`), 10 repository selectors (400
`repo_ids exceeds maximum`, counted as strings before selector resolution),
and a 128 MiB content budget on the fallback load (422, no findings). Never
make the content budget truncate to fit: a partial file set reports used
artifacts as dead, so an over-budget load must fail whole. The separate
`deadFileLimit` (10,000 files per repository) does silently truncate today;
do not describe the fallback as never truncating. Do not decode the body with
anything other than `querycontract.ReadJSON` after the whole-body read: its
trailing-data and unknown-field behavior is the route's contract. Changing a bound
changes the public contract: update `dead_bounds_test.go`, the OpenAPI
fragment in `../openapi/paths/iac/routes.go`, the `find_dead_iac` description
in `../../mcp/tools_codebase.go`, and
`docs/public/reference/http-api/iac-content-infra.md` together.

## What NOT to change without an ADR

- The two Part C capability-string mirrors' values
  (`ReplatformingPlanReadinessCapability`, `ReplatformingSelectorInventoryCapability`)
  — they must always equal root's `contract/replatforming.go` constants;
  changing either side alone silently desyncs the capability gate.
- `Handler`'s exported field names (`Content`, `Reachability`, `Management`,
  `Inventory`, `Graph`, `Profile`) — `cmd/eshu-local-api/wiring_router.go` constructs
  this struct with keyed literals through the root alias (the removed MCP
  entrypoint did the same; eshu-hq/eshu#9670); a field rename breaks the
  wiring without a compiler error pointing here.
