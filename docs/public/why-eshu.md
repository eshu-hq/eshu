<!-- docs-catalog
title: Why Eshu
description: Explains the cross-layer problems Eshu solves, how it differs from existing tools, real-world use cases, what it takes to run, and where its limits are.
type: concept
audience: new-user, practitioner, evaluator
entrypoint: false
landing: false
-->

# Why Eshu

Eshu is a self-hosted context graph. It connects your code, dependencies,
supply chain, infrastructure, deployment config, runtime state, tickets,
incidents, and documentation into one queryable map with the evidence attached.

Ask "what breaks if we change the payments service?" in most organizations and
someone spends an afternoon opening five repositories, three dashboards, a
wiki page, a Helm chart, and a Terraform module. Code search finds a symbol;
Terraform lists a resource; GitOps shows a manifest — none of them links what
depends on what, where a service actually runs, or which deployed images carry
a vulnerable library. Standalone AI assistants only see the open files and
guess the rest. Eshu connects those facts so engineers and assistants ask
directly and get cited, truth-labeled answers — or an explicit gap when
evidence is missing.

![Eshu Console home page in demo mode. A banner reads Prospect demo: demo fixtures only; no real workspace or customer data is being queried. The page shows a plain-English question box, items that need attention such as urgent vulnerabilities and out-of-date documentation, which data sources are connected, and teams with the services they own.](assets/console-home-full.png)

*The Console home page running on built-in demo fixtures (demo mode currently
shows illustrative org-scale hero numbers alongside its 6-repo local fixture
sidebar; no real workspace data is queried).*

## How Eshu differs

| If you already use... | ...you get | Eshu adds |
| --- | --- | --- |
| A service catalog (Backstage) | A hand-maintained list of services and owners | A map built *from* repos, Terraform, and cloud so it stays current; your catalog becomes one more input. |
| Code search (Sourcegraph) | Fast text and symbol search across repos | Links from code to deployments, cloud resources, owners, and incidents. |
| Observability (Datadog) | Live metrics, logs, and traces | "What depends on this?" before you change it (metadata-only reads; does not replace monitoring). |
| An AI assistant (Claude, Copilot, Cursor) | A model guessing from open files | Cited, truth-labeled facts across the organization over MCP. |

## Real-world use cases

Every answer carries a [truth label](glossary.md#truth-label) (`exact`,
`derived`, `partial`, `fallback`, or `unsupported`) plus the files, manifests,
or records behind each link.

### Triage a new vulnerability

