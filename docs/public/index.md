<!-- docs-catalog
title: Docs Home
description: Routes new readers to first-run, tutorials, how-to, concepts, reference, and operations paths.
type: project
audience: new-user, practitioner, operator
entrypoint: false
landing: true
-->

# Build an evidence graph for your engineering organization

Eshu turns your repositories, infrastructure, dependencies, documentation,
incidents, and runtime signals into one self-hosted context graph. Engineers
ask in the Console, CLI, or HTTP API; AI assistants ask over MCP. Every answer
carries a wire-level `truth.level` (`exact`, `derived`, `partial`, or
`fallback`), reports `missing_evidence` when required data is absent, or refuses
with `unsupported_capability` when the active profile cannot answer accurately.

[Demo mode (zero credentials)](getting-started/first-five-questions.md){ .md-button .md-button--primary }
[First successful run](getting-started/first-successful-run.md){ .md-button }
[Connect MCP](mcp/index.md){ .md-button }

## How teams adopt Eshu

```mermaid
flowchart LR
  Step1["1. Try the demo\n(eshu demo up, zero credentials)"] --> Step2["2. Connect your stack\n(Docker Compose or Helm)"]
  Step2 --> Step3["3. Wire AI assistants\n(eshu mcp setup)"]
```

## Choose your path

<div class="grid cards" markdown>

-   **Engineers**

    Index your repositories, trace call chains and blast radius before a change
    lands, and inspect code-to-cloud ownership.

    - [First successful run](getting-started/first-successful-run.md)
    - [Ask code questions](use/code-questions.md)
    - [Index repositories](use/index-repositories.md)
    - [Trace infrastructure](use/trace-infrastructure.md)
    - [All how-to guides](use/index.md)

-   **AI Agent Builders**

    Connect Claude, Codex, Cursor, VS Code, or Antigravity over MCP so your
    assistant cites indexed graph evidence instead of guessing.

    - [Connect MCP](mcp/index.md)
    - [Ask Eshu from an assistant](tutorials/ask-from-assistant.md)
    - [Starter prompts](mcp/index.md#starter-prompts)
    - [MCP reference](reference/mcp-reference.md)
    - [HTTP API reference](reference/http-api.md)

-   **Platform & Security Operators**

    Deploy the shared stack on Docker Compose or Kubernetes, trace vulnerable
    dependencies to running workloads, and monitor queue health.

    - [Deployment overview](deployment/index.md)
    - [Deployment topology](concepts/flows/index.md#deployment-topology)
    - [Supply-chain traceability](supply-chain-traceability.md)
    - [Trace a vulnerable dependency](tutorials/trace-vulnerable-dependency.md)
    - [Operate Eshu](operate/index.md) · [Health checks](operate/health-checks.md) · [Troubleshooting](operate/troubleshooting.md)

-   **Architects & Leaders**

    Evaluate how the facts-first pipeline, truth labels, and proof gates fit
    your organization without installing anything first.

    - [Why Eshu & engineering leaders](why-eshu.md)
    - [Start here](start-here.md) · [Use cases](why-eshu.md#real-world-use-cases)
    - [How Eshu works](concepts/how-it-works.md) · [System architecture](architecture.md)
    - [Reference contracts](reference/index.md) · [Roadmap](roadmap.md)
    - [End-to-end tutorials](tutorials/index.md)

</div>

## Run your first guided check

Both guided entry commands ship in standalone
[`eshu-cli`](https://github.com/eshu-hq/eshu-cli) (`v0.2.3+`, installed via
`scripts/install.sh`).

Want a zero-credentials synthetic organization first? From an
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy) checkout, run:

```bash
eshu demo up
```

Already running a local Compose or hosted stack against your own repositories?
Confirm readiness and run your first bounded query with:

```bash
eshu first-run
```

Read [Demo mode & first five questions](getting-started/first-five-questions.md) or
[First successful run](getting-started/first-successful-run.md), then open
[Connect MCP](mcp/index.md) when you are ready to wire Claude, Codex, Cursor,
VS Code, or another MCP client.
