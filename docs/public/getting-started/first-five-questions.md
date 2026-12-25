<!-- docs-catalog
title: Your First Five Questions
description: Walks through five cross-domain questions against the seeded demo organization to see Eshu's evidence-backed answers in action.
type: tutorial
audience: new-user, practitioner
time: 10 minutes
entrypoint: true
landing: false
-->

# Your First Five Questions

Once your demo stack is running (`eshu demo up`), these five questions walk
through one cross-domain correlation hop at a time: code to deployment,
deployment to container image, incident to service, cross-repo dependency, and
observability to workload.

Every question runs through Eshu's built-in query playbooks — the same catalog
available over CLI, MCP, and HTTP.

Resolve any playbook with the CLI:

```bash
eshu playbooks resolve <playbook-id> --input <key>=<value>
```

Or list every available playbook:

```bash
eshu playbooks list
```

Over MCP the same catalog is exposed as `list_query_playbooks` and
`resolve_query_playbook`; over HTTP it lives at `GET /api/v0/query-playbooks`
and `POST /api/v0/query-playbooks/resolve`. `eshu playbooks resolve` is a
deterministic planner — it does not execute the query itself, and instead prints
the exact bounded MCP tool or HTTP API call to run next, for example:

```json
{
  "step_id": "kubernetes_correlations",
  "tool": "list_kubernetes_correlations",
  "arguments": { "cluster_id": "supply-chain-demo", "limit": 50 },
  "expected_truth": "derived"
}
```

To run the HTTP examples below against your running demo stack
(`http://127.0.0.1:18080` by default), read the stack's ephemeral bearer token
from your `eshu-deploy` checkout once in your shell:

```bash
DEMO_TOKEN="$(docker compose -p eshu-demo -f compose/docker-compose.demo.yaml exec -T eshu printenv ESHU_API_KEY)"
```

Alternatively, connect an MCP client to the demo MCP endpoint and ask your
assistant to run the named tool for each question.

## Q1: Which workload does the `api-svc` repository run in, and which functions handle its routes?

**Playbook:** `service_story_citation`

```bash
eshu playbooks resolve service_story_citation \
  --input service_name=api-svc --input environment=prod
```

This resolves to `get_service_story` followed by `build_evidence_citation_packet`.
You can also run it directly from the CLI:

```bash
eshu trace service api-svc --service-url http://127.0.0.1:18080 --api-key "$DEMO_TOKEN" --json
```

Trimmed example response:

```json
{
  "service_name": "api-svc",
  "answer_metadata": {
    "coverage": {
      "endpoint_count": 2,
      "ordering": "deterministic",
      "truncated": false,
      "service_context_path": "/api/v0/services/api-svc/context"
    }
  },
  "code_to_runtime_trace": { "...": "present" },
  "deployment_lanes": { "...": "present" },
  "api_surface": [ "... 15 endpoint rows ..." ]
}
```

Notice how Eshu labels partial coverage honestly: in the demo org, no Jira or
PagerDuty records reference `api-svc` by name, so the support section is empty
while the code-to-runtime trace and deployment lanes are populated, and the
truth envelope marks the answer `partial`.

## Q2: Which container image does the `supply-chain-demo` Kubernetes workload run, and how was it linked?

**Playbook:** `demo_deployment_to_cloud_resource`

```bash
eshu playbooks resolve demo_deployment_to_cloud_resource \
  --input cluster_id=supply-chain-demo
```

This resolves to `list_kubernetes_correlations {cluster_id: "supply-chain-demo", limit: 50}`
(`GET /api/v0/kubernetes/correlations?cluster_id=supply-chain-demo&limit=50`).
Run the resolved HTTP call directly (or ask your MCP client to call
`list_kubernetes_correlations`):

```bash
curl -sf -H "Authorization: Bearer $DEMO_TOKEN" \
  "http://127.0.0.1:18080/api/v0/kubernetes/correlations?cluster_id=supply-chain-demo&limit=50"
```

Trimmed example response:

```json
{
  "count": 2,
  "limit": 50,
  "truncated": false,
  "correlations": [
    {
      "cluster_id": "supply-chain-demo",
      "workload_name": "supply-chain-demo",
      "image_ref": "ghcr.io/eshu-hq/supply-chain-demo@sha256:abcdef...ab",
      "source_digest": "sha256:abcdef...ab",
      "join_mode": "digest",
      "outcome": "exact"
    }
  ]
}
```

