# Ingestion, Queue, and Projection Legacy Variables

Legacy Go environment variables read by the ingester, projector, and reducer pending registration in `go/internal/envregistry/`. See [Environment Variables](environment-variables.md) and [Environment Registry](env-registry.md) for the primary configuration surface.

| Variable | Default | Service | Notes |
| --- | --- | --- | --- |
| `ESHU_GITHUB_APP_INSTALLATION_ID`, `GITHUB_APP_INSTALLATION_ID` | unset | collector | GitHub App installation ID. |
| `ESHU_GITHUB_ORG` | unset | GitHub selector | GitHub organization to discover. |
| `ESHU_REPO_LIMIT` | `4000` | GitHub, GitLab selector | Maximum repos discovered in one cycle. |
| `ESHU_REPO_SHARD_COUNT` | `1` | collector selector | Deterministic repository shard count. Values greater than `1` filter discovered repository IDs before filesystem or Git sync. |
| `ESHU_REPO_SHARD_INDEX` | `0` | collector selector | Zero-based shard index; must be less than `ESHU_REPO_SHARD_COUNT`. Helm sets shard count from `ingester.replicas` and shard index from the StatefulSet pod ordinal when horizontal ingesters are enabled. |
| `ESHU_CLONE_DEPTH` | `1` | collector | Git clone depth. |
| `ESHU_GIT_AUTH_METHOD` | `githubApp` | collector | Git auth mode: `githubApp`, `token`, `ssh`, or `none`. `githubApp` authenticates only to github.com. `gitlabGroup` mode requires `token`. |
| `ESHU_SSH_PRIVATE_KEY_PATH` | unset | collector | SSH key path for SSH clone auth. |
| `ESHU_SSH_KNOWN_HOSTS_PATH` | unset | collector | Known-hosts path for SSH clone verification. |
| `ESHU_INCLUDE_ARCHIVED_REPOS` | `false` | GitHub selector | Include archived repos. |
| `ESHU_FILESYSTEM_ROOT` | unset | filesystem selector | Root path for filesystem source mode. |
| `ESHU_FILESYSTEM_DIRECT` | `false` | filesystem selector | Treat filesystem root as direct source rather than cloned cache flow. |
| `ESHU_STREAM_BUFFER` | `0` | collector | Generation stream buffer; `0` derives from worker count. |
| `ESHU_BOOTSTRAP_COMMIT_LANES` | `4` | bootstrap-index | Concurrent commit lanes for the bootstrap collector drain. The effective count is clamped to the measured 4-lane plateau from the lane shim (not CPU count) AND to `ESHU_POSTGRES_MAX_OPEN_CONNS` headroom after reserving `max(3, projection_workers + 2)` connections (the concurrent projector, maintenance, and the one pinned for the whole run by the secret-lines bulk-load lock,) — every lane holds an open transaction. Invalid or non-positive values fall back to the default; the startup log reports the effective `commit_lanes`. |
| `ESHU_LARGE_REPO_FILE_THRESHOLD` | `1000` | collector | File-count threshold for large-repo semaphore. |
| `ESHU_LARGE_REPO_MAX_CONCURRENT` | `2` | collector | Concurrent large repo snapshots. |
| `ESHU_DISCOVERY_PRESERVED_PATH_GLOBS` | unset | bootstrap-index, collector-git, ingester | Preserved globs that override broader ignored ancestors. |
| `ESHU_BOOTSTRAP_IS_DEPENDENCY` | `false` | collector | Marks bootstrap source as dependency package. |
| `ESHU_BOOTSTRAP_PACKAGE_NAME` | unset | collector | Dependency package name. In dependency mode it becomes the repository name and the workload name, and it keys the reducer follow-ups for every repository in the run. Do not end it with `:`. |
| `ESHU_BOOTSTRAP_PACKAGE_LANGUAGE` | unset | collector | Dependency package language. |
| `ESHU_WEBHOOK_TRIGGER_HANDOFF_OWNER` | `ingester` | ingester webhook-trigger selector | Lease owner recorded when claiming queued Git webhook refresh triggers. |
| `ESHU_WEBHOOK_TRIGGER_CLAIM_LIMIT` | `100` | ingester webhook-trigger selector | Maximum webhook refresh triggers claimed in one selector pass. |
| `ESHU_LARGE_GEN_THRESHOLD` | `10000` facts | ingester projector | Fact-count threshold for large-generation semaphore. |
| `ESHU_LARGE_GEN_MAX_CONCURRENT` | default `2`; local-authoritative `4` | ingester projector | Concurrent large source-local generations. |
| `ESHU_PROJECTOR_RETRY_ONCE_SCOPE_GENERATION` | unset | projector runtime | Test/fault-injection retry hook for one scope generation. |
| `ESHU_PROJECTION_WORKERS` | `min(NumCPU, 8)` | bootstrap-index | Bootstrap projection worker count. |
| `ESHU_DEFERRED_BACKFILL_CONCURRENCY` | `min(NumCPU, 8)`, hard cap `8` | bootstrap-index / reducer partition-scoped passes | Concurrent per-repository batch transactions in the deferred relationship-evidence backfill. Each batch holds one pooled connection for its transaction and never nests a second, so a value above the connection pool throttles on `Begin` rather than deadlocking. `bootstrap-index` requires at least two pool connections because its bulk-load lock pins one for the run; live ingesters no longer run deferred maintenance. The default uses the existing cap on roomy hosts to shorten the backfill long pole. |
| `ESHU_REDUCER_EXPECTED_SOURCE_LOCAL_PROJECTORS` | unset; local owner sets discovered repo count | reducer | Gates NornicDB/local-authoritative semantic entity claims until source-local projectors drain. |
| `ESHU_DRIFT_PRIOR_CONFIG_DEPTH` | `10` | reducer drift loader | Prior repo-snapshot generations walked for Terraform resources removed from config. |
| `ESHU_CODE_CALL_PROJECTION_POLL_INTERVAL` | `500ms` | reducer code-call sidecar | Idle poll interval for code-call projection. |
| `ESHU_CODE_CALL_PROJECTION_LEASE_TTL` | `60s` | reducer code-call sidecar | Lease TTL for code-call projection work. |
| `ESHU_CODE_CALL_PROJECTION_BATCH_LIMIT` | `100` | reducer code-call sidecar | Claim batch size for code-call work. |
| `ESHU_REPO_DEPENDENCY_PROJECTION_POLL_INTERVAL` | `500ms` | reducer repo-dependency sidecar | Idle poll interval. |
| `ESHU_REPO_DEPENDENCY_PROJECTION_BATCH_LIMIT` | `100` | reducer repo-dependency sidecar | Claim batch size. |
| `ESHU_GRAPH_PROJECTION_REPAIR_POLL_INTERVAL` | `1s` | reducer repairer | Poll interval for graph projection phase repair. |
| `ESHU_GRAPH_PROJECTION_REPAIR_BATCH_LIMIT` | `100` | reducer repairer | Repair rows per batch. |
| `ESHU_GRAPH_PROJECTION_REPAIR_RETRY_DELAY` | `1m` | reducer repairer | Delay before retrying repair. |
| `ESHU_NORNICDB_PHASE_GROUP_STATEMENTS` | `500` | graph writer | Broad grouped statement cap for phases without a narrower cap. |
| `ESHU_NORNICDB_FILE_PHASE_GROUP_STATEMENTS` | `5` | graph writer | Grouped statement cap for `phase=files`. |
| `ESHU_NORNICDB_FILE_BATCH_SIZE` | `100` | graph writer | Rows per file-upsert statement. |
| `ESHU_NORNICDB_STRUCTURAL_EDGE_PHASE_GROUP_STATEMENTS` | `5` | graph writer | Grouped statement cap for `phase=structural_edges`; bounds the transaction that carried ~73,500 rows before issue. |
| `ESHU_NORNICDB_ENTITY_PHASE_GROUP_STATEMENTS` | `25` | graph writer | Grouped statement cap for canonical entity phases. |
| `ESHU_NORNICDB_ENTITY_BATCH_SIZE` | `100` | graph writer | Default rows per canonical entity statement. |
| `ESHU_NORNICDB_ENTITY_LABEL_BATCH_SIZES` | `Function=15,K8sResource=1,Struct=50,Variable=100` | graph writer | Label-specific canonical entity row caps. |
| `ESHU_NORNICDB_ENTITY_LABEL_PHASE_GROUP_STATEMENTS` | `Function=5,K8sResource=1,Struct=15,Variable=5` | graph writer | Label-specific grouped statement caps. |
| `ESHU_NORNICDB_ENTITY_PHASE_CONCURRENCY` | `NumCPU` clamped to `16` | bootstrap-index / ingester / projector graph writer | Worker count for parallel canonical entity-phase chunk dispatch. |
| `ESHU_NORNICDB_SEMANTIC_ENTITY_LABEL_BATCH_SIZES` | `Annotation=5,Function=10,ImplBlock=10,Module=10,TypeAlias=5,TypeAnnotation=50,Variable=10` | reducer semantic writer | Label-specific semantic entity row caps. |
| `ESHU_CODE_CALL_EDGE_BATCH_SIZE` | `1000` | reducer code-call edge writer | Rows per code-call edge write statement. |
| `ESHU_CODE_CALL_EDGE_GROUP_BATCH_SIZE` | `1` | reducer code-call edge writer | Statements per grouped code-call edge execution. |
| `ESHU_INHERITANCE_EDGE_GROUP_BATCH_SIZE` | `1` | reducer shared edge writer | Grouped statements for inheritance edges. |
| `ESHU_SQL_RELATIONSHIP_EDGE_GROUP_BATCH_SIZE` | `1` | reducer shared edge writer | Statements per grouped SQL relationship write on Neo4j. NornicDB uses one-statement auto-commit because its managed transaction can acknowledge without persisting this MERGE shape. |
| `ESHU_NORNICDB_CANONICAL_GROUPED_WRITES` | `false` | graph writer | Conformance switch. On NornicDB, honored as per-dependency-phase commits, not a single grouped transaction (whole-materialization atomic is unsupported and would drop nested files,). |
| `ESHU_NORNICDB_BATCHED_ENTITY_CONTAINMENT` | unset / `true` | graph writer | Cross-file batched entity containment for NornicDB canonical entity writes. |
| `ESHU_NORNICDB_INSTALL_TIMEOUT` | `30s` | `eshu install nornicdb` | Download timeout for installer sources. |
