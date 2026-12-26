<!-- docs-catalog
title: Demo Mode and Your First Five Questions
description: Runs a credential-free demo stack against a synthetic organization and walks through five cross-domain, truth-labeled questions.
type: tutorial
audience: new-user, practitioner
time: 10 minutes
entrypoint: true
landing: false
-->

# Demo Mode and Your First Five Questions

`eshu demo` starts a self-contained Eshu stack seeded with the synthetic `acme`
organization (no provider credentials required), waits until indexing settles,
and prints your first truth-labeled answer. From there, five playbook-backed
questions walk one cross-domain hop at a time: code to deployment, deployment
to image, incident to service, cross-repo dependency, and observability to
workload.

## Prerequisites

- Docker with Compose v2.
- Standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli) (`v0.2.3+`) on
  `PATH` (install via `scripts/install.sh`; see
  [Run locally](../run-locally/index.md#prebuilt-cli-installer-vs-checkout-source-build)).
- Local checkouts of [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)
  (`compose/docker-compose.demo.yaml`) and
  [eshu](https://github.com/eshu-hq/eshu) cloned alongside each other (or
  pointed via `.env` per the
  [eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md)).

## Start the demo stack

From your `eshu-deploy` checkout:

```bash
eshu demo up
```

The first run builds images from source; on a warm cache it reaches a
correlated answer in a few minutes:

```text
First answer
  Q: Which workload does the api-svc repository run in, and which functions
     handle its routes?
  A: Workload api-svc (kind: service) is defined in repository api-svc.
     API surface exposes 2 …
  Truth: basis=hybrid capability=platform_impact.context_overview
         freshness=fresh level=derived profile=production
```

| Command | What it does |
| --- | --- |
| `eshu demo up` | Start the isolated `eshu-demo` project (`--project <name>` for parallel runs), wait for healthy status + indexed repos + empty queues, and print the first answer. |
| `eshu demo status` | Report whether the demo stack is running and indexed. |
| `eshu demo down` | Remove containers, named volumes, and networks together (and discard the ephemeral key `up` minted for the run). |

Add `--json` to any command for the `{data, truth, error}` envelope with
per-phase timings. If Docker is stopped, preflight fails before starting
anything; if indexing stalls, inspect
`docker compose -p eshu-demo -f compose/docker-compose.demo.yaml logs`.

## Resolve playbooks and read the demo token

Every question uses Eshu's built-in query playbooks (`eshu playbooks list`,
`eshu playbooks resolve <playbook-id> --input <key>=<value>`, MCP
`list_query_playbooks`/`resolve_query_playbook`, HTTP
`GET /api/v0/query-playbooks` and `POST /api/v0/query-playbooks/resolve`).
`resolve` is a deterministic planner that prints the exact bounded MCP tool or
HTTP call to run next.

To run the HTTP examples against the demo API (`http://127.0.0.1:18080`), read
the ephemeral bearer token once from your `eshu-deploy` checkout (or connect an
MCP client to the demo MCP endpoint):

```bash
DEMO_TOKEN="$(docker compose -p eshu-demo -f compose/docker-compose.demo.yaml exec -T eshu printenv ESHU_API_KEY)"
```

## Q1: Which workload does `api-svc` run in, and which functions handle its routes?

**Playbook:** `service_story_citation` (`get_service_story` →
`build_evidence_citation_packet`)

```bash
eshu playbooks resolve service_story_citation \
  --input service_name=api-svc --input environment=prod
eshu trace service api-svc --service-url http://127.0.0.1:18080 --api-key "$DEMO_TOKEN" --json
```

The response returns `code_to_runtime_trace`, `deployment_lanes`, and
`api_surface` (`endpoint_count`, `ordering: "deterministic"`). Because no Jira
or PagerDuty records reference `api-svc` in the demo org, Eshu marks the
envelope `partial` rather than hiding the gap.

## Q2: Which container image does `supply-chain-demo` run, and how was it linked?

**Playbook:** `demo_deployment_to_cloud_resource` (`list_kubernetes_correlations`)

```bash
eshu playbooks resolve demo_deployment_to_cloud_resource --input cluster_id=supply-chain-demo
curl -sf -H "Authorization: Bearer $DEMO_TOKEN" \
  "http://127.0.0.1:18080/api/v0/kubernetes/correlations?cluster_id=supply-chain-demo&limit=50"
```

The response reports `join_mode: "digest"` and `outcome: "exact"` because the
running workload's `image_ref` digest matches the deployment-source digest.

## Q3: Which service does incident `PSCD1` point to, and what evidence ties them together?

**Playbook:** `incident_context_evidence_path` (`get_incident_context` →
`get_service_story`)

```bash
eshu playbooks resolve incident_context_evidence_path --input incident_id=PSCD1
curl -sf -H "Authorization: Bearer $DEMO_TOKEN" \
  "http://127.0.0.1:18080/api/v0/incidents/PSCD1/context"
```

The response returns the PagerDuty incident timeline (`SVCSCD1` /
`supply-chain-demo`), related changes, `evidence_path`, and explicit
`ambiguous_evidence` and `missing_evidence` fields.

## Q4: Which repository depends on `github.com/acme/lib-common`, and where was it declared?

**Playbook:** `demo_dependency_cross_repo` (`list_package_registry_correlations`)

```bash
eshu playbooks resolve demo_dependency_cross_repo --input package_id=github.com/acme/lib-common
curl -sf -H "Authorization: Bearer $DEMO_TOKEN" \
  "http://127.0.0.1:18080/api/v0/package-registry/correlations?package_id=github.com/acme/lib-common&limit=50"
```

The response cites `orders-api`'s `go.mod` `require` block
(`outcome: "manifest_declared"`) alongside the package-registry correlation to
the owning repository.

## Q5: Which workload does Tempo trace coverage map to, and how fresh is it?

**Playbook:** `demo_observability_to_workload`
(`list_observability_coverage_correlations`)

```bash
eshu playbooks resolve demo_observability_to_workload --input provider=tempo
curl -sf -H "Authorization: Bearer $DEMO_TOKEN" \
  "http://127.0.0.1:18080/api/v0/observability/coverage/correlations?provider=tempo&limit=50"
```

The response returns `coverage_signal: "trace_signal"`,
`coverage_status: "covered"`, `outcome: "exact"`, and `source_class: "observed"`.

## Clean up and continue

Run `eshu demo down` when finished, then:

- Index your own repository with [First Successful Run](first-successful-run.md).
- Connect Claude Code, Cursor, VS Code, Codex, or Antigravity in
  [Connect MCP & Starter Prompts](../mcp/index.md).
- Explore more workflows in [Why Eshu & Use Cases](../why-eshu.md#real-world-use-cases).
