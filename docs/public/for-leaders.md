<!-- docs-catalog
title: Eshu for engineering leaders
description: A five-minute, no-install tour of what Eshu does, how it differs from tools you already run, what it takes to operate, and where its limits are.
type: concept
audience: evaluator, new-user
entrypoint: false
landing: false
-->

# Eshu for engineering leaders

This page is for engineering leaders, product managers, and anyone evaluating
Eshu without installing it. It takes about five minutes. Unfamiliar words are
defined in the [Glossary](glossary.md).

## The problem

Ask "what breaks if we change the payments service?" in most organizations and
someone spends an afternoon opening five repositories, three dashboards, a
wiki page, a Helm chart, and a Terraform module. The answer lives in people's
heads, so it walks out the door when they do. AI coding assistants don't fix
this. They see the files that happen to be open and guess the rest.

## What Eshu does

Eshu is a self-hosted context graph. It reads your code, infrastructure,
dependencies, documentation, tickets, and incidents, and links them into one
map you can query. Engineers ask in a web Console, a command line, or an HTTP
API. AI assistants ask over MCP (Model Context Protocol, the standard way AI
tools call outside tools).

Every answer comes with its evidence (the file, manifest, or record behind each
link) and a truth label that says how sure Eshu is. When evidence is missing,
Eshu says so instead of guessing.

![Eshu Console home page in demo mode. A banner reads Prospect demo: demo fixtures only; no real workspace or customer data is being queried. The page shows a plain-English question box, items that need attention such as urgent vulnerabilities and out-of-date documentation, which data sources are connected, and teams with the services they own.](assets/console-home-full.png)

*The Console home page running on built-in demo fixtures. No real workspace data.*

*Demo mode currently shows illustrative org-scale hero numbers (128 repos / 64 services) alongside its 6-repo local fixture sidebar; alignment is tracked in [eshu-hq/eshu#13291](https://github.com/eshu-hq/eshu/issues/13291).*

## Three scenes

**An incident at 3 AM.** A database starts refusing connections. The on-call
engineer asks which workloads use that database, what provisions it, and which
repository to open first. Eshu returns the workloads, the Terraform that owns
the database, and the files to inspect, each with the evidence that links them.

**A new vulnerability.** A security advisory lands for a popular library.
Instead of asking every team, security asks which deployed images contain the
package, whether the vulnerable code is actually reachable, and who owns each
affected service. Eshu answers from your registries, SBOMs (software bills of
materials, the ingredient lists of your container images), and source code.

**A new engineer's first week.** Instead of booking time with the team that
owns a service, the new hire asks Eshu to explain it: what it does, where it
runs, what it depends on, which docs describe it, and whether those docs still
match the code.

## How it differs from what you already run

| If you already use... | ...you get | Eshu adds |
| --- | --- | --- |
| A service catalog such as Backstage | A hand-maintained list of services and owners | A map built *from* your repos, Terraform, and cloud, so it doesn't go stale. Your catalog becomes one more input. |
| Code search such as Sourcegraph | Fast text and symbol search across repos | Links from code to the deployment, cloud resource, owner, and incident it touches |
| Observability such as Datadog | Live metrics, logs, and traces | "What depends on this?" before you change it. Eshu reads observability metadata only and doesn't replace your monitoring. |
| An AI assistant such as Claude, Copilot, or Cursor on its own | A model guessing from the files you have open | Cited, labeled facts from across the organization, served to the assistant over MCP |

## What it takes to run

- **Who runs it:** a platform or DevOps engineer. Laptop evaluation uses Docker
  Compose; a shared team service uses Kubernetes with the Helm chart from
  [eshu-deploy](https://github.com/eshu-hq/eshu-deploy).
- **What runs:** a set of Eshu services plus two databases you operate:
  PostgreSQL (the record of everything Eshu observed) and Neo4j (the linked
  graph). See [Sizing](operate/sizing.md) for the default resource requests.
- **What day 1 needs:** Git repositories only. Cloud, registry, ticketing, and
  observability collectors are optional and stay off until you enable them and
  supply read-only credentials.
- **Sign-in:** the Console has built-in single sign-on (OIDC, SAML, or GitHub),
  multi-factor authentication, role-based access, and audit logs.

## Privacy and data handling

- Eshu is self-hosted. Your code and metadata stay on infrastructure you
  control.
- Eshu sends no vendor telemetry. Metrics and traces go only to the
  observability targets you configure.
- Collectors are read-only. The Vault collector reads posture metadata, never
  secret values, and Terraform state is read with secrets redacted.
- Eshu is MIT-licensed open source, so your team can audit every line.

## Maturity and limits

Eshu is pre-release software. Plan an evaluation, not a big-bang rollout.

- Helm charts are published as `0.0.x` pre-releases; operators pin versions.
- Neo4j is the only supported graph database for deployments.
- Some collector families are still maturing; the
  [readiness page](reference/collector-reducer-readiness.md) says which are
  ready.
- Answers are only as complete as the sources you connect. Eshu labels gaps
  rather than hiding them, so expect `partial`, `fallback`, or `unsupported`
  labels where data is missing.
- Remaining deferred CLI commands (`eshu docs verify` in
  [#13311](https://github.com/eshu-hq/eshu/issues/13311), 10 non-Day-1 commands
  in [#13312](https://github.com/eshu-hq/eshu/issues/13312), and local-runtime
  autostart for `eshu vuln-scan repo` in
  [#13313](https://github.com/eshu-hq/eshu/issues/13313)) are tracked in the
  open.

## How Eshu is built

Eshu's code is written by AI coding agents. A human maintainer owns the
architecture, the data model, and every release decision. Machine-enforced
checks back that up: parsers and correlations are tested against fixed sample
repositories with known-correct answers, changes are reviewed by a model from a
different provider than the one that wrote them, and CI checks are fixed rather
than skipped. See [How Eshu proves itself](concepts/how-eshu-proves-itself.md).

## Next steps

- Hand this to an engineer: [First successful run](getting-started/first-successful-run.md).
- Read the longer case: [Why Eshu](why-eshu.md) and [Use cases](use-cases.md).
- Look up a word: [Glossary](glossary.md).
