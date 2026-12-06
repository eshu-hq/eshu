# Incident Store

The Postgres reads behind the incident-context response: anchor selection,
timeline and change candidates, routing, runtime, and review evidence, plus
the durable owning-repository authorizer.

Layout:

- `context.go` — `PostgresIncidentContextStore`, the bounded read, anchor
  selection, and the timeline and change reads.
- `review.go`, `routing.go`, `runtime.go` — the per-topic reads.
- `review_evidence.go`, `routing_evidence.go`, `runtime_evidence.go`,
  `candidates.go`, `commit.go` — the pure evidence-edge assembly over
  decoded rows.
- `decode.go`, `factschema_decode_incident.go` — the incident row decoders
  and the incident-specific factschema decode wrappers.
- `authorizer.go` — the durable owning-repository authorizer.
- Work-item decoding comes from the shared
  `internal/query/decode/workitem` leaf (#6623), imported as
  `workitemdecode`.

The response types live in `incident/model/`, the query text in
`incident/sql/`, the HTTP surface in `incident/`. The service-catalog,
CI/CD run, and container image sub-reads behind the runtime evidence arrive
as injected ports (`WithCatalog`, `WithCICD`, `WithImages`); the query
root's `NewPostgresIncidentContextStoreWithReadStore` forwarder builds the
production concretes for both API wirings (its `*sql.DB` twin
`NewPostgresIncidentContextStore` has no router caller), and a nil port fails
its read loudly instead of thinning the evidence path silently.

Scoped callers see only in-grant evidence (`access.go`, #11848). The
handler authorizes the incident through its owning repository, but the
runtime stage follows the catalog link to any repository, routing matches
PagerDuty declarations, Terraform state and live services in any repository
or scope, and review matches pull requests and work items by commit SHA and
issue key. So:

- The runtime reads bind the grant in SQL before the row limit (`#11852` for
  image-ref CI/CD and Kubernetes, plus the injected catalog, image, and
  digest-keyed CI/CD sub-stores), with the Go grant checks kept as defense in
  depth.
- Declared routing binds repository and scope grants in SQL before the row
  limit (`#11852`), with `declaredRoutingRowAllowed` kept as Go defense in
  depth.
- Applied routing reads nothing for a scoped caller: Terraform state facts
  live in state scopes no grant names. Binding the exact provider object id
  alone is a possible later refinement once its staleness behavior is proven.
- Observed routing binds the incident anchor's own PagerDuty scope in SQL
  before the row limit (`#11852`), with `observedRoutingRowAllowed` kept as Go
  defense in depth.
- The review stage binds repository and scope grants in SQL before the row
  limit (`#11871`): pull requests authorize through a live generation-fenced
  `repository` fact whose slug matches, and work items through a live
  same-scope, same-generation `work_item.external_link` on
  `provider_work_item_id`. Out-of-grant rows stay invisible.
- An ambiguous operational-link edge drops its candidates for scoped callers.
- A scoped `service_id` that differs from the incident's own service returns
  no related changes. The authorizer admitted the incident through its own
  service's repository edge.

Out-of-grant slots report missing. A scoped caller with no grant reads
nothing: the store answers not found before the anchor read, and each stage
read also fails closed on its own. Unscoped callers are unchanged.

## PostgreSQL read access

`NewStoreWithReadStore(db.Queryer)` and
`NewPostgresIncidentRepositoryAuthorizerWithReadStore(db.Queryer)` accept a
guarded business reader. Anchor, timeline, routing, review, and durable owning
repository reads use this port. Injected catalog, CI/CD, and image readers must
also use guarded ports. Freshness errors propagate without querying the writer.
Legacy constructors and all SQL, result shaping, tenant/repository scope gates,
limits, and stage telemetry remain unchanged.

## Move evidence

The family moved here verbatim from the query root (`incident_context_*`
sources plus the incident-owned `factschema_decode_incident.go` wrappers);
only the package clause, the `model` / `incidentsql` / `querycontract`
qualifications, the destuttered file and constant names, and the
constructor-to-ports change differ. The work-item decode substrate the
review reads need was forked verbatim into `decode_workitem.go` with source
citations (shared with the work-item lane, which owned it then); #6623
then deleted that fork and repointed this package at the shared
`internal/query/decode/workitem` leaf with no logic change.
