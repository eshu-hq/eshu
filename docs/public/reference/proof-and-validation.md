<!-- docs-catalog
title: Proof And Validation
description: Groups local gates, replay evidence, benchmarks, security checks, and runtime acceptance proof.
type: proof
audience: maintainer, operator
entrypoint: true
landing: false
-->

# Proof And Validation

Proof and validation pages preserve the evidence gates that make Eshu safe to
change and operate. They are maintainer- and operator-facing lookup material,
not first-run choices.

## What Lives Here

| Family | Examples |
| --- | --- |
| Local and CI gates | [Local Testing](local-testing.md), [Verification Gates](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/verification-gates.md), and [Pre-commit Hooks](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/pre-commit-hooks.md) |
| Replay and cassette proof | [Cassette And Replay Proof](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/cassette-replay.md) and [Replay Coverage Dashboard](generated/replay-coverage.md) |
| Benchmark and scale evidence | [Search Benchmark Evidence](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/search-benchmark-evidence.md) and [Scale Benchmark Artifact](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/scale-benchmark-artifact.md) |
| Collector and security proof | [All-Collector Readiness Proof Matrix](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/collector-readiness-proof-matrix.md), [Vulnerability Parity Gate](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/vulnerability-parity-gate.md), and [Security Intelligence Release Gate](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/security-intelligence-release-gate.md) |
| Runtime acceptance proof | [Remote E2E Runtime State](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/remote-e2e-runtime-state.md), [Remote Collector E2E](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/remote-collector-e2e.md), and [Remote Representative Acceptance](https://github.com/eshu-hq/eshu/blob/main/docs/internal/testing/remote-representative-acceptance.md) |

## Story Missing-Evidence Alignment

Supply-chain impact and repository stories keep missing-evidence reporting aligned with emitted reducer facts without adding graph traversals or inferring unbacked links:

- `reducer_supply_chain_impact_finding.missing_evidence` distinguishes absent runtime evidence from runtime evidence that exists but is not linked all the way to a vulnerable package, and impact explanation maps those reasons back to service and environment hops.
- Repository stories do not report `deployment_surface_unknown` when a repository already has workload evidence plus delivery or deployment evidence, even when platform labels are absent.
- Supply-chain impact findings attach reducer-proven service and environment anchors only through explicit operational evidence: repository-scoped CI/CD environment rows attach only when the finding already has a reducer-owned workload, service, or deployment anchor for the same repository. Repository-only package findings never inherit environments from repo names, image tags, branches, or free-text paths, and provenance-only deployment rows remain missing evidence.

## How To Use It

- New users should start with [First Successful Run](../getting-started/first-successful-run.md).
- Operators should start with [Operate](../operate/index.md) and come here for
  proof gates and acceptance evidence.
- Maintainers should cite the exact proof page and command in PRs instead of
  relying on a generic "docs build passed" claim.
