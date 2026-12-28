<!-- docs-catalog
title: Deploy Eshu
description: Landing hub for choosing a deployment topology, understanding service runtimes, configuring Postgres read routing, and onboarding teams.
type: operate
audience: operator, practitioner
entrypoint: true
landing: true
-->

# Deploy Eshu

Use this section when you are standing up, sizing, or onboarding teams onto a
shared Eshu deployment.

Eshu separates deployment manifests and Helm charts into the companion
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy) repository, while this
repository owns the service contracts, runtime boundaries, and operational
behavior documented below.

## Choose a deployment shape

| Need | Topology | Start here |
| --- | --- | --- |
| Try Eshu in minutes with zero credentials | Synthetic local demo | [Demo Mode](../getting-started/first-five-questions.md#start-the-demo-stack) |
| Run the full API + MCP + Postgres + Neo4j stack locally (evaluation and local dev) | Docker Compose (`eshu-deploy`) | [Docker Compose Guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md) |
| Deploy a shared team service on Kubernetes | Helm chart (`eshu-deploy`) + external Postgres & Neo4j | [Helm Quickstart](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-quickstart.md) |
| Deploy on AWS EKS | EKS blueprints (`eshu-deploy`) | [Deploy to EKS](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/eks/index.md) |
| Experimental embedded local binary mode (unvalidated NornicDB) | Local CLI + embedded graph (not currently validated) | [Run Locally](../run-locally/index.md) |

See [Deployment Topology Flow](../concepts/flows/index.md#deployment-topology) for a
visual diagram of every service, store, and ingress path.

### Local vs. hosted topology

```mermaid
flowchart TB
  subgraph Local["Local Evaluation (Single Host)"]
    LCLI["eshu local mcp\n(SQLite stdio, 1 repo)"]
    LComp["Docker Compose (eshu-deploy)\neshu-api :8080 · eshu-mcp :8081\nlocal Postgres + Neo4j"]
  end
  subgraph Hosted["Shared Team Deployment (Kubernetes / Helm)"]
    HAuth["OIDC / SAML / Scoped Tokens\n+ Console UI"]
    HWork["eshu-api · eshu-mcp · Ingester\nReducer · Optional Collectors"]
    HStore[("Managed PostgreSQL +\nNeo4j Cluster")]
    HAuth --> HWork --> HStore
  end
```

## Service runtime ownership

Each Eshu runtime has one job and one scaling shape. Before tuning replicas or
debugging a rollout, check which service owns the boundary:

| Page | What it covers |
| --- | --- |
| [Service Runtimes](service-runtimes.md) | Full runtime map, core services, collectors, satellite scanners, health vs completeness probes, and MCP HTTP auth rules. |
| [Bootstrap Services](service-runtimes-bootstrap.md) | Schema bootstrap Job and one-shot `bootstrap-index` seeding. |

## Storage, scaling, and onboarding

| Topic | Guide |
| --- | --- |
| Canonical graph backend | **Neo4j** is the supported primary graph backend for shared deployments. See [Graph Backend Operations](../reference/graph-backend-operations.md). |
| Postgres read scaling | Route read-only query traffic to a Postgres replica with writer-checkpoint fencing: [Postgres Read Routing](../reference/postgres-operations.md#postgresql-read-routing). |
| Team onboarding | Hand a team a scoped API/MCP setup and verified first-answer report: [Hosted Operations Runbook](../operate/hosted-operations-runbook.md). |
| Governance before onboarding | Confirm auth, redaction, semantic-provider, and extension rules: [Hosted Governance Posture](../operate/hosted-governance.md). |
| Credential hygiene | Remove accidentally exposed credential files from indexed state: [Credential File Cleanup](credential-file-cleanup.md). |
| Production checks & rollbacks | [Kubernetes Production Checklist](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/production-checklist.md) and [Upgrades and Rollbacks](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/upgrades-rollbacks.md). |

## Next after deployment

Once pods are Ready and `/api/v0/index-status` confirms ingestion is current,
switch to [Operate Eshu](../operate/index.md) for monitoring, tuning, and
symptom-first [Troubleshooting](../operate/troubleshooting.md).
