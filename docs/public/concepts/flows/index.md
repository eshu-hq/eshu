<!-- docs-catalog
title: Eshu Flow Atlas
description: Single home for Eshu's system, collector, read-path, and deployment topology diagrams, paired with pipeline and correlation flows.
type: concept
audience: practitioner, operator, contributor
entrypoint: true
landing: false
-->

# Eshu Flow Atlas

This atlas holds Eshu's system, intake, read-path, and deployment topology
diagrams alongside plain-English walks, waiting lines, and proof signals.
Projector, reducer queues, cross-source correlations, and supply-chain impact
live on the companion page,
[Pipeline and Correlations](pipeline.md).

```mermaid
flowchart LR
  Sources["Sources\nrepos, clouds, CI, webhooks"] --> Collect["Collect\npick up + commit facts"]
  Collect --> Project["Project\nsource-local graph + phases"]
  Project --> Reduce["Reduce\ncross-source truth + repair"]
  Reduce --> Graph["Graph + read models\nNeo4j + Postgres"]
  Graph --> Read["Read\nAPI, MCP, CLI"]
```

| Flow | Location | What it shows |
| --- | --- | --- |
| Repo collector | [Repo collector](#repo-collector) | Git sync, parse, immutable facts, and projector handoff. |
| Cloud collectors | [Cloud collectors](#cloud-collectors) | AWS, GCP, Kubernetes, Terraform state, and CI runs. |
| Read path | [Read path](#read-path) | How API, MCP, and CLI answer questions with zero waiting lines. |
| Deployment topology | [Deployment topology](#deployment-topology) | Local vs shared Kubernetes services, stores, and boundaries. |
| Projector | [Projector](pipeline.md#projector) | Source-local graph projection, phase publication, and intents. |
| Reducer queues | [Reducer queues](pipeline.md#reducer-queues) | Every waiting line: claim, lease, retry, dead letter, and reopen. |
| Cross-source correlations | [Cross-source correlations](pipeline.md#cross-source-correlations) | How collectors feed correlation groups and re-open downstream runs. |
| Supply-chain impact | [Supply-chain impact](pipeline.md#supply-chain-impact) | Deepest reducer path from advisory to running workload. |

Package-level code internals stay in their owning package README or companion
file (for example `go/internal/reducer/queue-and-runners.md`).

## Repo collector

The repo collector watches GitHub, GitLab, or plain Git repositories and turns
each chosen repository state into committed facts without writing graph truth.

```mermaid
flowchart TB
  Sched["Scheduled sync gate\nESHU_REPO_SCHEDULED_SYNC_ENABLED"] --> Sel["Priority selection\nwebhook-first, sweep second"]
  Sel --> Trig["Webhook-trigger lease\n15m handoff window"]
  Sel --> Sweep["Scheduled sweep + git sync\nfetch + checkout, baseline SHAs"]
  Sweep --> Disc["Discovery\nwalk files, assign scopes"]
  Disc --> Stream["Snapshot stream\n8 workers, channel buffer"]
  Stream -->|large repo| Sem["Large-repo semaphore\nmax 2 giants at once"]
  Sem --> Snap["Git satellite snapshot + parse\nbyte-balanced partitions"]
  Snap --> Emit["Fact emission\n500-row buffer to Postgres"]
  Emit --> Commit["Commit generation\nfacts durable"]
  Commit --> Proj["Enqueue projector work\nprojector claims next"]
```

- **Walk**: Startup gate toggles scheduled sweeps (otherwise only webhooks
  drive sync). Webhook-pushed repos run ahead of sweeps under a 15-minute
  handoff lease. Git sync fetches at depth 1 using a durable baseline SHA and
  delta fences. Discovery assigns scopes; 8 snapshot workers feed a bounded
  channel buffer while a semaphore caps repos over 1,000 files at 2 concurrent
  slots. Tree-sitter parses byte-balanced partitions (with prescan dedup),
  streams facts in 500-row batches to Postgres, commits the generation, and
  enqueues one projector-work row in the same transaction.
- **Where it waits**: Webhook handoff lease (15m), snapshot channel buffer,
  large-repo semaphore, and projector queue. Satellite sources use a separate
  durable claim queue with pacing and source-backpressure deferrals.
- **Proof signals**: Logs (`collector discovery completed`,
  `collector stream started`, `collector snapshot completed`,
  `collector commit succeeded`); metrics (`ReposSnapshotted`, `FactsEmitted`,
  `FactsCommitted`, `RepoSnapshotDuration`, `FactEmitDuration`). Code:
  `go/internal/collector/githost/`, `go/internal/collector/gitsatellite/`,
  `go/internal/collector/service.go`. Config:
  [Ingestion and Queue Environment Variables](../../reference/environment-variables.md#subsystem-contracts).

## Cloud collectors

Non-Git collectors cross one shared claim plane (`ClaimedService`: claim,
lease, heartbeat, pacing, and backpressure deferrals that slow grants instead
of dropping work). Kubernetes-live is the exception: it snapshots on poll with
no claim line.

```mermaid
flowchart TB
  Plane["Shared claim plane\nClaimedService: claim, lease, heartbeat"]
  Plane --> Pace["Pacing + backpressure deferrals\nslow down, never drop"]
  Pace --> AWS["AWS\nper-account slots, paged scans"]
  Pace --> GCP["GCP\nasset pages, generation fence"]
  Pace --> TF["Terraform state\nfiles or S3, git-gated discovery"]
  Pace --> CI["CI runs\nwatermarked API polling"]
  K8s["Kubernetes-live\npoll snapshot, no claim line"]
  AWS --> Facts["Committed facts"]
  GCP --> Facts
  TF --> Facts
  CI --> Facts
  K8s --> Facts
  Facts --> Proj["Projector queue"]
```

- **Per-collector path**: **AWS** claims one `(account, region, service)` unit,
  assumes role, scans metadata-only paginated APIs under per-account slots and
  checkpoints. **GCP** pages Cloud Asset Inventory behind a stale-generation
  fence. **Kubernetes-live** polls core resources read-only (names only, never
  secret values; partial lists emit warnings). **Terraform state** reads exact
  local or S3 snapshots (conditional GET skips unchanged state), waits on git
  evidence (`waiting_on_git_generation`), and refuses symlinks/oversized files.
  **CI runs** poll newest-first within page caps, advancing durable watermarks
  only on generation commit.
- **Where it waits**: Claim lease TTL/heartbeats, pacing/backpressure
  deferrals, AWS account slots/STS leases/checkpoints, GCP page resume/fences,
  Terraform git-generation waits, CI rate limits and watermark gaps.
- **Proof signals**: `eshu_dp_aws_api_calls_total`, AWS resources/relationships
  emitted and throttles; GCP facts/page resumes/freshness lag;
  `kubernetes live snapshot completed`; Terraform snapshots observed,
  conditional-GET hits, parse duration; CI requests, facts, and rate-limit
  warnings. Code: `go/internal/collector/` (`gcpcloud/`, `kuberneteslive/`,
  `terraformstate/`, `cicdrun/`, `claimed_service*.go`; AWS scanners live in
  `eshu-hq/eshu-collector-aws-cloud`).

## Read path

Reads cross zero queues. CLI calls the HTTP API; MCP dispatches to the same
query handlers over HTTP (`eshu-mcp` → `eshu-api`) or in-process.

```mermaid
flowchart TB
  CLI["CLI\nHTTP client, envelope accept"] --> API["HTTP API\nmounted routes"]
  MCP["MCP tools\nHTTP or in-process dispatch"] --> API
  API --> Auth["Read admission\nallow-listed reads only"]
  Auth --> Ask["Ask engine\nmax 6 turns, 4 tools each"]
  Ask --> Fan["Bounded read fan-out"]
  Fan --> PG["Postgres reads\nper-call limits"]
  Fan --> G["Graph reads\nparameterized LIMIT"]
  PG --> Truth["Truth envelope\nlevel, basis, freshness"]
  G --> Truth
  Truth --> Ans["Answer\nbounded, cited"]
```

- **Walk & bounds**: Read-only admission ports allow-list permitted reads
  before touching any store. The Ask engine bounds work to 6 turns × 4 tool
  calls. Postgres reads carry per-call row limits and short probe timeouts;
  graph traversals read `limit + 1` rows to detect truncation accurately. Every
  answer carries its truth class (`exact`, `derived`, `partial`, `fallback`,
  `unsupported`), freshness, backend, and omissions within the 30-second
  dispatch timeout and 64 KiB response budget.
- **Where it waits**: Nowhere — backed-up reducers surface as freshness
  warnings on the answer, never as read-path blocking.
- **Proof signals**: MCP tool call, response-byte, over-budget, fallback, and
  paged-response metrics; envelope `limit`, `truncated`, truth class, and
  freshness fields. Code: `go/internal/query/`, `go/internal/mcp/`,
  `go/cmd/eshu/`.

## Deployment topology

Eshu keeps the same facts-first contracts locally and in production while
changing how services and data stores are packaged and scaled.

```mermaid
flowchart TB
  subgraph Clients["Users and Assistants"]
    Browser["Console Browser"]
    CLI["eshu CLI / Automation"]
    Agent["MCP Client (Claude, Codex, Cursor)"]
    Hooks["Git / Cloud Webhooks"]
  end

  subgraph Cluster["Kubernetes Cluster (eshu-deploy Helm chart)"]
    API["API Deployment\nHTTP /api/v0 + /admin"]
    MCP["MCP Server Deployment\nHTTP / MCP"]
    WH["Webhook Listener\nDeployment (optional)"]
    ING["Ingester StatefulSet\nrepo sync, parse, embedded projector\n+ Workspace PVC"]
    COORD["Workflow Coordinator\nDeployment (optional)"]
    COLL["Hosted Collectors &\nScanner Workers (optional)"]
    RED["Resolution Engine\nDeployment (per-lane)"]
    BOOT["Schema Bootstrap Job\nPostgres + Graph DDL"]
  end

  subgraph Stores["External Data Stores"]
    PG[("PostgreSQL\nfacts, queues, status, content")]
    NEO[("Neo4j (Primary)\ncanonical graph")]
  end

  Browser --> API
  CLI --> API
  Agent --> MCP
  Hooks --> WH

  API --> PG
  API --> NEO
  MCP -->|"tool calls over HTTP"| API
  WH --> PG
  ING -->|"facts and work"| PG
  ING -->|"source-local nodes"| NEO
  COORD --> PG
  COLL --> PG
  RED <-->|"claim, ack, read models"| PG
  RED -->|"cross-source edges & repair"| NEO
  BOOT -. "runs DDL before Ready" .-> PG
  BOOT -. "runs constraints before Ready" .-> NEO
```

Key boundaries: webhooks, hosted collectors, and scanner workers commit facts
to Postgres only; the ingester's embedded projector writes source-local nodes
while `eshu-reducer` owns cross-source correlations, shared edges, replay, and
repair; `eshu-mcp-server` calls `eshu-api` over HTTP with no DB connection;
`/readyz` checks the Postgres migration ledger before traffic or draining;
high-traffic clusters can route Postgres reads to a read replica with freshness
fencing ([Postgres Read Routing](../../reference/postgres-operations.md#postgresql-read-routing)).

| Shape | Best for | Stores | Start with |
| --- | --- | --- | --- |
| Demo mode (`eshu demo up`) | Zero-credential evaluation on synthetic data | Compose containers (demo stack) | [First Five Questions & Demo Mode](../../getting-started/first-five-questions.md) |
| Docker Compose (`eshu-deploy`) | Supported local evaluation and Eshu development | Compose containers (Postgres + Neo4j) | [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md) |
| Local binaries (`eshu graph start`) | Unvalidated / deferred embedded backend testing | Embedded NornicDB + embedded Postgres | [Run Locally](../../run-locally/index.md) |
| Shared Kubernetes (`eshu-deploy`) | Team-wide indexing, hosted collectors, SSO/scoped tokens | External Postgres + Neo4j | [Deployment Overview](../../deployment/index.md) |

Related: [Pipeline and Correlations](pipeline.md),
[System Architecture](../../architecture.md),
[Deploy Eshu](../../deployment/index.md),
[Service Workflows](../../architecture.md#service-workflows-and-operator-checkpoints).
