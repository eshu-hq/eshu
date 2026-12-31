# Scripts

This directory holds local verification, hook, generator, and runtime helper
scripts for Eshu maintainers. Most scripts assume they are run from a fresh
checkout with Go, Docker, Postgres client tools, and `rg` available.

## Directory Layout

Only top-level human entrypoints (`README.md`, `install.sh`, and
`install-local-binaries.sh`) and external `eshu-deploy` Compose bind-mount
contracts (`remote-e2e-corpus-preflight.sh`,
`remote-e2e-scanner-sbom-preflight.sh`) stay at `scripts/` root. Everything
else is grouped by purpose:

| Directory | Role |
| --- | --- |
| `scripts/verify/` | Contract verifiers, release gates, and static checks (kebab-case, `verify-` prefix stripped) |
| `scripts/generate/` | Deterministic generators and baseline refreshers (`generate-` prefix stripped; `refresh-*` / `extend-*`) |
| `scripts/run/` | Live proof runners, demo orchestrators, benchmarks, and remote E2E scripts (`run-` prefix stripped) |
| `scripts/dev/` | Pre-commit, pre-push, `pre-pr`, proof gates, conflict recovery, and developer helpers |
| `scripts/ci/` | Pin-verified CI tool containers, image mirrors, release tags, and PR plan filters |
| `scripts/baselines/` | Script-owned burn-down baselines, ceilings, and `moved-file-refs-allowlist.txt` |
| `scripts/tests/` | Hermetic `test-*` / `test_*` self-test mirrors, `suites/`, `fixtures/`, and `testdata/` |
| `scripts/lib/` | Shared libraries: shell/data helpers in `ifa/`, `golden/`, and `common/`; importable Python modules kept flat in `snake_case`, `agents_audit/`, and registry data dir `postgres_scheduled_inventory.d/` (the Ifá family registry lives in `specs/ifa-family-registry.v1.yaml`) |

## Policy: Where New Gates Belong

New static-analysis or workflow/YAML gates belong in `go/tools/internal/devcmd/`
(for example `go/tools/internal/devcmd/ci-gates` or a dedicated
`go/tools/internal/devcmd/<gate>` command) with Go tests, not multi-file bash/awk
scripts. Keep new shell files in `scripts/` limited to thin wrappers,
container/Compose orchestration, or operator proof runners that cannot live in
Go. New Python library modules belong in real packages under `scripts/lib/`,
never as new flat `live_*` or `ifa_*` files.

## Selected Script Notes

Use `install-local-binaries.sh` when you need the full local service binary
set on `PATH` with the same names Eshu expects at runtime. From this checkout
it builds the in-tree `go/cmd/*` service binaries plus the pinned `eshu-api`
(`ESHU_API_REF`) and `eshu-mcp-server` (`ESHU_MCP_REF`) satellites. The
standalone `eshu` CLI comes from `install.sh`, which installs a
checksum-verified prebuilt release binary.

`install-local-binaries.sh` builds only the local owner `eshu-admin` binary
with `ESHU_LOCAL_OWNER_BUILD_TAGS=nolocalllm` by default. Set
`ESHU_LOCAL_OWNER_BUILD_TAGS=` only when you intentionally want a plain local
owner for explicit process-mode testing. Set `ESHU_VERSION=<version>` to embed
a specific version string (default `dev`).

The `scripts/verify/*-compose.sh` scripts are developer and DevOps proof lanes.
They start their own Compose project, choose ports, and tear the stack down
unless `ESHU_KEEP_COMPOSE_STACK=true` is set.

Hosted Kubernetes/Helm verifiers (`verify-hosted-helm-rollout-proof.sh`,
`verify-compose-helm-runtime-parity.sh`, `verify-hosted-security-posture.sh`,
`verify-hosted-network-policy-egress.sh`,
`verify-gitops-rendered-diff-preflight.sh`, and
`verify-hosted-ops-alert-pack.sh`) live in `eshu-hq/eshu-deploy` and are run
from an `ESHU_DEPLOY_CHECKOUT` checkout.

`.gitattributes` marks the root `/CHANGELOG.md` `merge=union`, so parallel PRs
rebase without a conflict.

`scripts/verify/remote-e2e-runtime-state.sh` is the post-start gate for the
hosted remote collector E2E stack. It does not start containers; run it after
the remote Compose stack is up to verify service health, checkpointed runtime
state, and aggregate supply-chain/readback counts. Use
`ESHU_REMOTE_E2E_COMPOSE_FILES` and `ESHU_REMOTE_E2E_ENV_FILE` when needed.

`scripts/verify/hosted-backup-restore-proof.sh` validates the public-safe
hosted backup, restore, and graph-rebuild proof packet. Mocked harness:
`scripts/tests/test-verify-hosted-backup-restore-proof.sh`.

`scripts/remote-e2e-corpus-preflight.sh` and
`scripts/remote-e2e-scanner-sbom-preflight.sh` stay at `scripts/` root as
external `eshu-deploy` `docker-compose.remote-e2e.yaml` bind-mount contracts
enforcing corpus bounds and scanner SBOM mounts for remote E2E stacks. Mocked
harnesses live in `scripts/tests/`.

`scripts/verify/performance-evidence.sh` is the CI tripwire for hot-path
runtime changes requiring benchmark and observability evidence markers.

`scripts/verify/package-docs.sh` is the CI tripwire requiring `doc.go` and
`README.md` on every changed Go package under `go/internal` or `go/cmd`.

`scripts/verify/docs-cli-env-refs.sh` is the blocking public-doc reference gate
for concrete `ESHU_*` tokens and command-specific long flags in fenced `eshu`
shell commands. Its burn-down baseline and frozen ceiling live in
`scripts/baselines/docs-cli-env-refs-baseline.txt` and
`scripts/baselines/docs-cli-env-refs-ceiling.txt`; its self-test is
`scripts/tests/test-verify-docs-cli-env-refs.sh`.

`scripts/verify/okta-saml-live-proof.sh` and
`scripts/verify/okta-oidc-live-proof.sh` render public-safe summaries from
operator-local Okta proof manifests kept under gitignored `.proof-artifacts/`.

`scripts/verify/security-intelligence-release-gate.sh` aggregates offline and
opt-in runtime/readback/k8s proofs for security-intelligence releases (runbook:
`docs/internal/gates/security-intelligence-release-gate.md`, harnesses in
`scripts/tests/`).

`scripts/ci/promote-moving-tags.sh` promotes moving GHCR tags with per-commit
digest and ancestry guards (harness:
`scripts/tests/test-promote-moving-tags.sh`).

`scripts/verify/audit-agents-invariants.py` audits scoped `AGENTS.md`
invariants against `specs/agents-invariant-audit/ledger.tsv` using
`scripts/lib/agents_audit/` (harness:
`scripts/tests/test-audit-agents-invariants.py`).
