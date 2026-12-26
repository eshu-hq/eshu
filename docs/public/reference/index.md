<!-- docs-catalog
title: Reference
description: Routes readers to exact Eshu commands, schemas, contracts, gates, and source-of-truth details.
type: reference
audience: practitioner, operator, maintainer
entrypoint: false
landing: true
-->

# Reference

Use reference pages when you need exact commands, fields, schemas, routes,
contracts, gates, or source-of-truth details. If you are new to Eshu, start
with [Get Started](../index.md) or [Tutorials](../tutorials/index.md) first;
reference pages are optimized for lookup.

## Main Areas

| Area | Use it for |
| --- | --- |
| [API and MCP](http-api.md) | HTTP routes, MCP tool contracts, capability matrices, and client behavior. |
| [CLI and assistants](cli-reference.md) | CLI commands, assistant setup details, first-run evidence, and MCP client guidance. |
| [Configuration and runtime](environment-variables.md) | Environment variables, storage/runtime settings, readiness probes, and runtime admin behavior. |
| [Contract reference](contracts.md) | Durable source contracts for facts, collectors, reducers, evidence packets, security intelligence, and generated reference families. |
| [Proof and validation](proof-and-validation.md) | Proof gates, validation matrices, local testing, replay coverage, security gates, and benchmark evidence. |
| [Docs catalog metadata](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/docs-catalog.md) | Metadata schema and verifier contract for the human-first documentation IA. |
| [Local host and capabilities](capability-catalog.md) | Capability catalogs, authorization, local-host lifecycle, graph backend behavior, and query playbooks. |
| [Supported versions and boundaries](supported-versions-and-boundaries.md) | Bundled Terraform provider ceilings, parser/resolver coverage, package ecosystems, SBOM/attestation limits, integration contracts, and CLI/Console boundaries. |
| [Telemetry](telemetry/index.md) | Metrics, traces, logs, runtime signals, and cross-service correlation. |
| [Languages](../languages/feature-matrix.md) | Parser and infrastructure-language support reference. |

## Audience Rules

- Human onboarding pages link here only when a reader needs an exact contract.
- Operator procedures stay under [Operate](../operate/index.md) and link back to
  reference pages for deeper details.
- Maintainer, proof, and contract-heavy material remains searchable and
  linkable here, but it is grouped by lookup task instead of appearing as a
  beginner path.
