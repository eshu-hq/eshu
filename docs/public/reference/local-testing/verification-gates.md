# Verification Gates

Use these after selecting the smallest proof from
[Local Testing](../local-testing.md). Run long Compose gates one at a time;
many allocate local ports and reuse Compose project state.

## Go Runtime Package Gate

Use this broad package gate for runtime and collector wiring:

```bash
cd go
go test ./internal/parser/... ./internal/collector/repo/discovery ./internal/content/shape \
  ./internal/collector ./cmd/collector-git \
  ./cmd/ingester ./cmd/bootstrap-index \
  ./internal/runtime ./internal/app ./internal/telemetry \
  ./internal/storage/cypher ./internal/storage/neo4j ./internal/storage/postgres \
  ./internal/projector ./internal/reducer ./cmd/reducer -count=1
```

## Replatforming API/MCP Parity Proof

Run this gate when changing any replatforming serving surface: the plan
(`POST /api/v0/replatforming/plans` / `compose_replatforming_plan`),
ownership-packet
(`POST /api/v0/replatforming/ownership-packets` / `find_unmanaged_resource_owners`),
or rollup
(`POST /api/v0/replatforming/rollups` / `get_replatforming_rollups`) route or
tool, or their shared source-state, safety-gate, or readiness logic.

```bash
cd go
go test ./internal/mcp -run TestReplatforming -count=1
```

This is an in-process, fixture-backed proof. It mounts one `query.IaCHandler`
over a deterministic IaC-management fixture store and drives each request twice:
once straight through the HTTP route and once through the real MCP dispatch path
(`dispatchTool` → `resolveRoute` → the same mounted handler →
`parseCanonicalEnvelope`). It then asserts:

- **API/MCP parity** — for one scope the HTTP route and the MCP tool return the
  identical canonical envelope `Data` block plus identical truth label (level,
  basis, capability, freshness). Full-`Data` equality pins bounded results,
  source-state totals, readiness counts, refusal reasons, and stories to one
  contract, so the two surfaces cannot diverge silently.
- **Refusal safety** — safety-gated findings (`security_review_required`,
  ambiguous, stale, unknown) resolve to the `rejected` source state and a
  refused import candidate with reasons; they are never silently omitted nor
  counted as import-ready. Only a safety-approved `cloud_only` finding with a
  supported import mapping is import-ready.
- **Profile/truth bounds** — an unsupported runtime profile returns
  `unsupported_capability` on both surfaces instead of a downgraded answer, and
  neither surface leaks a confident truth level on the refusal path.
- **Negative leakage** — a credential-shaped raw tag value never appears in
  either surface's serialized payload.

The fixture proof is the deterministic CI gate. The operator-facing complement
is the remote all-collector Compose proof in
[Remote collector E2E](remote-collector-e2e.md): once a representative or
full-corpus stack has drained AWS runtime drift, drive the same three routes and
tools against the live API and MCP server and compare the bounded payloads,
truth labels, source-state counts, readiness counts, and refusal summary for the
same scope. The Compose proof records fact counts, queue and dead-letter state,
and the safety/refusal summary; this in-process gate proves the surfaces agree
before that run.

## Collector Gates

Use focused checks when changing collector families or source providers.
Tracked evidence must name input size, fact count, wall time, API budget, and
telemetry.

```bash
cd go

go test ./internal/collector/terraformstate -count=1 -run TestParseStream_PeakMemoryGate

go test ./internal/collector/awscloud/awsruntime \
  -run 'TestClaimedSourceRecordsEmissionCounters|TestClaimedSourceRecordsScanStatusWithAPICallStats' \
  -count=1 -v

go test ./internal/oci/registry ./internal/coordinator/oci/registry -count=1 -v

go test ./internal/packageidentity ./internal/coordinator/registry/package -count=1 -v
```

The OCI-registry, package-registry, and security-alerts collectors moved to
their extracted satellites with eshu-hq/eshu#10620, so the in-tree
`go test` smokes above cover the surviving core proof: shared identity
normalization plus the coordinator planners that resolve targets into it.
Provider emission, client fault behavior, and live provider smokes belong to
the satellites.

Terraform-state parser trend and large-state proof:

