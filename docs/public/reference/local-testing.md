# Local Testing Reference

This page is the public entry point for verifying changes to Eshu locally. For
first-time setup, use [Run Locally](../run-locally/index.md). For operator
checks, use [Operate Eshu](../operate/index.md) and
[Health Checks](../operate/health-checks.md).

## Core Verification Commands

Run the smallest check that covers your change before opening a pull request:

```bash
# Focused Go tests for touched packages
(cd go && go test ./internal/<package>/... -count=1)

# Selected local preflight checks for your branch
make pre-push
make pre-pr
make pre-pr-full

# Frontend and security preflights (when those surfaces change)
make frontend-preflight
make security-preflight
```

To inspect which checks apply to your changed paths:

```bash
bash scripts/dev/select-gates.sh --base origin/main --tier pre-pr --explain
bash scripts/verify-ci-gates-registry.sh --drift
```

## Golden Corpus And Conformance

- [Golden Corpus Gate](local-testing/golden-corpus-gate.md) — end-to-end
  deterministic snapshot verification over the representative corpus.
- [How Eshu Proves Itself](../concepts/ifa-conformance-platform.md#the-proof-landscape) — overview of
  Eshu's proof tiers and accuracy boundaries.
- [The Ifá Conformance Platform](../concepts/ifa-conformance-platform.md) —
  replay, determinism, and fault-injection conformance model.

## Common Compose Environment

When running Compose-backed checks against the canonical Neo4j local stack:

```bash
export ESHU_GRAPH_BACKEND=neo4j
export NEO4J_URI=bolt://localhost:7687
export NEO4J_USERNAME=neo4j
export NEO4J_PASSWORD=change-me
export DEFAULT_DATABASE=neo4j
export ESHU_NEO4J_DATABASE=neo4j
export ESHU_CONTENT_STORE_DSN=postgresql://eshu:change-me@localhost:15432/eshu
export ESHU_POSTGRES_DSN=postgresql://eshu:change-me@localhost:15432/eshu
```

For Postgres pool and write-pressure tuning, see
[Postgres Tuning](postgres-operations.md#hot-tables).

## Docs And Hygiene

Documentation changes under `docs/public/` require a clean strict MkDocs build
and whitespace check:

```bash
uv run --with mkdocs --with mkdocs-material --with pymdown-extensions \
  mkdocs build --strict --clean --config-file docs/mkdocs.yml
git diff --check
```

## Maintainer Guides

Internal verification runbooks, benchmark harnesses, CI gate tables, and
pre-push workflow details live in the repository under `docs/internal/`:

- [Maintainer testing guides](https://github.com/eshu-hq/eshu/tree/main/docs/internal/testing)
  (`docs/internal/testing/`): verification gates, quick verification matrix,
  pre-commit hooks, pre-push merge rules, profiling, and remote Compose suites.
- [CI Gates Reference](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/registry.md)
  (`docs/internal/gates/registry.md`): generated from `specs/ci-gates.v1.yaml`.
- [Run the proof suite](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/run-the-proof-suite.md)
  (`docs/internal/testing/run-the-proof-suite.md`): Ifá/Odù conformance
  execution guide.