**For:** security engineers and service owners. Follow owned evidence from an
advisory (CISA KEV, FIRST EPSS, OSV, NVD) through SBOM subject-digest
attachments, deployed images, workloads, and reachability (`govulncheck` for
Go, opt-in value-flow for Python/TS/JS, bounded JVM preview; see
[Vulnerability scanner confidence](reference/standalone-vulnerability-scanner-boundary.md#confidence-matrix-and-reachability-maturity)).
Standalone [`eshu-cli`](https://github.com/eshu-hq/eshu-cli) (`v0.2.3+`) also
runs `eshu vuln-scan repo` with SARIF v2.1.0 and VEX export.

- Ask: "Which deployed images and workloads are affected by this advisory, and
  is the vulnerable code reachable?"
- Tools: `list_supply_chain_impact_findings`, `explain_supply_chain_impact`,
  `list_advisory_evidence`.

### Check a change before you merge

**For:** developers and reviewers. Measure direct and transitive blast radius
across repos, files, workloads, and cloud resources before merging.

```bash
eshu change impact --repo-id git-repository:payments --base origin/main --head HEAD
eshu map --from payments-api --type service --env prod
```

- Tools: `analyze_pre_change_impact`, `investigate_change_surface`.

### Respond to a 3 AM incident

**For:** on-call engineers and SREs. When a database starts refusing
connections, ask which workloads use it, what Terraform owns it, and which
repository to open first (`eshu trace service payments-api --env prod`).

- Tools: `investigate_resource`, `trace_deployment_chain`.

### Onboard a new engineer

**For:** new hires and engineers moving teams. Ask for a service story: what it
does, where it runs, what it depends on, who owns it, and whether its docs
still match the code.

- Tools: `get_service_story`, `investigate_service`,
  `build_evidence_citation_packet`.

### Audit secrets, IAM, and image provenance

**For:** security and compliance teams. Find hardcoded secrets, trace which
secrets and IAM roles a workload can reach, verify SBOM attestations by image
digest, and reconcile provider security alerts against indexed evidence.

- Tools: `investigate_hardcoded_secrets`,
  `list_secrets_iam_secret_access_paths`,
  `list_secrets_iam_identity_trust_chains`,
  `list_sbom_attestation_attachments`, `list_security_alert_reconciliations`.

### Compare environments, reclaim IaC, and map dependencies

**For:** platform engineers and architects. Diff staging vs. production for a
workload, find unmanaged cloud resources, draft read-only Terraform import or
cloud re-platforming plans, and trace dependencies across 13 ecosystems.

- Tools: `compare_environments`, `find_unmanaged_resources`,
  `propose_terraform_import_plan`, `compose_replatforming_plan`,
  `list_package_registry_dependencies`.

## What Eshu reads and how it runs

- **Code & docs:** 20 programming languages
  ([support matrix](languages/support-maturity.md)), Terraform/Terragrunt,
  Kubernetes, Helm, Kustomize, CloudFormation, Argo CD, Flux, Crossplane,
  Docker Compose, plus Markdown/Confluence verified via `eshu docs verify`.
- **Supply chain & security:** 13 package ecosystems, 7 container registries
  (ECR, GHCR, Docker Hub, Harbor, GAR, ACR, JFrog), CycloneDX/SPDX SBOMs,
  in-toto/SLSA attestations, advisories, Dependabot alerts, offline EOL checks,
  and code-to-cloud exposure paths.
- **Cloud & ops (opt-in, off by default):** AWS (plus opt-in GCP, Azure, Vault
  metadata, live Kubernetes, Terraform state), CI/CD runs, PagerDuty, Jira,
  Backstage/OpsLevel/Cortex catalogs, and metadata-only Grafana/Prometheus/
  Mimir/Loki/Tempo.
- **Interfaces:** One `eshu-api` surface over PostgreSQL (authoritative facts,
  queues, content, status) and Neo4j (the canonical validated graph backend),
  consumed by the Console (built-in OIDC/SAML/GitHub SSO, TOTP MFA, RBAC, audit
  logs), standalone `eshu-cli`, HTTP API, and `eshu-mcp` (221 verified core
  read-only tools; `eshu-mcp:0.3.0`, used across Helm, Compose, and
  `eshu/Dockerfile`, serves 228 tools — 224 under `production` — over
  Streamable HTTP `POST /mcp` and legacy HTTP+SSE with a 3-tool router). See
  [Architecture](architecture.md).

## For engineering leaders: operations, privacy, and maturity

- **What it takes to run:** A platform or DevOps engineer can evaluate on a
  laptop with Docker Compose or deploy for a team with Kubernetes/Helm via
  [eshu-deploy](https://github.com/eshu-hq/eshu-deploy). Day 1 needs Git
  repositories only; external collectors stay off until enabled with read-only
  credentials. See [Sizing](operate/health-checks.md#default-footprint-and-sizing).
- **Privacy & open source:** Self-hosted on your infrastructure, zero vendor
  telemetry, read-only collectors (Vault reads metadata only; Terraform state
  redacts secrets), MIT-licensed open source.
- **Honest maturity limits:** Eshu is pre-release `0.x` software (Helm chart
  `0.5.1`; pin versions and start with an evaluation). Neo4j is the only
  supported deployed graph backend (embedded local NornicDB is not currently
  validated).
  Check [Collector and reducer readiness](reference/collector-reducer-readiness.md)
  for per-collector maturity; missing sources produce explicit `partial`,
  `fallback`, or `unsupported` labels.
- **How Eshu is built:** Code is authored by AI coding agents under a human
  maintainer who owns architecture, data model, and release decisions, backed
  by golden-corpus replay, cross-provider review, and machine-enforced CI
  gates. See [The Ifá conformance platform](concepts/ifa-conformance-platform.md).

## Next steps

- [Start here](start-here.md) — choose your setup path
- [First successful run](getting-started/first-successful-run.md) — index one
  repository and ask one question
- [Connect MCP & starter prompts](mcp/index.md) — wire up Claude, Codex,
  Cursor, VS Code, or Antigravity
- [Use Eshu](use/index.md) — task-focused guides
- [Glossary](glossary.md) — plain-English definitions
