<!-- docs-catalog
title: Operate Eshu
description: Routes operators to support triage, health, freshness, telemetry, governance, and maintenance runbooks.
type: operate
audience: operator
entrypoint: false
landing: true
-->

# Operate Eshu

Use this section when Eshu is already deployed and you need to support users,
investigate a stale answer, tune performance, or run a safe maintenance
procedure.

For initial installation, service ownership, and scaling topologies, see
[Deploy Eshu](../deployment/index.md) and the
[Flow Atlas](../concepts/flows/index.md).

Eshu separates API reads, MCP transport, ingestion, reduction, Postgres state,
and graph storage. A healthy API only proves the read surface is up — it does
not prove that ingestion finished or that the resolution engine drained queued
work.

## Support and triage

| Symptom or need | Start here |
| --- | --- |
| Start from a symptom (stale answers, slow indexing, auth errors, failing queries) | [Troubleshooting](troubleshooting.md) |
| First-response checklist for an overnight alert | [3 AM Operator Runbook](3am-operator-runbook.md) |
| Resolution engine queue depth or oldest age keeps growing | [Correlation Admission and Stuck Queue Runbook](correlation-admission-decisions.md) |
| A vulnerability scope keeps its old generation after repeated guard refusals | [Go Reachability and Vulnerability Feed Operations](go-reachability-operator-plan.md) |

## Health, freshness, and tuning

| Need | Start here |
| --- | --- |
| Check process health, readiness, index completeness, and telemetry signals | [Health Checks and Telemetry](health-checks.md) |
| Track freshness convergence across scopes | [Freshness and Convergence](freshness-convergence.md) |
| Tune slow indexing, stale answers, graph timeouts, sizing, or memory pressure | [Tuning Playbook](health-checks.md#default-footprint-and-sizing) |
| Size components, plan backups, and review 0.x HA caveats | [Sizing and HA Limitations](sizing-and-ha.md) |
| Tune Postgres pools, queues, hot tables, or search-index write pressure | [Postgres Operations](../reference/postgres-operations.md) |
| Alert thresholds, onboarding, and shared deployment runbooks | [Hosted Operations Runbook](hosted-operations-runbook.md) |

## Access, governance, and extensions

| Need | Start here |
| --- | --- |
| Review data residency, read-only collectors, and CISO security posture | [Security and Data Boundary](security-and-data-boundary.md) |
| Review built-in roles, data classes, token tiers, and SSO/MFA boundaries | [RBAC and Permission Model](rbac-and-permissions.md) |
| Inspect the Postgres audit table schema, JSON logs, and SIEM export options | [Audit Log Schema and SIEM Export](audit-log-schema.md) |
| Plan firewall rules, collector egress hosts, NetworkPolicy, or air-gap installs | [Outbound Endpoints and Egress Allowlist](egress-allowlist.md) |
| Review system trust zones, mitigations, and residual risks (CNCF TAG Security format) | [Threat Model](threat-model.md) |
| Check hosted governance posture before onboarding a team | [Hosted Governance Posture](hosted-governance.md) |
| Configure MCP client auth and OAuth 2.1 discovery | [MCP Client Authentication](mcp-client-auth.md) |
| Manage identity, tokens, sessions, roles, grants, and revocation | [User Management Runbook](first-run-setup-and-sso.md#current-boundary-and-public-safe-rules) |
| Run first-run setup, brand SSO login, review hosted security posture, or SAML advisory | [First-Run Setup, SSO, and Hosted Security](first-run-setup-and-sso.md) |
| Decide whether a community extension may run in hosted Eshu | [Hosted Extension Policy](../extend/index.md#hosted-extension-operator-policy) |

## Maintenance, validation, and cutovers

| Need | Start here |
| --- | --- |
| Move from remote Compose proof to hosted Kubernetes operations | [Hosted Operations Runbook](hosted-operations-runbook.md) |
| Plan schema migrations, pre-upgrade backups, rolling vs. non-rolling upgrades, and rollbacks | [Upgrades, Migrations, and Rollback](upgrades-and-rollback.md) |
| Rebuild the canonical graph from Postgres facts | [Rebuild the Graph From Facts](graph-rebuild-from-facts.md) |
| Prove a local change or validate a hosted deployment | [Local Testing](../reference/local-testing.md) |
| Prepare Kubernetes rollout checks or roll back a chart | [Kubernetes Production Checklist](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/production-checklist.md) and [Upgrade and Rollback](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/upgrades-rollbacks.md) |

## Steady-state path

```text
ingester -> Postgres facts/queues -> resolution engine -> Neo4j graph + Postgres read models -> API / MCP reads
```

Bootstrap indexing is a one-shot seed or recovery helper. It is not the normal
freshness mechanism for a running service.
