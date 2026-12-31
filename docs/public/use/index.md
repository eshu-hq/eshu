<!-- docs-catalog
title: Use Eshu
description: Routes readers to task-focused guides after Eshu is running locally or for a team.
type: how-to
audience: practitioner, contributor
entrypoint: false
landing: true
-->

# Use Eshu

Use these pages after Eshu is running locally or deployed for a team. If Eshu
is not running yet, start with
[First successful run](../getting-started/first-successful-run.md).

Start with one concrete thing: a repository, function, workload, deployment
object, cloud resource, or environment.

## Common Workflows

| Goal | Start here |
| --- | --- |
| Add repository data | [Index repositories](index-repositories.md) |
| Ask code questions and find parallel implementations | [Ask code questions](code-questions.md) |
| Trace workloads, shared infrastructure, visualization, and bundles | [Trace infrastructure](trace-infrastructure.md) |
| Connect an assistant and use starter prompts | [Connect MCP](../mcp/index.md) |

## All Task Guides

### Ask and explore

- [Starter prompts](../mcp/index.md#starter-prompts) — ready-made prompts for your first questions.
- [Relationship graph examples](../guides/relationship-graphs.md) — see how linked answers look in practice.
- [Find parallel implementations](code-questions.md#find-parallel-implementations) — spot code that does the same job twice.
- [Visualize query results](trace-infrastructure.md#visualize-query-results) — turn answers into pictures you can share.
- [Work with bundles](trace-infrastructure.md#work-with-bundles) — package and move indexed data.
- [Trace shared infrastructure](trace-infrastructure.md#trace-shared-infrastructure) — follow one database, queue, or secret to everything that shares it.

### Supply chain and re-platforming

- [Supply-chain traceability](../supply-chain-traceability.md) — walk one vulnerable dependency end to end.
- [Replatforming runbook](../guides/replatforming-runbook.md) — plan a cloud move with Eshu's evidence and worked demo.

### Extend Eshu and contribute

- [Collector authoring](../guides/collector-authoring.md) — add or grow a collector family.
- [Correlation pack authoring](../guides/correlation-pack-authoring.md) — write a `correlation-pack/v1` document and run `eshu-conformance correlation-dsl`.
- [Terraform provider support](../guides/terraform-provider-schemas.md) — add and update Terraform providers.
- [Fixture ecosystems](../guides/fixture-ecosystems.md) — build the test worlds new support is proven against.
- [Contributing & coding with agents](../contributing.md) — style guide, agent workflows, and license.

### Report issues and run CI

- [Report a wrong answer](../guides/report-wrong-answer.md) — tell us when Eshu gets it wrong, with evidence.
- [CI/CD](../guides/ci-cd.md) — run Eshu checks in your pipeline.

## Interfaces

Eshu exposes the same indexed model through three interfaces:

- CLI for local indexing and operator-friendly commands.
- MCP for AI assistants and IDE workflows.
- HTTP API for automation and internal platforms.

CLI read commands use the HTTP API. That includes `eshu list`, `eshu stats`,
`eshu index-status`, `eshu find ...`, `eshu analyze ...`, `eshu map`, and
`eshu trace service ...`.

Indexing commands are different:

- `eshu scan` runs bootstrap indexing and waits for readiness through the API.
- `eshu index` launches `eshu-bootstrap-index` without the readiness wait.

## Useful First Questions

- "Who calls `process_payment`?"
- "What code references this queue?"
- "What deploys this service?"
- "Which workloads share this database?"
- "What changes if this Terraform module changes?"