```bash
cd go
go test -bench=BenchmarkParseStream_LargeState -benchmem -run=^$ \
  ./internal/collector/terraformstate

ESHU_TFSTATE_100MIB_PROOF=true \
  go test ./internal/collector/terraformstate -count=1 \
  -run TestParseStreamLargeState100MiBStreamingProof -timeout 300s
```

## Local-Authoritative Gates

Before a run that executes local Eshu binaries:

```bash
./scripts/install-local-binaries.sh
export PATH="$(go env GOPATH)/bin:$PATH"
```

Use these for local-host startup, graph-backed query compatibility, or
NornicDB routing:

```bash
ESHU_NORNICDB_BINARY=/tmp/eshu-bare-install-smoke/bin/nornicdb-headless \
ESHU_LOCAL_AUTHORITATIVE_PERF=true \
  go test ./cmd/eshu -run TestLocalAuthoritativeStartupEnvelope -count=1 -v

ESHU_NORNICDB_BINARY=/tmp/eshu-bare-install-smoke/bin/nornicdb-headless \
ESHU_LOCAL_AUTHORITATIVE_PERF=true \
  go test ./cmd/eshu -run TestLocalAuthoritativeCallChainSyntheticEnvelope -count=1 -v

ESHU_NORNICDB_BINARY=/tmp/eshu-bare-install-smoke/bin/nornicdb-headless \
ESHU_LOCAL_AUTHORITATIVE_PERF=true \
  go test ./cmd/eshu -run TestLocalAuthoritativeTransitiveCallersSyntheticEnvelope -count=1 -v

ESHU_NORNICDB_BINARY=/tmp/eshu-bare-install-smoke/bin/nornicdb-headless \
ESHU_LOCAL_AUTHORITATIVE_PERF=true \
  go test ./cmd/eshu -run TestLocalAuthoritativeDeadCodeSyntheticEnvelope -count=1 -v
```

Manual MCP smokes should end with:

```bash
eshu graph stop --workspace-root "$PWD"
eshu graph status --workspace-root "$PWD"
```

The status output should report no active owner for that workspace.

## Compose Gates

Run only the gate that matches the touched behavior. These scripts own fixture
setup and teardown; use them instead of hand-run Compose when you need
acceptance evidence.

```bash
./scripts/verify_collector_git_runtime_compose.sh
./scripts/verify_projector_runtime_compose.sh
./scripts/verify_reducer_runtime_compose.sh
./scripts/verify_incremental_refresh_compose.sh
./scripts/verify_webhook_refresh_compose.sh
./scripts/verify_relationship_platform_compose.sh
./scripts/verify_admin_refinalize_compose.sh
./scripts/verify_graph_analysis_compose.sh
./scripts/verify_correlation_dsl_compose.sh
./scripts/verify-graph-rebuild-from-facts.sh
```

