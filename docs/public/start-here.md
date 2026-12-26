<!-- docs-catalog
title: Start Here
description: Helps first-time readers choose the right Eshu setup, usage, operations, or reference path.
type: how-to
audience: new-user
entrypoint: true
landing: false
-->

# Start here

Use this page to choose your first Eshu doc without reading the whole site.

If you are brand new and want to try Eshu with zero credentials, start with
[Demo Mode](getting-started/demo-mode.md) (`eshu demo up`). When you are ready
to index one of your own repositories, follow
[First Successful Run](getting-started/first-successful-run.md).

## Pick your goal

| Goal | First page |
| --- | --- |
| Try Eshu in minutes with zero credentials (synthetic org) | [Demo Mode](getting-started/demo-mode.md) |
| Get one complete local run against your own repo | [First Successful Run](getting-started/first-successful-run.md) |
| Go from `docker compose up` to a logged-in dashboard with SSO | [Console First Five Minutes](getting-started/console-first-five-minutes.md) |
| Run Eshu on your laptop | [Run locally](run-locally/index.md) |
| Connect Codex, Claude, Cursor, VS Code, or another MCP client | [Connect MCP](mcp/index.md) |
| Index repositories and ask questions | [Use Eshu](use/index.md) |
| Trace a vulnerable dependency to its images and owners | [Use Cases](use-cases.md) |
| Audit secrets, IAM, and supply-chain posture | [Security Intelligence](reference/security-intelligence.md) |
| Deploy Eshu for a team | [Deploy Eshu](deployment/index.md) |
| Deploy Eshu on EKS | [Deploy to EKS](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/eks/index.md) |
| Keep a running service healthy | [Operate Eshu](operate/index.md) |
| Troubleshoot stale answers, slow indexing, or auth errors | [Troubleshooting](operate/troubleshooting.md) |
| See all system, workflow, and deployment diagrams | [Flow Atlas](concepts/flows/index.md) |
| Understand the architecture and graph model | [Understand Eshu](understand/index.md) |
| Work on Eshu with an AI agent | [Code with agents](guides/coding-with-agents.md) |
| Prove a change works before opening a PR | [How Eshu proves itself](concepts/how-eshu-proves-itself.md) |
| See what is planned before the next stable release | [Roadmap](roadmap.md) |
| Look up exact commands or flags | [CLI Reference](reference/cli-reference.md) |

## Choose a local path

Most first-time readers and local developers start with Docker Compose (backed
by Neo4j and Postgres):

- Use [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)
  (`compose/docker-compose.yaml` for published pre-built images, or
  `compose/docker-compose.neo4j.yml` to build from a local `eshu` checkout) for
  both evaluation and local development.
- Embedded [Local binaries](run-locally/local-binaries.md) (`eshu graph start`
  with embedded NornicDB) are not currently validated and are deferred until an
  embedded graph backend is qualified.

See [Run locally](run-locally/index.md) for the full comparison.

## Use indexed data

- [Index repositories](use/index-repositories.md)
- [Ask code questions](use/code-questions.md)
- [Trace infrastructure](use/trace-infrastructure.md)
- [Work through use cases](use-cases.md), from supply-chain triage to environment comparison
- [Use starter prompts](guides/starter-prompts.md)

## Operate a running service

- [Health checks](operate/health-checks.md)
- [Telemetry](operate/telemetry.md)
- [Tuning playbook](operate/tuning-playbook.md)
- [Troubleshooting](operate/troubleshooting.md)
