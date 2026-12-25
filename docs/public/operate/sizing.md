<!-- docs-catalog
title: Sizing and resource footprint
description: The default CPU, memory, and storage requests Eshu ships with, what drives growth, and how to size Postgres and Neo4j for a first deployment.
type: operate
audience: operator, evaluator
entrypoint: false
landing: false
-->

# Sizing and resource footprint

This page lists the resources Eshu asks for by default and what makes them
grow. These are shipped defaults, not measured recommendations for your
corpus. Size from a measurement of your own repositories before you commit to
hardware.

## What runs

A deployment has two kinds of pieces:

- **Eshu services:** the HTTP API (`eshu-api`), the MCP server, the ingester
  (Git intake and parsing), the resolution engine (the reducer), the projector,
  the workflow coordinator, and any optional collectors you enable.
- **Two databases you operate:** PostgreSQL (facts, queues, content, and read
  models) and Neo4j (the linked graph). These are where most of the memory and
  storage go.

## Helm chart defaults

The [Helm chart](https://github.com/eshu-hq/eshu-deploy/tree/main/helm/eshu)
ships these per-pod defaults in `helm/eshu/values.yaml`. All workloads default
to one replica.

| Workload (values key) | CPU request / limit | Memory request / limit | Storage |
| --- | --- | --- | --- |
| HTTP API, standalone `eshu-api` (`extractedApi`) | 500m / 2 | 2 GiB / 8 GiB | none |
| Headless core lifecycle process, `eshu-core-api` (`api`) | 500m / 2 | 2 GiB / 8 GiB | none |
| MCP server (`mcpServer`) | 500m / 2 | 2 GiB / 8 GiB | none |
| Ingester (`ingester`) | 1 / 8 | 1 GiB / 32 GiB | 100 GiB workspace PVC for cloned repositories |
| Resolution engine, the reducer (`resolutionEngine`) | 500m / 8 | 1 GiB / 32 GiB | none |
| Workflow coordinator (`workflowCoordinator`) | 500m / 2 | 2 GiB / 8 GiB | none |
| Scanner worker (`scannerWorker`) | 1 / 4 | 2 GiB / 4 GiB | none |
| Schema bootstrap job (`schemaBootstrap`) | 100m / 1 | 128 MiB / 1 GiB | none |
| Each optional collector | 250m request | 512 MiB request | none |

The ingester and the resolution engine have the highest ceilings. The ingester
parses whole repositories, and the resolution engine joins facts from many
sources at once. Their memory use grows with the size of the largest
repositories and scopes, not with the number of API users.

Check the chart's `values.yaml` for the version you install; defaults can
change between pre-release charts.

## Postgres and Neo4j

Postgres and Neo4j are external to the chart, so their size is your call.
Start here and adjust from measurements:

- **Postgres** holds every fact generation plus content and read models.
  Storage grows with the number of repositories, how often they change, and
  how many optional collectors you turn on. Leave headroom for retained older
  generations and for index growth. Eshu needs the `pg_trgm` extension.
- **Neo4j** holds the linked graph. Give it enough page cache to hold the hot
  part of the graph in memory, and a heap sized for your largest traversals.
  See the Neo4j section of the [Tuning playbook](tuning-playbook.md).

## Laptop Docker Compose

The local Compose stack in
[eshu-deploy](https://github.com/eshu-hq/eshu-deploy) runs about ten containers:
Postgres, the graph store, schema and bootstrap jobs, the API, a headless core
lifecycle process, the MCP server, the ingester, the resolution engine, and the
projector. The workflow coordinator is profile-gated in Compose: it runs as the
standalone `eshu-workflow` runtime only when you enable its profile. The Neo4j
variant
(`compose/docker-compose.neo4j.yml`) starts Neo4j with a 512 MiB heap and a
512 MiB page cache by default (configurable via the Neo4j memory overrides in
[Compose test environment variables](../reference/environment-compose-tests.md)).

No minimum laptop size has been measured and published. The
[Kubernetes prerequisites](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/prerequisites.md)
guide suggests `2–4` vCPU and `8–16 GiB` of RAM in total for laptop evaluation,
so give Docker Desktop in that range, index a handful of repositories first, and
watch `docker stats` while the first index runs. The first start also builds
every image from source, which needs several gigabytes of free disk for the Go
build cache and image layers.

## What makes Eshu grow

| Driver | Grows |
| --- | --- |
| Number and size of repositories | Ingester workspace, Postgres facts and content, graph size |
| Change frequency | Postgres fact generations, reducer queue depth |
| Optional collectors (cloud, registries, observability) | Postgres facts, graph size, reducer work |
| Concurrent users and AI assistants | API and MCP CPU, Neo4j read load |

## Related pages

- [Tuning playbook](tuning-playbook.md)
- [Backup and restore](backup-and-restore.md)
- [Health checks](health-checks.md)
- [Helm quickstart](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-quickstart.md)
