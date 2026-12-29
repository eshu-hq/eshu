# Scripts

This directory holds local verification, hook, generator, and runtime helper
scripts for Eshu maintainers. Most scripts assume they are run from a fresh
checkout with Go, Docker, Postgres client tools, and `rg` available.

## Script Categories

| Category | Location / pattern | Role |
| --- | --- | --- |
| Installers & local setup | `install.sh`, `install-local-binaries.sh`, `demo-corpus-loki-reconcile.sh` | Install the prebuilt `eshu` CLI, build local service binaries, and set up demo fixtures |
| Dev hooks & pre-push helpers | `dev/` (`pre-pr.sh`, `pre-push.sh`, `precommit-go.sh`, `prepush-proof-gate.sh`, `prove.sh`, `regen-conflicts.sh`) | Pre-commit and pre-push local floor, proof gates, and conflict recovery |
| Generators & refresh tools | `generate-*.sh`, `generate-*.py`, `refresh-*.sh`, `extend-*.sh` | Deterministic generation of CI gate docs, env/fact/validation inventories, dashboards, and baselines |
| CI image & workflow helpers | `ci/` (`compose.sh`, `mirror-images.sh`, `promote-moving-tags.sh`, `smoke-tools-image.sh`, `tools.Dockerfile`) | Pin-verified CI tool containers, image mirrors, release tags, and PR plan filtering |
| Active runners & verifiers | `run-*.sh`, `verify-*.sh`, `verify_*.sh`, `security_intelligence_release_gate.sh`, `audit-agents-invariants.py` | Live/offline proof runners, release gates, and contract verifiers with hermetic `test-*.sh` / `test-*.py` self-tests |
| Shared shell/Python libraries | `lib/` | Reusable helpers and fixtures sourced by active scripts and self-tests |

## Policy: Where New Gates Belong

New static-analysis or workflow/YAML gates belong in `go/tools/internal/devcmd/`
(for example `go/tools/internal/devcmd/ci-gates` or a dedicated
`go/tools/internal/devcmd/<gate>` command) with Go tests, not multi-file bash/awk
scripts. Keep new shell files in `scripts/` limited to thin wrappers,
container/Compose orchestration, or operator proof runners that cannot live in
Go.

## Selected Script Notes

Use `install-local-binaries.sh` when you need the full local service binary
set on `PATH` with the same names Eshu expects at runtime. From this checkout
it builds `eshu-admin`, `eshu-bootstrap-index`, `eshu-ingester`,
`eshu-reducer`, `eshu-collector-component-extension`, `eshu-derived-planner`,
`eshu-bootstrap-data-plane`, and `eshu-admin-status` (from `go/cmd/*`). The
HTTP API and MCP server no longer live in this tree: the script builds the
pinned eshu-api satellite as `eshu-api` (`ESHU_API_REF`) and the pinned
eshu-mcp satellite as `eshu-mcp-server` (`ESHU_MCP_REF`). The standalone
`eshu` CLI comes from `install.sh`, which installs a checksum-verified
prebuilt release binary.

`install-local-binaries.sh` builds only the local owner `eshu-admin` binary
with `ESHU_LOCAL_OWNER_BUILD_TAGS=nolocalllm` by default. The other binaries
are built plainly, matching deployment mode. Set `ESHU_LOCAL_OWNER_BUILD_TAGS=`
only when you intentionally want a plain local owner for explicit process-mode
testing.

Set `ESHU_VERSION=<version>` to embed a specific version string in the
in-tree builds. The script defaults to `dev`. The in-tree binaries accept
`--version` and `-v`; service binaries answer before opening telemetry,
Postgres, graph, queues, or listeners, so the check is safe in local scripts
and container probes.

The `verify_*_compose.sh` scripts are developer and DevOps proof lanes. They
start their own Compose project, choose ports, and tear the stack down unless
`ESHU_KEEP_COMPOSE_STACK=true` is set.

`verify-hosted-helm-rollout-proof.sh` moved to eshu-hq/eshu-deploy;
run it from an `ESHU_DEPLOY_CHECKOUT` checkout. It creates the
public-safe proof artifact for hosted Helm install, upgrade, and rollback
work: render, lint, Helm dry-run, required workloads and schema bootstrap
summary, optional API/MCP readback, and upgrade/rollback-mode failure when
durable-state, queue-state, Postgres restore, or graph rebuild assumptions
are missing. The mocked harness is
`test-verify-hosted-helm-rollout-proof.sh` (same directory in that checkout).

`.gitattributes` marks the root `/CHANGELOG.md` `merge=union`, so parallel PRs
rebase without a conflict. The pattern is anchored to the repository root so it
applies only to the repository changelog.

`verify-compose-helm-runtime-parity.sh` moved to eshu-hq/eshu-deploy;
run it from an `ESHU_DEPLOY_CHECKOUT` checkout. It is the static
hosted deployability gate for Compose-to-Kubernetes runtime parity: default
Compose, remote E2E Compose, profile-expanded remote collectors,
observability remote collectors, and Helm with ServiceMonitors enabled,
failing on missing services, critical env wiring, health or metrics probes,
Helm core workloads, or collector ServiceMonitor template coverage. The
mocked harness is `test-verify-compose-helm-runtime-parity.sh` (same
directory in that checkout).

