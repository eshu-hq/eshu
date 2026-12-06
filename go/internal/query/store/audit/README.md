# Query store audit (package audit)

## Purpose

Every capability in `specs/capability-matrix.v1.yaml` declares the stores that
answer its reads (`answering_stores`). Declaration completeness is checked by
`cmd/capability-inventory -mode verify`. This package checks that the
declarations are honest: it fails when a read uses a store the capability did
not declare. It is the layer-2 audit of the #10880 design record.

## How it works

- `Recorder` implements `db.ReadStore` and answers as an empty PostgreSQL does
  (`OneRowClass`, `one_row.go`). A probe in `probes_test.go` builds a
  production store on it, drives one branch, and reads back the SQL it issued.
- `GraphRecorder` records graph reads. Its `Run` and `RunSingle` have the
  signatures of `querycontract.GraphQuery`, the graph read port that
  production graph stores take, so it satisfies that port structurally and this
  package does not import `querycontract`. It also satisfies narrower `Run`-only
  ports such as `admin.DeltaUnionGraphRunner`. It returns no rows unless its `Rows` hook supplies
  some. `ClassifyGraph` attributes each read to `graph`.
- Content-store reads go through the existing `Recorder`. The only production
  `querycontract.ContentStore` is `query.ContentReader`, which reads Postgres
  through a `db.ReadStore`. `newContentRecorder` in `content_recorder_test.go`
  builds it on a `Recorder`, so `Classify` sees the real statements. A
  `content_*` or `eshu_search_*` table reports `content_search`. A port method
  that reads only `ingestion_scopes`, such as `ListRepositories`, reports no
  store. Tagging each port call `content_search` would charge that store to
  capabilities that never read it. The adapter is test code because the port's
  methods name `querycontract` types.
- Handler probes (`probes_handler_*_test.go`) drive the production HTTP
  handlers, wired like the composition root, under every grant and hit-row
  variant. Their rules, the wiring and port guard, `recordingDB`, route
  coverage, tool replay, and the no-store and `[delegated]` probes are in
  [PROBES.md](PROBES.md).
- `Union` merges the results of `Classify` and `ClassifyGraph`, so one probe
  compares one used set to a declaration that names several stores.
- `Classify` turns statements into store tokens (`fact_records_reducer`,
  `fact_records_collector`, `read_table:<table>`, `content_search`). `scrub`
  blanks comments and masks string literals, so `--` inside a literal stays a
  literal, and unquotes quoted identifiers. The classifier resolves fact kinds
  from literals, `IN` lists, and bind arguments; reads every item of a
  comma-separated `FROM` list; ignores CTE names and system catalogs (`pg_*`,
  `information_schema`); records a structural join (`structural.go`) in
  `Used.Structural` with no token, which a `structuralAnswers` entry promotes to
  `read_table:<table>` for its one capability (`UndeclaredFor`); and treats the
  winners freshness watermark as the winners store. A CTE name, with or without
  a column list (`WITH keys(relative_path, ...) AS`), binds only an unqualified
  name, and only inside the parenthesized span that holds its `WITH` list, or
  the whole statement for a top-level `WITH`. Without `RECURSIVE` it binds from
  the end of its own body, so its own body and an earlier sibling read the real
  relation. With `RECURSIVE` it binds across its whole list, its own body
  included, and belongs to that one `WITH` list. A schema-qualified name
  (`public.keys`) and a same-named relation read outside the span are real
  reads. `deadSpans` drops a branch only when a boolean constant really closes
  it, with SQL precedence (`AND` over `OR`).
- It fails closed. It reports as unresolved a `fact_records` read with no
  resolvable kind, a kind bind of a type it cannot read, a CTE that shadows a
  store name, a `FROM` item it cannot parse, unbalanced parentheses, an
  unterminated literal or comment, and a write (DML) statement no
  `mutationWrites` pin names (`mutation_writes.go`; a pin exempts its target
  only). A CTE shadows the content store only when
  its name is a content table the schema creates (`contentStoreRelations`), so
  `content_pool` is a local binding. A read with no kind has one exit: a pinned
  kind-free read (`kindFreeReads`, `kind_free.go`; two pins, the delta-union
  completeness fact read and the cloud resource list's owner source-fact
  re-read) that names no
  read kind and keeps every `fact_kind` in a projection attributes both
  `fact_records` tokens, marked `[no fact_kind restriction: every kind]`; an
  unpinned one stays unresolved. `shapes_test.go` holds one seeded RED/GREEN
  case per shape; a shape the classifier misreads without knowing it is the
  residual risk those cases are there to shrink.
