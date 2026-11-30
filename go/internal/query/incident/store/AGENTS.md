# Incident Store — Agent Instructions

Scope: `go/internal/query/incident/store/` (package `store`).

## Ownership

This leaf owns the incident-context Postgres reads (#6060, lane B S2):
`context.go` (the store, the anchor selection, the timeline and change
reads), `review.go` / `routing.go` / `runtime.go` (the per-topic reads),
`review_evidence.go` / `routing_evidence.go` / `runtime_evidence.go` (the
pure evidence-edge assembly over decoded rows), `candidates.go` and
`commit.go` (routing-candidate and build-commit assembly), `decode.go` (the
incident row decoders), `factschema_decode_incident.go` (the
incident-specific factschema decode wrappers), and `authorizer.go` (the
durable owning-repository authorizer). Work-item decoding comes from the
shared `internal/query/decode/workitem` leaf (#6623), imported as
`workitemdecode`.

- The service-catalog, CI/CD run, and container image sub-reads behind the
  runtime evidence arrive as injected ports (`WithCatalog`, `WithCICD`,
  `WithImages`). A nil port fails its read with a required-store error;
  never default one silently, and never construct the owning families'
  concretes here (their homes live outside this package).
- Do not re-fork the shared work-item decode substrate
  (`internal/query/decode/workitem`, imported as `workitemdecode`): the
  `#6623` move deleted this package's verbatim fork.
- This package imports `incident/model`, `incident/sql`, `querycontract`,
  `supplychain` (image port only), the narrow `storage/postgres/db` read port, `decode` (the classified
  decode-error type), the shared `decode/workitem` leaf, and the factschema SDKs. It MUST NOT
  import the query root or `incident/`.
- `queryplan` manifests: the incident family has no entries. Keep it zero.

## Naming

`docs/internal/naming.md` is law: no `incident_` file prefixes, no
`store/store.go`, exported identifiers lose the family stutter. Files are
named by topic (`review.go`), with the `_evidence` suffix marking the pure
edge assembly beside each topic's reads. The root `incident_alias.go` keeps
every old exported spelling for staying callers.

## Reader access

API/MCP business wiring uses the query root's
`NewPostgresIncidentContextStoreWithReadStore` (which calls
`NewStoreWithReadStore` and attaches the catalog, CI/CD, and image ports over
the same reader) and `NewPostgresIncidentRepositoryAuthorizerWithReadStore`
with `db.Queryer`. A bare `NewStoreWithReadStore` in a wiring answers 500 for
an incident whose `service.url` is non-empty and whose operational-link read
decodes exactly one link (#11848).

## Repository grants

The handler authorizes an incident through its durable owning repository, but
later stages read evidence keyed by something else (`access.go`, #11848):

- Runtime: the catalog link can name any repository. The catalog, CI/CD, and
  image filters carry the grant like their sibling list handlers. The
  image-ref CI/CD and Kubernetes rows, whose SQL binds no grant, are filtered
  on the decoded repository or fact scope. That filter runs after the row
  limit, so a scoped slot can read missing when more than the limit match.
  The declared and observed routing filters below have the same post-limit
  caveat.
- Declared routing: PagerDuty declarations match by service name in every
  repository. Scoped callers keep only rows in a granted repository.
- Applied routing: Terraform state facts match by provider object id or name
  fingerprint in every state scope, and no grant names a state scope. Scoped
  callers read none. Binding the exact provider object id alone is a possible
  later refinement once its staleness behavior is proven.
- Observed routing: PagerDuty service facts match in every account scope.
  Scoped callers keep only facts from the incident anchor's own scope, the
  scope the authorizer admitted and the coverage-warning read binds.
- Review: pull requests match by commit SHA and work items by issue key
  across every repository and scope, with no grant to bind. Scoped callers
  read none of it, matching the work-item route's rule that a fact with no
  linked repository stays invisible to scoped tokens.
- An ambiguous operational-link edge drops its candidates for scoped callers.
- Related changes: the read takes the caller's `service_id` when set. A scoped
  `service_id` that differs from the incident's own service returns no
  related changes, because the authorizer admitted the incident through its
  own service.

A scoped caller with no grant reads nothing: `ReadIncidentContext` answers
not found before the anchor read, and every stage read also fails closed on
its own (`empty_grant_test.go` pins each one).
Never add a read here without binding or filtering the grant.
Every direct incident SQL read uses the selected reader; injected catalog,
CI/CD, and image ports must use the same guarded read boundary. A guard error
propagates; never retry it on the writer. Legacy constructors remain compatible.