`verify-hosted-security-posture.sh` and `verify-hosted-network-policy-egress.sh`
moved to eshu-hq/eshu-deploy; run them from an
`ESHU_DEPLOY_CHECKOUT` checkout
(`"${ESHU_DEPLOY_CHECKOUT}/scripts/verify-hosted-security-posture.sh"`,
`"${ESHU_DEPLOY_CHECKOUT}/scripts/verify-hosted-network-policy-egress.sh"`).
The posture verifier renders the Helm chart and fails closed on
inline credential-shaped env vars, missing API auth Secret refs, empty
credential Secret refs, public pprof binding, and public API docs without an
explicit verifier opt-in. Use `test-verify-hosted-security-posture.sh` (same
directory in that checkout) for the mutation harness. The egress verifier
renders the Helm chart and verifies hosted NetworkPolicy egress posture. It
flags broad egress as a governance risk and proves restricted mode for DNS,
datastore, graph, internal-service, collector-provider, semantic-provider,
and extension destination classes. Use
`test-verify-hosted-network-policy-egress.sh` for the mutation harness.

`verify_remote_e2e_runtime_state.sh` is the post-start gate for the hosted
remote collector E2E stack. It does not start containers. Run it after the
remote Compose stack is up to prove the API, MCP server, ingester,
resolution engine, workflow coordinator, and hosted collectors are healthy, and
the checkpointed runtime state is acceptable, before treating the run as
deployable proof. Smoke and full-corpus modes check finite proof safety
separately from continuous polling; representative mode accepts only the scoped
terminal contract documented in the remote E2E guide so scheduled collectors do
not make the inner-loop proof nondeterministic. API probes use a bounded
max-time and keep bearer tokens out of process arguments. It also
prints aggregate package, advisory, impact, security-alert, SBOM, and image
identity counts when those probes are required. Use
`ESHU_REMOTE_E2E_COMPOSE_FILES` as a colon-separated Compose file list and
`ESHU_REMOTE_E2E_ENV_FILE` when the stack uses a private env file.

`verify-gitops-rendered-diff-preflight.sh` moved to eshu-hq/eshu-deploy;
run it from an `ESHU_DEPLOY_CHECKOUT` checkout. It renders the
Helm chart with Argo CD overlay value files before a GitOps controller syncs
them, failing on placeholder rendered values, unpinned image tags,
chart-invalid exposure or schema-bootstrap combinations, and claim-driven
collectors without an active workflow coordinator. The output is a redacted
resource summary suitable for CI evidence. Use
`test-verify-gitops-rendered-diff-preflight.sh` (same directory in that
checkout) for the focused harness.

`verify-hosted-backup-restore-proof.sh` validates the public-safe hosted
backup, restore, and graph-rebuild proof packet. It fails closed on stale or
missing backup evidence, partial restore, graph rebuild without preserved
Postgres facts, parity drift, nonzero queue terminal state, missing API/MCP
readback, and private-data-shaped fields. It writes sanitized JSON and Markdown
summaries only. Use `test-verify-hosted-backup-restore-proof.sh` for the
mocked harness.

`verify-hosted-ops-alert-pack.sh` moved to eshu-hq/eshu-deploy;
run it from an `ESHU_DEPLOY_CHECKOUT` checkout
(`"${ESHU_DEPLOY_CHECKOUT}/scripts/verify-hosted-ops-alert-pack.sh"`). It
validates the hosted operations dashboard and alert pack: Grafana dashboard
JSON, required panels, standalone and Prometheus Operator alert parity,
required runbook annotations, bounded label usage, and Helm ServiceMonitor
render shape. Use `test-verify-hosted-ops-alert-pack.sh` (same directory in
that checkout) for the mutation harness.

`remote-e2e-corpus-preflight.sh` is the one-shot corpus guard used by
`$ESHU_DEPLOY_CHECKOUT/compose/docker-compose.remote-e2e.yaml`. Smoke mode is fixture-friendly, representative
mode is the 20-50 repository inner-loop gate, and full mode is the release
gate. `test-remote-e2e-corpus-preflight.sh` covers those bounds without
requiring Docker.

`remote-e2e-scanner-sbom-preflight.sh` validates the scanner-worker SBOM mount
before `workflow-coordinator` can plan scanner claims. Its harness is
`test-remote-e2e-scanner-sbom-preflight.sh`.

`verify-performance-evidence.sh` is the CI tripwire for hot-path runtime
changes. It inspects the actual PR diff, including brand-new collector
packages, and fails when changed Go code introduces Cypher, graph writes,
worker claims, leases, batching, or concurrency behavior, or when Compose/Helm
runtime config changes touch graph backend, worker, batching, timeout, or
pprof knobs without a tracked docs/reference/package note containing both
benchmark evidence and observability evidence markers.