> **Advisory known-bad:** `verify-graph-rebuild-from-facts.sh` **does not
> pass today** on the established-cause failures — the `MATCH`-only `CALLS`
> edge write, the resolver ordering, the `Module` key (the documented known
> state in (#4594)). The
> intermittent `HANDLES_ROUTE`/`RUNS_IN` mismatch keeps its standing caveat
> (evidence item 1b): a regression from #6074/#6085 is not ruled out, so a
> red result there stays a signal until diffed against that breakdown.
> Proposed settlement (#6184; owner sign-off pending on the call #6098 left
> open): the strict bidirectional-identity assertion stays as written, and
> the engine fix behind it (the `MATCH`-only `CALLS` edge write and the
> non-deterministic indexing broken down in
> (#4594)) rides a future
> graph-engine change with live Compose proof, tracked by #6184, rather than
> this gate. Do not treat a red result here as a regression without diffing
> it against that breakdown first.

`verify-graph-rebuild-from-facts.sh` runs the disaster-recovery procedure rather
than a single behavior: it indexes the corpus, snapshots the identity of every
node and edge, wipes the graph volume with Postgres preserved, reapplies graph
schema, rebuilds every scope from the surviving facts, and asserts the rebuilt
identities are the same set. The per-label and per-type counts it prints are for
readability; nothing is asserted on them. It then repeats the rebuild with the
workers killed partway through to show a restart converges. Both passes always
run — a mismatch in the first is reported and the run continues, so the
resumability proof is not lost to it — and the run exits non-zero at the end if
either pass differed. It prints `graph_rebuild_seconds` for the SLO row. Set
`ESHU_DR_SKIP_INTERRUPT=true` to run the timed pass only. Reads the procedure
being tested: [Rebuild the graph from facts](../../operate/graph-rebuild-from-facts.md).

It waits on two queues before comparing: `fact_work_items` and the shared edge
backlog in `shared_projection_intents`. The second one drains on its own worker
cycle and has been measured still running four minutes after the first went
quiet, so a comparison made on the first alone reports edges as missing that were
simply not written yet.

It asserts a bidirectional set difference on node and edge identities, not a
count comparison, so a failure names the exact nodes and edges that are missing
or extra rather than reporting a delta of three. Before comparing, it refuses any
snapshot whose keys cannot tell things apart — empty, null, or nothing but the
separators the identity concatenation added — because such a file diffs clean
against any other such file. `scripts/test-verify-graph-rebuild-from-facts.sh`
exercises that refusal without Docker.

**This gate does not pass today**, and that is a known state rather than a broken
environment. A single rebuild pass under-produces two families — one `CALLS` edge
and part of the `EvidenceArtifact` family — and indexing the same corpus twice
does not produce the same graph, so the snapshot it compares against moves
between runs. Each cause, with counts, is in
(#4594). Do not treat a red
result here as a regression without diffing it against that breakdown first.

For a no-credential proof of additional lanes against public, unauthenticated
endpoints (CISA KEV, FIRST EPSS, OSV, public npm), use the public-collector
gate. It claim-drives the workflow-coordinator and asserts fact commit, reducer
drain to zero, and API/MCP readback with aggregate-only, public-safe output. See
[Public Collector Proof](public-collector-proof.md).

```bash
./scripts/verify_local_public_collector_proof.sh --check   # no Docker, no network
./scripts/verify_local_public_collector_proof.sh           # live public proof
```

Use `./scripts/verify_product_truth_fixtures.sh` when changing product truth
across graph, evidence, API, MCP, CLI, or cleanup workflows.

## Targeted Graph And Terraform Gates

NornicDB grouped-write probes:

```bash
ESHU_NORNICDB_BINARY=/tmp/nornicdb-headless \
  go test ./cmd/eshu -run TestNornicDBGroupedWriteSafetyProbe -count=1 -v

ESHU_NORNICDB_BINARY=/tmp/nornicdb-headless-eshu-rollback \
ESHU_NORNICDB_REQUIRE_GROUPED_ROLLBACK=true \
  go test ./cmd/eshu -run TestNornicDBGroupedWriteRollbackConformance -count=1 -v
```

Normal laptop runs should leave `ESHU_NORNICDB_CANONICAL_GROUPED_WRITES`
unset.

Live-backend tests (the `live-backend-tests` CI gate) against fresh bare
backends:

```bash
bash scripts/run-live-backend-tests.sh --backend neo4j
bash scripts/test-run-live-backend-tests.sh
```

The runner starts Neo4j on the Docker host's native platform, read from
`docker version`: `linux/arm64` on Apple silicon, `linux/amd64` on CI's
ubuntu-24.04 runners. The pinned Neo4j digest is a multi-arch index, so both
platforms pull the same release. Forcing `linux/amd64` on an arm64 host runs
the JVM under emulation. Cold Cypher planning was about six times slower on
one Apple silicon host, and the first entity-context read on a fresh stack can
exceed its 10 s budget (#7353). Set `NEO4J_PLATFORM` to override the choice. NornicDB keeps
`linux/amd64`, because its image is amd64-only.

Terraform provider-schema and relationship extraction:

```bash
cd go
go test ./internal/terraformschema ./internal/relationships ./internal/storage/postgres -count=1
```

Terraform config-vs-state drift:

```bash
bash scripts/verify_tfstate_drift_compose.sh

ESHU_TFSTATE_DRIFT_PROOF_OUT=/tmp/eshu-tfstate-drift-compose-$(date +%Y-%m-%d).md \
  bash scripts/verify_tfstate_drift_compose.sh
```

The tier-2 and v2.5 collector end-to-end proofs
(`verify_tfstate_drift_compose_tier2.sh`,
`verify_tfstate_drift_compose_tier2_v25.sh`) run the extracted
terraform-state satellite image (pinned by digest in the overlay, which
accepts an image override for proof builds) against MinIO with
`AWS_S3_ENDPOINT=http://minio:9000`. Tier 1 (handcrafted facts through
the same reducer drift handler) remains the fast local gate; treat
collector end-to-end drift as proven only on a green tier-2/v25 run
(recorded in the PR body), per #9288.

Webhook refresh:

```bash
bash scripts/verify_webhook_refresh_compose.sh
```

Expected observability: `webhook_refresh_triggers.status`, existing webhook
decision/store metrics, bounded listener request logs, and ingester Git sync
lifecycle logs.

## Doc-Citation Debt Base

`verify-doc-citations.sh` refuses raw `file.go:NNN` citations a branch adds
("LINE debt may only decrease"). It compares the tree under test with a base
commit, chosen in this order: the gate's base override variable (listed in
`scripts/lib/doc-citation-lines.sh`); on a `pull_request` event, the first parent of the merge ref (`HEAD^1`), which is the base branch as
GitHub combined it with the PR and does not move afterwards; then the shared
`gate-diff-base.sh` order (`origin/$GITHUB_BASE_REF`, the merge base with
`origin/main`, `HEAD~1`). Before this the CI run used the base branch tip
fetched at job time. A commit that landed on `main` after the merge ref was
built, and removed a citation the PR still carried, read as debt the PR added
(#10131). The CI checkout keeps `HEAD^1` with `fetch-depth: 2`; a checkout
without it falls back to the later steps in that order.

The same rule covers the other diff-scoped gates. On a `pull_request` run
`verify-moved-file-refs.sh`, `verify-parser-relationship-kit.sh`,
`verify-route-coverage.sh`, `verify-telemetry-coverage.sh`,
`verify-exported-doc-comments.sh`,
`verify-no-ephemeral-docs.sh`, and the Markdown and tooling line-cap ledger
checks all follow the merge ref's first parent. Local runs keep their existing
base, and an explicit base override or variable still wins. The docker-publish
lane selector diffs the PR head against its branch point (the merge base with
the event's base commit) so a PR that branched before later `main` commits does
not select lanes for those commits.

## Rules The Root AGENTS.md No Longer States

The #12050 scope ruling cut four rules from the root `AGENTS.md`. Each now has
a blocking check with a seeded RED/GREEN self-test (#12129):

| Rule | Check | Self-test |
| --- | --- | --- |
| PR text passes the publish skill's shape check | the `shape` arm of `scripts/dev/pre-enqueue-check.sh` | `scripts/dev/test-pre-enqueue-check.sh` |
| No closing keyword unless the issue should close | the `closing` arm of the same script | same |
| Every new or changed exported Go identifier has a useful doc comment | registry gate `exported-doc-comments`: `scripts/verify-exported-doc-comments.sh` | `scripts/test-exported-doc-comments.sh` |
| A new HTTP route has a handler test | registry gate `route-coverage`: `scripts/verify-route-coverage.sh` | `scripts/test-verify-route-coverage.sh` and `scripts/test-gate-fetch-base-guard.sh` |

`exported-doc-comments` has two parts, both scoped to lines the branch added or
changed. revive's `exported` rule (`go/.golangci-exported.yml`) runs through
`golangci-lint --new-from-rev` and fails a missing doc comment or one that does
not start with the identifier. `go/cmd/doc-comment-lint` fails a placeholder
that revive accepts: an empty comment, `// TODO`, `// Foo ...`, or the
identifier alone. The scope is new code because a whole-tree run found 662
existing exported identifiers without a good comment (2026-12-04), and the rule
lives in its own config because `golangci-lint` has no per-linter new-only
switch: `issues.new-from-rev` in `go/.golangci.yml` would make every linter
new-only. Test files and generated files are exempt. revive's `exported` rule
skips `package main`, so exported names under `go/cmd/` get no missing-comment
check from it; `doc-comment-lint` still checks their placeholders. The base
comes, in order, from an explicit override in the script's environment, the
first parent of a pull-request merge ref, `origin/$GITHUB_BASE_REF` when CI sets
it, the merge base with `origin/main` (unless that is `HEAD` itself), and
`HEAD~1` as a last resort. With none of those the gate fails closed.

`pre-enqueue-check.sh` finds the shape check in the kit-installed skill. See
[Pre-Merge Check](pre-merge-check.md) for the lookup order and the
closing-keyword rule.

## Moved-File Reference Guard

Any `go/**`, `docs/**/*.md`, or `*.md` change selects `scripts/verify-moved-file-refs.sh`. It fails a
branch that moves or deletes a Go file and leaves a reference **written as the
full `go/...` path** pointing at the path it vacated:

```bash
bash scripts/verify-moved-file-refs.sh              # attribute against origin/main
bash scripts/verify-moved-file-refs.sh --base <ref> # attribute against <ref>
bash scripts/test-verify-moved-file-refs.sh         # Go-path mirror cases
bash scripts/test-verify-moved-file-refs-md.sh      # Markdown-path mirror cases
```

This is the residue the #6061 reducer subpackage split kept shipping, and
`verify-doc-citations.sh` cannot see it: that gate only tracks a citation
carrying a `:NNN` line suffix, so a **bare path reference is never tracked at
all**. On `main` before #6525, 53 of 517 distinct `go/internal/reducer/*.go`
paths named in `docs/`, `scripts/`, `specs/` and `go/` resolved to nothing.

Since #11532 the same gate also tracks Markdown files the branch moves or
deletes. A link to a vacated `.md` file is usually a same-directory basename
(`[text](sibling.md)`), which a full-path search never matches, so the gate
sweeps the vacated full path across the tree plus the basename across `.md`
referrers, and reports a basename hit only from a `.md` file in the same
directory. A same-basename link from another directory resolves to its own
sibling and is not reported, and cross-directory relative links
(`../dir/file.md`) are out of scope.

The path form is load-bearing and is the gate's main blind spot: it searches for
the vacated Go path as a fixed string, and every vacated Go path is
`go/`-prefixed, so a reference written module-root-relative
(`internal/reducer/widget.go`) or as a package-relative shorthand
(`reducer/widget.go`) is invisible to it. Both forms occur in the tree today.
Widening the match is tracked separately, because it widens a blocking gate
and needs a repo-scale false-positive measurement first.

The check is scoped to the branch, not the tree: a path is reported only when
it existed at the diff base and does not exist at HEAD. That is what keeps it
precise. Inherited debt did not change, so it is not reported, and a deliberate
negative fixture — a path a test asserts is *missing*, such as
`does_not_exist.go`, `no_such_handler_file.go`, the telemetry-coverage ghost
rows, or the cigates selector's synthetic `r.go` — never existed at the base and
so can never trip the gate. Working from the branch's own deleted/renamed set
also keeps it cheap: a branch that moves nothing greps for nothing.

For a rename, git's rename detection supplies the new path, so the failure names
the repoint target. Write the repoint **without** a `:NNN` suffix —
`verify-doc-citations.sh` refuses branch-authored LINE occurrences ("LINE debt
may only decrease"), so a repoint that keeps a line number is rejected outright,
while a path-only reference is accepted and survives later line drift.

A genuinely historical reference — a recorded command transcript, or a dated
evidence note describing the tree as it stood at the time, where repointing
would falsify the record rather than refresh it — goes in
`scripts/moved-file-refs-allowlist.txt` as a `<referencing-file>:<vacated-path>`
line with a comment saying why. That file is frozen at the tooling line cap:
new entries go in `scripts/moved-file-refs-allowlist.d/`, one fragment per
removed component area. An entry exempts one referencing file naming one
vacated path; it does not exempt that path everywhere.

## Runtime Tree Hygiene

The deployable runtime tree is Go-only:

```bash
rg --files . -g '*.py' | rg -v '^(\\./)?tests/fixtures/'
```

Fixture data under `tests/fixtures/` and explicitly offline-only tooling can
still carry Python source when they are not part of the deployable runtime.

## Retired Required-Gates Fan-in (Removed)

`required-gates.yml` used to be a `workflow_run` fan-in that aggregated
path-selected gates and published a `required-gates-complete` status on each
pull-request head. The aggregate job was disabled on 2026-11-03 (#9805) and the
fan-in deleted in #10584: each merge fanned dozens of no-op runs into one
per-SHA concurrency group, and the branch ruleset never required the
aggregate. Only the scheduled live-ruleset audit remains in that workflow.

There is no aggregate status to wait on or confirm. Merge enforcement rests on
the `go-core-complete` and `go-race-complete` umbrellas on the PR head; a red
blocking registry row is still a finding to fix or link before merge. See
[Local Testing](../local-testing.md) for the current verification map.
