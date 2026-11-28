<!-- docs-catalog
title: Docs Home
description: Routes new readers to first-run, tutorials, how-to, concepts, reference, and operations paths.
type: project
audience: new-user, practitioner, operator
entrypoint: false
landing: true
-->

# Build an evidence graph for your engineering organization

Start with one successful run, then connect code, documentation, dependencies,
infrastructure, incidents, runtime, and AI assistants into one queryable
organizational knowledge graph with evidence at every hop.

[Demo mode (zero credentials)](getting-started/demo-mode.md){ .md-button .md-button--primary }
[First successful run](getting-started/first-successful-run.md){ .md-button }
[Connect MCP](mcp/index.md){ .md-button }

## Choose the kind of help you need

<div class="grid cards" markdown>

-   **Concepts**

    Understand Eshu's data model, evidence graph, and core ideas.

    [Explore concepts](concepts/how-it-works.md)

-   **How-to guides**

    Complete focused tasks after Eshu is running.

    [Browse guides](use/index.md)

-   **Tutorials**

    Learn by doing with practical, end-to-end walkthroughs.

    [View tutorials](tutorials/index.md)

-   **Reference**

    Look up API, MCP, CLI, environment, and contract details.

    [See reference](reference/index.md)

</div>

## Start with your goal

<div class="grid cards" markdown>

-   **New to Eshu**

    Get from zero to one indexed repository, then choose the next path.

    - [Demo mode (zero credentials)](getting-started/demo-mode.md)
    - [First successful run](getting-started/first-successful-run.md)
    - [Start here](start-here.md)
    - [What Eshu helps with](use-cases.md)

-   **Using Eshu**

    Index repositories, ask code questions, and connect an assistant through MCP.

    - [Index repositories](use/index-repositories.md)
    - [Ask code questions](use/code-questions.md)
    - [Connect MCP](mcp/index.md)

-   **Deploying Eshu**

    Move from a local run to a shared Kubernetes service.

    - [Deployment overview](deployment/index.md)
    - [Deployment topology diagram](concepts/flows/deployment-topology.md)
    - [Helm quickstart (eshu-deploy)](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-quickstart.md)

-   **Operating Eshu**

    Check health, watch freshness, tune slow paths, and troubleshoot stale answers.

    - [Troubleshooting and support](operate/troubleshooting.md)
    - [Monitor health](operate/health-checks.md)
    - [Diagrams and Flow Atlas](concepts/flows/index.md)

</div>

## Choose a tutorial

<div class="grid cards" markdown>

-   **Trace a vulnerable dependency**

    Follow evidence from an alert to the images, workloads, and source that own it.

    [Open tutorial](tutorials/trace-vulnerable-dependency.md)

-   **Ask Eshu from an assistant**

    Use natural language in Claude, Codex, Cursor, or VS Code to get evidence-backed answers.

    [Connect MCP](tutorials/ask-from-assistant.md)

-   **Index repositories**

    Connect Git providers and index code at scale.

    [Start indexing](tutorials/index-repositories.md)

-   **Deploy on Kubernetes**

    Deploy Eshu with Helm and validate the rollout.

    [Deploy with Helm](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-quickstart.md)

-   **Find unmanaged AWS resources**

    Discover cloud inventory and trace resources back to owners.

    [Trace infrastructure](use/trace-infrastructure.md)

-   **Debug stale answers**

    Identify why an answer is outdated and fix the ingestion or reducer path.

    [Troubleshooting](tutorials/debug-stale-answers.md)

</div>

## Explore by role

| Role | Start here | Then read |
| --- | --- | --- |
| New engineer | [Demo mode](getting-started/demo-mode.md) | [How Eshu works](concepts/how-it-works.md) |
| Software engineer | [Ask code questions](use/code-questions.md) | [Starter prompts](guides/starter-prompts.md) |
| Platform engineer | [Trace infrastructure](use/trace-infrastructure.md) | [Deploy to Kubernetes](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/index.md) |
| Security engineer | [Supply-chain traceability](supply-chain-traceability.md) | [Security intelligence](reference/security-intelligence.md) |
| Operator | [Health checks](operate/health-checks.md) | [Tuning playbook](operate/tuning-playbook.md) |
| Evaluator or contributor | [Roadmap](roadmap.md) | [Release log](releases/index.md) |

## Run your first guided check

Want a zero-credentials synthetic organization first? From an
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy) checkout, run:

```bash
eshu demo up
```

Already running a local Compose or hosted stack against your own repository?
Verify readiness and run your first bounded query with:

```bash
eshu first-run
```

Read [First successful run](getting-started/first-successful-run.md), then
open [Connect MCP](mcp/index.md) when you are ready to ask questions from
Claude, Codex, Cursor, VS Code, or another MCP client.