- `ClassifyGraph` fails closed too. It reports as unresolved a graph read with
  no Cypher text, an unterminated string literal, quoted identifier, or block
  comment, and a write clause (`CREATE`, `MERGE`, `SET`, `DELETE`, `REMOVE`,
  `FOREACH`, `LOAD CSV`) outside literals and comments, because the graph port
  is read-only. A write word used as a property, parameter, label, or map key is
  not a clause. `graph_recorder_test.go` holds the seeded cases.
- `Undeclared` returns the tokens a declaration does not name.
- `Census` classifies the SQL string literals of every non-test Go file per
  package. It needs the set of tables the schema creates (`KnownRelations`) so a
  CTE alias or a word in prose never reads as a table. It is a package-union
  floor: it compares a package to the union of the stores its capabilities
  declare, so it cannot say which capability a literal serves, and a package
  serving capabilities with different declarations passes on the union. The
  per-capability claim comes from the probes only.

## Waivers

`testdata/probe-waivers.txt` lists capabilities with no probe, and
`testdata/census-waivers.txt` lists query packages with no census owner.
Both may only shrink. `CheckWaivers` (`coverage.go`) is the ratchet as a pure
function: `probeWaiverCeiling` and `censusWaiverCeiling` in `audit_test.go` pin
the lengths, and a stale, duplicate, or growing entry fails. Raising a ceiling
constant is a code edit that only review catches. Regenerate the lists with
`ESHU_UPDATE_STOREAUDIT_WAIVERS=1 go test ./internal/query/store/audit`, which
records what is unprobed or unowned today.

The probe ceiling is zero and the probe list is empty: every capability in the
matrix has a store, handler, no-store or delegated probe. The ruled exceptions
inside those probes (a `structuralAnswers` entry, a `kindFreeReads` or
`mutationWrites` pin) each carry a reason and a guard that fails when the
exception goes stale. A new capability lands with its probe: an unprobed one
fails, and so does any waiver line. Probed does not mean every read is
audited; see "Not covered".

The census ceiling is zero and the census list is empty: every
store-reading query package has an owner in `census_owners_test.go`, whose
SQL literals are checked against the union of its capabilities'
declarations plus the listed supporting tables. A new package lands with
its `census_owners_test.go` entry: an unowned one fails, and so does any
waiver line.

## Why the package-union floor is sufficient

For the packages the census covers, every read the probes drive is also
checked per capability: the store probes compare one capability's statements
to its own declaration, and the handler probes and tool replay do the same
for every request shape they drive. The union floor catches what no probe drives: a package literal that reads
a store none of its owner capabilities declare. That keeps the floor
sufficient for the remaining packages even though it cannot attribute a
literal to one capability.

Two accepted residuals bound what the floor itself cannot see. The first is
sibling masking inside one package union: capability B reads a store that
only sibling capability A declares, and the union comparison passes. Two
mitigations bound it. The replay-gap inventory
(`replayGapCeiling` in `probes_tool_replay_test.go`) pins the 21
store-probed capabilities with no handler probe and may only shrink, so the
set of capabilities without per-capability request-shape auditing burns down
instead of growing. And the seeded sibling-masking pair
(`census_masking_seeded_test.go`) plants exactly that instance — a reducer
read served by two siblings, only one of which declares it — and shows the
union floor passing while the per-capability inventory check flags the
undeclared sibling.

