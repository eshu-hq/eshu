<!-- docs-catalog
title: Docs Home
description: Routes new readers to first-run, tutorials, how-to, concepts, reference, and operations paths.
type: project
audience: new-user, practitioner, operator
entrypoint: false
landing: true
-->

# Build an evidence graph for your engineering organization

Eshu links your code, infrastructure, dependencies, documentation, and
incidents into one self-hosted graph. Engineers query it from the Console, CLI,
or HTTP API, and AI assistants connect over MCP. Every answer cites its source
files and carries a confidence label — when required data is missing or
disabled, Eshu tells you instead of guessing.

[Demo mode (zero credentials)](getting-started/first-five-questions.md){ .md-button .md-button--primary }
[First successful run](getting-started/first-successful-run.md){ .md-button }
[Connect MCP](mcp/index.md){ .md-button }

## How teams adopt Eshu

1. **Try the demo** — run `eshu demo up` on synthetic data with zero credentials.
2. **Connect your stack** — deploy with Docker Compose or Kubernetes Helm (`eshu-deploy`).
3. **Wire AI assistants** — run `eshu mcp setup` for Claude, Codex, Cursor, VS Code, or Antigravity.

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
    - [Security & data boundary (CISO brief)](operate/security-and-data-boundary.md)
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