`verify-package-docs.sh` is the CI tripwire for package-local documentation.
Any changed Go package under `go/internal` or `go/cmd` must already have
`doc.go` and `README.md`; new collectors and runtime packages
cannot land without the code-level context future agents and reviewers need.

`verify-docs-cli-env-refs.sh` is the blocking public-doc reference gate for
concrete `ESHU_*` tokens and command-specific long flags in conservative
fenced `eshu` shell commands, registered as `docs-cli-env-refs` and run in CI
by the `Product Contract Gates` job in `static-contract-gates.yml` (locally
through the registry-selected `make pre-pr` / `make pre-push` floor). It uses
`internal/env/registry` and a real built
Eshu CLI rather than copied allowlists. The companion mutation harness is
`test-verify-docs-cli-env-refs.sh`, whose piped and chained command-segment
cases live in `lib/test-verify-docs-cli-env-refs-segment-cases.sh`. Known legacy
environment debt is grouped by page in `docs-cli-env-refs-baseline.txt`, and the
gate also reports and asserts how many command segments it attributed and how
many `eshu` lines it declined to parse, so a scanner that stopped reading shell
fences fails instead of reporting a clean run. The immutable membership authority
is `docs-cli-env-refs-ceiling.txt`; it must remain the exact frozen set.
An exact code-owned count and canonical membership digest reject additions,
removals, and replacements. Only the mutable baseline may shrink.

`verify-okta-saml-live-proof.sh` turns an operator-local Okta SAML proof
manifest into public-safe JSON and markdown summaries. The manifest can name
only provider source classes, public SAML API paths, aggregate login/denial
counts, role names, decision families, timing classes, and required pass/fail
proof steps. Raw Okta org URLs, app IDs, metadata XML, certificates, users,
group values, SAML assertions, attributes, cookies, provider responses, and
audit bodies must remain outside the repository and public GitHub text. The
mocked harness test is `test-verify-okta-saml-live-proof.sh`. Put operator-local
inputs and generated summaries under `.proof-artifacts/`, which is ignored by
Git.

`verify-okta-oidc-live-proof.sh` turns an operator-local Okta OIDC proof
manifest into public-safe JSON and markdown summaries. The manifest can name
only provider source classes, public OIDC API paths, aggregate login, denial,
refresh, and revocation counts, role names, decision families, timing classes,
and required pass/fail proof steps. Raw Okta org URLs, app IDs, client secrets,
users, groups, OIDC tokens, cookies, provider responses, and audit bodies must
remain outside the repository and public GitHub text. The mocked harness test
is `test-verify-okta-oidc-live-proof.sh`. Put operator-local inputs and
generated summaries under `.proof-artifacts/`, which is ignored by Git.

`security_intelligence_release_gate.sh` aggregates the proofs required before
cutting the next prerelease image with vulnerability or security-intelligence
work. By default it runs the offline phases (state capture, focused Go tests,
synthetic parity fixtures) and emits a single `evidence.json` plus markdown
summary. The `proof-matrix`, `runtime`, `readback-proof`, `k8s`, and `provider` phases are
operator-opted into and never persist private data. The proof-matrix phase
accepts only aggregate representative-corpus coverage, readback counters, and
public follow-up issue refs, and requires captured CPU/memory, logs, and pprof.
The runtime phase requires an explicit clean or preserved run kind, sanitized
readback, pprof, CPU/memory, queue-terminal state, and aggregate volume proof;
preserved runs also point at the prior clean evidence packet. The
`readback-proof` phase accepts only aggregate API/MCP/CLI status and queue
counters; raw transcripts stay outside the repository. The companion test
harnesses `test-security_intelligence_release_gate.sh`,
`test-security_intelligence_release_gate_proof_matrix.sh`,
`test-security_intelligence_release_gate_runtime.sh`, and
`test-security_intelligence_release_gate_k8s.sh` cover the offline phases and
mocked runtime/k8s evidence against synthesized repos. The Kubernetes fixture
also covers ServiceMonitor, NetworkPolicy, PodDisruptionBudget,
schema-bootstrap Job, Helm manifest, pprof, queue, log, and resource snapshot
evidence. The runbook lives at
`docs/internal/gates/security-intelligence-release-gate.md`.

`ci/promote-moving-tags.sh` reads GHCR through a pull-scoped Bearer token
from the fixed GHCR token endpoint. Each retry refreshes the token, checks
the per-commit digest, and preserves the existing ancestry guard before
changing moving tags. Registry errors fail closed; they cannot become an
absent-tag decision. `test-promote-moving-tags.sh` covers the protocol and
ancestry cases without network access or tag writes.

`audit-agents-invariants.py` audits the rules of the scoped `AGENTS.md` files
removed and writes `specs/agents-invariant-audit/ledger.tsv`. Check
mode (the default) exits 1 when a rule has no accepted disposition or the
committed ledger differs, byte for byte, from a regeneration at this head. It needs full git
history and a Go toolchain. `test-audit-agents-invariants.py` is its offline
self-test. The script's library is in `lib/agents_audit/`.
