# Verification proof notes

## Performance Evidence Gate

`scripts/verify-performance-evidence.sh` blocks a PR in CI that touches hot Cypher,
graph writes, queues, workers, leases, batching, or runtime knobs unless the
PR description carries a `Performance Evidence:` (or `Benchmark Evidence:`/
`No-Regression Evidence:`) line plus an `Observability Evidence:`/
`No-Observability-Change:` line. See
[Performance Evidence Gate](performance-evidence-gate.md) for the exact PR-body
contract. Do not commit ephemeral evidence files or append PR markers to
`go/**/*.md` (`scripts/verify-no-ephemeral-docs.sh`).

## Tagged Build Sweep

`go build`, `go vet` and `go test` all skip a file whose first line is a
`//go:build` constraint, so nothing in the ordinary lane ever compiles it. A
helper it calls can be deleted elsewhere in the package and the file simply
stops compiling, silently, for as long as nobody runs it with its tag on. That
is not theoretical: a live NornicDB proof in `eshu-api`'s internal/query lost a helper to
an unrelated refactor and stayed uncompilable through a `make pre-pr` run, a
push, a full CI run, and eight review rounds.

`scripts/verify-tagged-builds.sh` closes that with one `go vet` per distinct
build constraint. It reads the constraints out of the files rather than from a
list, so a tag added later is swept without anyone remembering to add it:

```bash
bash scripts/verify-tagged-builds.sh                  # ./internal/query
bash scripts/verify-tagged-builds.sh --all            # every tagged package
bash scripts/verify-tagged-builds.sh ./internal/query ./cmd/reducer
```

`make pre-pr` runs `--all` whenever the diff touches Go, through the selected
exactness gates rather than a step of its own: the gate is registered as
`tagged-builds` at tier `pre-pr`, so `run-selected-gates.sh` picks it for any
`go/**` diff. CI runs the same pair — mirror then gate — as the
`Verify tagged-builds gate` row of `static-contract-gates.yml`, registered as
`tagged-builds` in `specs/ci-gates.v1.yaml`. Its trigger is `go/**` on purpose:
the change that breaks a tagged file is almost never a change to that file, so
a narrower trigger would reproduce the defect. The sweep is compile-only and
needs no backend, which is what separates it from the tagged suites themselves
— running those usually needs a pinned container, so they stay manual.

The gate accepts one term (optionally negated), terms joined only by `&&`, or
terms joined only by `||`, with no parentheses. Anything outside that — a
parenthesised group, a mix of `&&` and `||`, an unreadable term, or an
alternation that splits into fewer alternatives than its `||` promises — is an
`ERROR` that fails the run, never a skip and never a pass. A `SKIP` there would
be a green run over a file nothing compiled, which is the failure class this
gate exists to remove: `!(tag_a || tag_b)` used to have its parentheses
flattened to spaces, binding the `!` to the first term only, and answered `SKIP`
plus `PASS` without compiling the file either time.

Two shapes are legitimately reported as `SKIP` rather than vetted, and the
summary line prints the skip count so a sweep that is covering less than it
looks like is visible:

- a GOOS or GOARCH term (`windows`, `linux`). The go command takes those from
  the build environment, and forcing one with `-tags` pulls two copies of the
  standard library's platform files into one build. Those files are compiled by
  the ordinary build on their own platform.
- a constraint with no selectable tag left, which is what a negated one
  (`!nolocalllm`) reduces to. The default build already compiles that file.

The self-test builds throwaway modules and asserts both directions, including a
break behind a `&&` constraint that a first-token-only tag reader would miss:

```bash
bash scripts/tests/test-verify-tagged-builds.sh
```

## Remote Collector E2E Compose Proof

Use [Remote collector E2E](remote-collector-e2e.md) when changing
`${ESHU_DEPLOY_CHECKOUT}/compose/docker-compose.remote-e2e.yaml`
(the stack moved to eshu-deploy under #8871) or hosted collector recovery.

Before accepting a remote collector E2E run, also run the hosted runtime-state
gate in [Remote E2E Runtime State](../gates/remote-e2e-runtime-state.md). It verifies
the API, MCP server, ingester, resolution engine, workflow coordinator, hosted
collectors, and checkpointed queue-zero signal.

Use [Remote Remediation Benchmark](remote-remediation-benchmark.md)
to rerun the known CVE/package to owner/remediation packet proof and capture
public-safe wall time, queue, fact-count, graph-write, and API/MCP parity
artifacts.

## Helm Workspace Setup PVC Retry Proof

## Two-Team K8s Governance Proof

`$ESHU_DEPLOY_CHECKOUT/scripts/run-k8s-two-team-governance-proof.sh` deploys the Helm chart to a local Kubernetes cluster,
provisions two teams' scoped tokens through a mounted read-only Secret, and tests cross-scope isolation
through the live API and MCP. Each team sees only its own repositories; the other team's repository is
absent; out-of-grant selectors return matching non-disclosing `403 permission_denied` or
`404 not_found` responses; unauthenticated requests return 401; and restricted NetworkPolicy egress is
applied. Cleanup runs on success and failure. `scripts/verify-hosted-governance-proof.sh` runs the good
and hostile fixture self-tests as part of the aggregate gate.

The chart hooks that enable this proof — `api.extraVolumes` /
`api.extraVolumeMounts` and the matching `mcpServer.*` values — are additive and
default to `[]`, so an operator that does not opt in renders a byte-identical
runtime. The helm/eshu/ci/governance-two-team-k8s.values.yaml file in the
`eshu-deploy` checkout is test-only
and is not part of a shipped runtime profile.

## Discovery Advisory Playbook

Use [Discovery advisory](discovery-advisory.md) when a repository
is slow, unexpectedly large, or timeout-heavy. This is diagnostic evidence, not
a stable API contract.

## Demo Compose Stack Proof

Use `scripts/verify-demo-compose-answers.sh` to prove the credential-free demo
stack (`${ESHU_DEPLOY_CHECKOUT}/compose/docker-compose.demo.yaml`, moved to
eshu-deploy under #8871) converges the corpus and answers the five
`specs/demo-first-answers.v1.yaml` questions over HTTP. It is failing-test-first
(red before the overlay exists, green after): it boots the stack with zero
credential env, asserts each question over HTTP with no `Authorization` header,
then runs `docker compose down -v --remove-orphans` and asserts zero leftover
containers, volumes, or networks. Two grep gates run before the boot: no
`:?`-required env var in any demo compose file, and no `*_TOKEN` /
external-provider `*_API_KEY` / cloud-credential env anywhere in the demo path.

## Process Profiling

Use [Profiling and concurrency](profiling-and-concurrency.md)
for `ESHU_PPROF_ADDR`, concurrency knobs, and phase CPU capture.