The join is digest-based (`join_mode: "digest"`): the running workload's
`image_ref` digest matches the deployment-source digest, so `outcome` is `exact`.

## Q3: Which service does incident `PSCD1` point to, and what evidence ties them together?

**Playbook:** `incident_context_evidence_path`

```bash
eshu playbooks resolve incident_context_evidence_path --input incident_id=PSCD1
```

This resolves to `get_incident_context {incident_id: "PSCD1", limit: 10}`
(`GET /api/v0/incidents/PSCD1/context`) followed by a `get_service_story`
drilldown for the impacted workload. Run the resolved HTTP call directly (or
ask your MCP client to call `get_incident_context`):

```bash
curl -sf -H "Authorization: Bearer $DEMO_TOKEN" \
  "http://127.0.0.1:18080/api/v0/incidents/PSCD1/context"
```

Trimmed example response:

```json
{
  "query": { "provider": "pagerduty", "provider_incident_id": "PSCD1", "service_id": "SVCSCD1" },
  "incident": {
    "provider_incident_id": "PSCD1",
    "title": "Supply-chain-demo synthetic incident",
    "status": "resolved",
    "service": { "id": "SVCSCD1", "summary": "supply-chain-demo" }
  },
  "evidence_path": { "...": "present" }
}
```

The response includes the incident timeline, related changes, `evidence_path`,
and explicit `ambiguous_evidence` and `missing_evidence` fields so an operator
can verify why Eshu linked the incident to `supply-chain-demo`.

## Q4: Which repository depends on `github.com/acme/lib-common`, and where was it declared?

**Playbook:** `demo_dependency_cross_repo`

```bash
eshu playbooks resolve demo_dependency_cross_repo \
  --input package_id=github.com/acme/lib-common
```

This resolves to `list_package_registry_correlations {package_id: "github.com/acme/lib-common", limit: 50}`
(`GET /api/v0/package-registry/correlations?package_id=github.com/acme/lib-common&limit=50`).
Run the resolved HTTP call directly (or ask your MCP client to call
`list_package_registry_correlations`):

```bash
curl -sf -H "Authorization: Bearer $DEMO_TOKEN" \
  "http://127.0.0.1:18080/api/v0/package-registry/correlations?package_id=github.com/acme/lib-common&limit=50"
```

Trimmed example response:

```json
{
  "collector_readiness": { "readiness_state": "ready_with_results" },
  "count": 2,
  "correlations": [
    {
      "relationship_kind": "consumption",
      "package_id": "github.com/acme/lib-common",
      "repository_name": "orders-api",
      "relative_path": "go.mod",
      "manifest_section": "require",
      "dependency_range": "v1.0.0",
      "outcome": "manifest_declared"
    }
  ]
}
```

The answer identifies `orders-api` as the consumer and cites `go.mod`'s
`require` block alongside the package-registry correlation to the owning
repository.

## Q5: Which workload does Tempo trace coverage map to, and how fresh is that coverage?

**Playbook:** `demo_observability_to_workload`

```bash
eshu playbooks resolve demo_observability_to_workload --input provider=tempo
```

This resolves to `list_observability_coverage_correlations {provider: "tempo", limit: 50}`
(`GET /api/v0/observability/coverage/correlations?provider=tempo&limit=50`).
Run the resolved HTTP call directly (or ask your MCP client to call
`list_observability_coverage_correlations`):

```bash
curl -sf -H "Authorization: Bearer $DEMO_TOKEN" \
  "http://127.0.0.1:18080/api/v0/observability/coverage/correlations?provider=tempo&limit=50"
```

Trimmed example response:

```json
{
  "count": 2,
  "limit": 50,
  "truncated": false,
  "correlations": [
    {
      "provider": "tempo",
      "coverage_signal": "trace_signal",
      "coverage_status": "covered",
      "outcome": "exact",
      "source_kind": "tempo",
      "source_class": "observed"
    }
  ]
}
```

## Continue from here

- Index your own repository with [First Successful Run](first-successful-run.md).
- Connect Claude Code, Cursor, VS Code, or Codex in [Connect MCP](../mcp/index.md).
- Browse more questions in [Starter Prompts](../guides/starter-prompts.md) and
  [Use Cases](../use-cases.md).