The second is the unrecognized-prefix comma-list boundary: admission walks
non-first `FROM`-list comma items whenever every preceding item is a recognized
non-store SQL source (a structural table, CTE, call-shaped name (`name(`),
system catalog, or parenthesized subquery), so `FROM ingestion_scopes s, fact_records f`
is admitted and classified (or lands in `Unresolved` when gate-failing). A
comma list stops at the first unrecognized identifier anywhere in the chain
(indistinguishable from prose commas such as `copied from the store,
repository_retirements`, or an unmodeled intermediate table), so later items
behind it are not walked (see "Limits the classifier states"; #11960). The 21
replay-gap capabilities are separate open #10880 acceptance criterion 1
work, not a residual the floor accepts (see "Not covered").

## Limits the classifier states

- Fact kinds are attributed per statement, not per relation: a statement that
  reads `fact_records` and another table with its own `fact_kind` comparison gets
  the union of the kinds. The classifier recognizes a kind predicate as `=` a
  literal or a bind, `IN (literals and binds)`, `= ANY($n)`, and a row-restricting
  `LIKE` or `NOT LIKE` literal whose prefix decides the `reducer_` side of every
  kind it selects in the closed registry (`fact_kind NOT LIKE 'reducer\_%'`
  reads the collector kinds). A `fact_kind` in a projection (a SELECT list,
  `ORDER BY`, `GROUP BY`, an aggregate `FILTER`, a `CASE` there) selects no rows:
  it is not a failure, and in a recorded statement it names no read kind
  (`kind_position.go`). A subquery's own `WHERE`, also in
  `ARRAY(SELECT ...)`, stays a row predicate. These fail closed: in a row
  predicate `ILIKE`, `SIMILAR TO`, `<>`, `!=`, `~`, a `LIKE` the registry cannot
  resolve or that is an `OR` arm, a `NOT` operand or a bind, `fact_kind` as a
  bare function argument, and a `NOT IN` naming a kind the statement does not
  also read by name.
  These are not classified and the classifier does not see them, so each can hide
  a reducer-kind read beside a sibling kind literal: casts (`::text`, `CAST`),
  `COLLATE`, `||`, `position()`, `^@`, range comparisons, `= ANY(ARRAY[..])`,
  `IN (SELECT ..)`, `NOT (fact_kind = ..)`, `IS DISTINCT FROM`, a row compare,
  a parenthesized column, and a `NOT IN` on one alias whose kinds another alias
  reads positively.
- The kind canary (`canary_test.go`) closes that class for every probed
  statement: after the same scrub and dead-branch blanking, each live
  `fact_records` alias must carry a recognized positive kind predicate of its
  own, or be one of three pinned `fact_id` join-backs (the impact list's page
  re-read `source` and operator `override`, and the readiness statement's
  package-manifest `fact` re-read, each re-reading rows already selected by a
  statement that filters kind elsewhere), or a pinned kind-free read's alias; an
  unexercised pin fails. "Of its own" is enforced two ways. The predicate is
  searched in the ref's own scope, the innermost subquery that holds it (a join
  tree is skipped) cut to its `UNION`, `INTERSECT`, or `EXCEPT` arm, without the
  nested subqueries that bind the alias again, so a reused alias name or another
  arm's predicate satisfies nothing. And it must restrict, as far as the canary reads: a depth-zero `AND`
  conjunct of the `WHERE` or `ON` clause that holds the match, climbing out of
  boolean groups that are themselves conjuncts. A predicate that is an `OR` arm,
  under `NOT`, inside a function or `CASE`, directly in the select list, or
  tested with `IS`, `<>`, a cast, or a concatenation does not count. A new probed
  statement with an alias that lacks one goes red. Known limits, all latent (no
  probed statement uses them): a correlated predicate inside a nested subquery
  (`NOT EXISTS`, `OR EXISTS`, a select-list scalar subquery, `LEFT JOIN LATERAL`)
  counts as the ref's own predicate although it does not restrict the ref's rows,
  and an `ON` predicate counts when the ref is the preserved side of a `LEFT` or
  `FULL` join, where `ON` does not filter it; and a reused alias the canary does
  not read as a rebinding (a derived-table alias `(SELECT ...) fr`, a CTE read as
  `FROM fr`, an inner `fact_records AS fact_records` under an unaliased outer
  ref) lends its predicate to the outer ref. A correlated `EXISTS` conjunct is
  a real restriction and stays accepted. The canary reads only recorded
  statements, so it does not cover the census, which sees fragments, or the
  handler-side statements of the replay-gap capabilities ("Not covered"); that
  gap and the burn-down of these limits belong to #11212.
- A subquery whose `WHERE` is always false (a literal `AND FALSE` conjunct with
  no `OR` to rescue it) returns no rows, so the tables it names are not counted.
  A compound subquery is read arm by arm (`UNION` when every arm is empty,
  `EXCEPT` when the first is, `INTERSECT` when any is); one that mixes set
  operators is never dropped. The impact readiness predicate closes its scanner
  receipt chain that way.
