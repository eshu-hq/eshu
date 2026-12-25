<!-- docs-catalog
title: Use Cases
description: Plain-English scenarios Eshu helps with, the questions to ask, what you get back, and the CLI and MCP tools behind each one.
type: concept
audience: new-user, practitioner, evaluator
entrypoint: false
landing: false
-->

# Use Cases

Eshu helps when the answer crosses repositories, dependencies, deployment
config, runtime, and documentation. Each scenario below says who it's for, what
to ask, and what you get back. The last line of each names the MCP tools or CLI
commands behind it, for engineers wiring up automation.

Every answer carries a [truth label](glossary.md#truth-label) and its evidence,
and Eshu reports a gap instead of inventing a link when evidence is missing.

## Triage a new vulnerability

**For:** security engineers and service owners.

A new advisory lands for a popular library. Instead of asking every team,
start from the advisory and follow owned evidence to running workloads. Ask:

- "Which deployed images and workloads are affected by this advisory?"
- "Is the vulnerable code actually reachable, or only present?"
- "What is the priority once KEV, EPSS, OSV, and NVD are reconciled?"

**You get:** the affected images, workloads, and owning repositories, ranked,
with reachability and suppressions applied so a present-but-unreachable
dependency isn't over-reported. Needs the optional supply-chain collectors.

**Tools used:** `list_supply_chain_impact_findings`, `explain_supply_chain_impact`, `list_advisory_evidence`.

## Check a change before you merge

**For:** developers and reviewers.

Ask:

- "What breaks if I change this?"
- "What is the direct and transitive impact?"
- "Which repos, files, workloads, and resources are involved?"

**You get:** the change surface, the blast radius split into direct and
transitive impact, and the evidence for each link, before the change lands.

```bash
eshu change impact --repo-id git-repository:payments --base origin/main --head HEAD
eshu map --from payments-api --type service --env prod
```

**Tools used:** `analyze_pre_change_impact` (from a diff or changed-file list), `investigate_change_surface` (from a known entity or service).

## Respond to an incident

**For:** on-call engineers and SREs.

A database starts refusing connections at 3 AM. Ask:

- "Which workloads use this resource?"
- "What provisions it?"
- "Which repository and files should I inspect first?"
- "How is the affected service deployed?"

**You get:** the consuming workloads, the infrastructure code that owns the
resource, the deployment chain, and where to start reading. When evidence is
missing, Eshu says so instead of inventing a controller, platform, or
environment.

```bash
eshu trace service payments-api --env prod
```

**Tools used:** `investigate_resource` (from a resource), `trace_deployment_chain` (from a service).

## Onboard a new engineer

**For:** new hires and engineers moving teams.

Ask:

- "Explain this service to a new engineer."
- "Show the source, docs, manifests, and deployment evidence behind the summary."

**You get:** a service story: what the service does, where it runs, what it
depends on, who owns it, and which docs describe it, with each part cited.

**Tools used:** `get_service_story` (the normal path), `investigate_service` (coverage first), `build_evidence_citation_packet` (exact proof).

## Audit secrets and access

**For:** security and compliance teams.

Ask:

- "Where are hardcoded secrets in this code?"
- "What secrets can this workload reach, and through which path?"
- "Which identities trust each other or can escalate privilege?"

**You get:** in-code secret findings, plus the access and trust paths behind
each workload's reach, with the evidence for each hop.

**Tools used:** `investigate_hardcoded_secrets`, `list_secrets_iam_secret_access_paths`, `list_secrets_iam_identity_trust_chains`.

## Verify where an image came from

**For:** supply-chain and platform security teams.

Ask:

- "Which SBOM attestations are attached to this image?"
- "Do our provider's security alerts match the indexed evidence?"

**You get:** attestations matched to the image by digest, and a side-by-side of
alert findings and indexed truth.

**Tools used:** `list_sbom_attestation_attachments`, `list_security_alert_reconciliations`.

## Compare environments

**For:** platform engineers and SREs.

Ask:

- "Compare prod and staging for this workload."
- "What resources are shared versus dedicated?"
- "Which config, deployment, or runtime evidence differs?"

**You get:** the differences between the two environments, with the evidence
for each.

**Tools used:** `compare_environments` (MCP or HTTP API; pass the workload and both environment names).

## Bring infrastructure under control, or move it

**For:** platform teams and architects.

Ask:

- "Which cloud resources aren't managed by any infrastructure code?"
- "How would I bring this resource under Terraform?"
- "What would it take to move this workload to another cloud?"

**You get:** unmanaged resources, a proposed Terraform import plan, and a
re-platforming readiness plan.

**Tools used:** `find_unmanaged_resources`, `propose_terraform_import_plan`, `compose_replatforming_plan`.

## Map dependencies

**For:** developers and security teams.

Ask:

- "What does this package depend on across ecosystems?"
- "Which repositories and images pull in this dependency?"

**You get:** the dependency set across the 13 supported package ecosystems.

**Tools used:** `list_package_registry_dependencies`.

## Read Next

- [Why Eshu](why-eshu.md)
- [Starter prompts](guides/starter-prompts.md)
- [Use Eshu](use/index.md)
- [MCP reference](reference/mcp-reference.md)