- A quoted identifier named `true` or `false` fails closed, because unquoting
  would read it as the boolean literal.
- The census fragment gate is two stages. The shape stage recognizes a
  relation followed by a bare or `AS` alias, a format verb, a comma, or a
  clause keyword; the admission stage then classifies the literal only when
  a `FROM` or `JOIN` item names a store-bearing relation (a schema
  relation, a classifier alias, or `fact_records`), so gate-shaped prose whose
  `FROM` list names no store-bearing relation and stops on an unrecognized item
  produces no store and no unresolved entry. For a `FROM` list, admission walks
  comma-separated items while every preceding item is a recognized non-store SQL
  source (a CTE, structural table, system catalog, call-shaped name (`name(`),
  or parenthesized subquery), so a store-bearing relation in a non-first comma
  position (e.g. `FROM ingestion_scopes s, fact_records f`) admits a
  gate-passing literal and fails closed in `Unresolved` for a gate-failing
  literal (#11960). The walk stops at the first unrecognized item anywhere in
  the chain so prose commas (`copied from the store, repository_retirements`)
  never count, and a CTE-bound or structural name yields no token on its own. A
  fragment the shape stage still cannot match that names a store-bearing
  relation as a `FROM` or `JOIN` item lands in `Unresolved` instead of being
  skipped, so a new fragment shape fails loudly until the gate learns it.

## What the audit claims

For the capabilities and variants the probes list, every statement a probe drives
reads a subset of the stores the capability declares. The readiness block of the
impact list and explain responses is probed too (repository, CVE, image
reference, and package anchors), so the readiness tables are declared. No
capability is waived. A handler-probed capability counts as
probed only when its probes drive every route that serves it (see "Route
coverage" in [PROBES.md](PROBES.md)), and the request shapes its MCP tools
send read only declared stores (see "Tool replay" in [PROBES.md](PROBES.md)).
The claim covers only the request shapes and rows the probes drive and the
reads the limits above do not exclude, so it is a
partial check of #10880 acceptance criterion 1, not proof that it is met.

## Not covered

A probe sees only the branches it drives, and the census cannot tell which
capability a literal serves. A partial capability's probes would check only
the routes they drive (`partialHandlerCapabilities` is empty today). Reads
behind a successful write (the retirement fence and purge, the post-upsert
steps) are not reached: `recordingDB` answers every write with no rows, and
only a query a probe seeds through `recordingDBAnswering` returns rows. The
retirement mark reads one statement past its write: an insert that writes
nothing is a conflict, so the mark's open-row read of `repository_retirements`
runs, answers no row, and ends the request.
`Found` flips every EXISTS of a request at once (not one inside an aggregate),
and an aggregate's zero row can differ (`COALESCE(bool_and(...), TRUE)` false).
`ClassifyGraph` does not inspect procedure calls, so a `CALL` to a writing
procedure reads as a graph read. The census reads SQL literals only, not Cypher.

A found-path probe seeds the rows needed to walk its route. The incident
handler probe (`wiredIncidentHandler`) mirrors `serve_router.go` by wiring
`NewPostgresIncidentContextStoreWithReadStore` (attaching the service catalog,
CI/CD run correlation, and container image identity sub-stores), and its 1-link
variants (`incidentOneLinkAnswer` for both digest-backed and tag-only images)
walk that chain through `container_image_identity_current_supports`
(`read_table:container_image_identity_supports`), `cicd` /
`ListCICDRunCorrelationsByImageRefQuery`, `ListKubernetesCorrelationsByImageQuery`,
`ListPullRequestsByCommitQuery`, and `ListWorkItemRecordsByKeyQuery` (while
reads gated on unseeded work-item project/status metadata stay unreached).

Two gaps are open #10880 acceptance criterion 1 work, not covered by the
empty waiver lists. The 21 store-probed capabilities in the replay gap
(`storeProbedReplayGap`, see "Tool replay" in [PROBES.md](PROBES.md)) have no
handler probe, so their handler-side reads and tool request shapes are not
audited. The reads behind a `probe500Routes` 500 go unaudited: 5 graph
one-row counts, 2 write RETURNING reads and 6 hitRow misfits.
