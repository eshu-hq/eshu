// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

// ingestionEntries declares the ingestion, queue, projection, storage,
// component-provenance, and NornicDB writer tuning variables migrated from
// the former hand-written environment-*.md legacy tables.
var ingestionEntries = []Entry{
	// postgres
	{Name: "ESHU_CONTENT_ENTITY_BATCH_SIZE", Type: VarInt, Default: "300", Subsystem: "postgres", Description: "Rows per content_entities upsert statement for bootstrap-index, ingester, and projector. Must be between 1 and 4000."},
	{Name: "ESHU_CONTENT_WRITER_BATCH_CONCURRENCY", Type: VarInt, Subsystem: "postgres", Description: "Concurrent Postgres content-write batches; keep within database connection pool headroom."},
	{Name: "ESHU_DEFERRED_BACKFILL_CONCURRENCY", Type: VarInt, Subsystem: "postgres", Description: "Concurrent per-repository batch transactions in the deferred relationship-evidence backfill (default min(NumCPU, 8), hard cap 8). Each batch holds one pooled connection without nesting."},

	// graph
	{Name: "ESHU_NEO4J_PROFILE_GROUP_STATEMENTS", Type: VarBool, Default: "false", Subsystem: "graph", Description: "Logs grouped-write statement attempt timing in ingester and bootstrap-index for Neo4j investigations."},
	{Name: "ESHU_NORNICDB_BATCHED_ENTITY_CONTAINMENT", Type: VarBool, Default: "true", Subsystem: "graph", Description: "Enables cross-file batched entity containment for NornicDB canonical entity writes."},
	{Name: "ESHU_NORNICDB_CANONICAL_GROUPED_WRITES", Type: VarBool, Default: "false", Subsystem: "graph", Description: "Conformance switch for NornicDB grouped writes, honored as per-dependency-phase commits rather than a single whole-materialization transaction."},
	{Name: "ESHU_NORNICDB_ENTITY_BATCH_SIZE", Type: VarInt, Default: "100", Subsystem: "graph", Description: "Default rows per canonical entity upsert statement on NornicDB."},
	{Name: "ESHU_NORNICDB_ENTITY_LABEL_BATCH_SIZES", Type: VarString, Default: "Function=15,K8sResource=1,Struct=50,Variable=100", Subsystem: "graph", Description: "Label-specific canonical entity row caps on NornicDB as Label=size pairs."},
	{Name: "ESHU_NORNICDB_ENTITY_LABEL_PHASE_GROUP_STATEMENTS", Type: VarString, Default: "Function=5,K8sResource=1,Struct=15,Variable=5", Subsystem: "graph", Description: "Label-specific grouped statement caps for canonical entity phases on NornicDB as Label=count pairs."},
	{Name: "ESHU_NORNICDB_ENTITY_PHASE_CONCURRENCY", Type: VarInt, Subsystem: "graph", Description: "Worker count for parallel canonical entity-phase chunk dispatch on NornicDB (defaults to NumCPU clamped to 16)."},
	{Name: "ESHU_NORNICDB_ENTITY_PHASE_GROUP_STATEMENTS", Type: VarInt, Default: "25", Subsystem: "graph", Description: "Grouped statement cap for canonical entity phases on NornicDB."},
	{Name: "ESHU_NORNICDB_FILE_BATCH_SIZE", Type: VarInt, Default: "100", Subsystem: "graph", Description: "Rows per file-upsert statement on NornicDB."},
	{Name: "ESHU_NORNICDB_FILE_PHASE_GROUP_STATEMENTS", Type: VarInt, Default: "5", Subsystem: "graph", Description: "Grouped statement cap for phase=files on NornicDB."},
	{Name: "ESHU_NORNICDB_INSTALL_TIMEOUT", Type: VarDuration, Default: "30s", Subsystem: "graph", Description: "Download timeout for eshu install nornicdb sources; must be a positive Go duration."},
	{Name: "ESHU_NORNICDB_PHASE_GROUP_STATEMENTS", Type: VarInt, Default: "500", Subsystem: "graph", Description: "Broad grouped statement cap for NornicDB phases without a narrower cap."},
	{Name: "ESHU_NORNICDB_SEMANTIC_ENTITY_LABEL_BATCH_SIZES", Type: VarString, Default: "Annotation=5,Function=10,ImplBlock=10,Module=10,TypeAlias=5,TypeAnnotation=50,Variable=10", Subsystem: "graph", Description: "Label-specific semantic entity row caps for the reducer NornicDB writer as Label=size pairs."},
	{Name: "ESHU_NORNICDB_STRUCTURAL_EDGE_PHASE_GROUP_STATEMENTS", Type: VarInt, Default: "5", Subsystem: "graph", Description: "Grouped statement cap for phase=structural_edges on NornicDB."},

	// runtime
	{Name: "ESHU_LOCAL_AUTHORITATIVE_DEFER_CONTENT_SEARCH_INDEXES", Type: VarBool, Default: "false", Subsystem: "runtime", Description: "Defers content trigram search indexes during eshu graph start local-authoritative bulk load, restoring them after drain."},
	{Name: "ESHU_WATCH_PATH", Type: VarString, Subsystem: "runtime", Description: "Workspace path passed to supervised local child processes by eshu graph start; do not set manually."},

	// collector
	{Name: "ESHU_BOOTSTRAP_COMMIT_LANES", Type: VarInt, Default: "4", Subsystem: "collector", Description: "Concurrent commit lanes for bootstrap-index collector drain, clamped to the measured 4-lane plateau and to ESHU_POSTGRES_MAX_OPEN_CONNS headroom after reserving concurrent projector, maintenance, and bulk-load lock connections."},
	{Name: "ESHU_BOOTSTRAP_IS_DEPENDENCY", Type: VarBool, Default: "false", Subsystem: "collector", Description: "Marks a bootstrap collector source as a dependency package."},
	{Name: "ESHU_BOOTSTRAP_PACKAGE_LANGUAGE", Type: VarString, Subsystem: "collector", Description: "Dependency package language when ESHU_BOOTSTRAP_IS_DEPENDENCY is true."},
	{Name: "ESHU_BOOTSTRAP_PACKAGE_NAME", Type: VarString, Subsystem: "collector", Description: "Dependency package name when ESHU_BOOTSTRAP_IS_DEPENDENCY is true; becomes repository and workload identity and must not end with a colon."},
	{Name: "ESHU_CLONE_DEPTH", Type: VarInt, Default: "1", Subsystem: "collector", Description: "Git clone history depth for the git collector."},
	{Name: "ESHU_DISCOVERY_PRESERVED_PATH_GLOBS", Type: VarString, Subsystem: "collector", Description: "Comma-separated path globs preserved during repository discovery, overriding broader ignored ancestors."},
	{Name: "ESHU_FILESYSTEM_DIRECT", Type: VarBool, Default: "false", Subsystem: "collector", Description: "Treat ESHU_FILESYSTEM_ROOT as a direct source instead of cloning into the repository cache."},
	{Name: "ESHU_FILESYSTEM_ROOT", Type: VarString, Subsystem: "collector", Description: "Root directory scanned when ESHU_REPO_SOURCE_MODE=filesystem."},
	{Name: "ESHU_GITHUB_APP_INSTALLATION_ID", Type: VarString, Subsystem: "collector", Aliases: []string{"GITHUB_APP_INSTALLATION_ID"}, Description: "GitHub App installation ID for git collector authentication (GITHUB_APP_INSTALLATION_ID takes precedence when both are set)."},
	{Name: "ESHU_GITHUB_ORG", Type: VarString, Subsystem: "collector", Description: "GitHub organization discovered when ESHU_REPO_SOURCE_MODE=githubOrg."},
	{Name: "ESHU_GIT_AUTH_METHOD", Type: VarEnum, Default: "githubApp", Subsystem: "collector", Allowed: []string{"githubApp", "token", "ssh", "none"}, Description: "Git authentication method for the git collector. githubApp authenticates only to github.com; gitlabGroup mode requires token."},
	{Name: "ESHU_INCLUDE_ARCHIVED_REPOS", Type: VarBool, Default: "false", Subsystem: "collector", Description: "Include archived repositories during GitHub organization discovery."},
	{Name: "ESHU_LARGE_REPO_FILE_THRESHOLD", Type: VarInt, Default: "1000", Subsystem: "collector", Description: "File-count threshold above which a repository uses the large-repository concurrency semaphore."},
	{Name: "ESHU_LARGE_REPO_MAX_CONCURRENT", Type: VarInt, Default: "2", Subsystem: "collector", Description: "Maximum large repositories snapshotted concurrently by the git collector."},
	{Name: "ESHU_REPO_LIMIT", Type: VarInt, Default: "4000", Subsystem: "collector", Description: "Maximum repositories discovered in one GitHub or GitLab selection cycle."},
	{Name: "ESHU_REPO_SHARD_COUNT", Type: VarInt, Default: "1", Subsystem: "collector", Description: "Deterministic repository shard count for horizontal ingester replicas; must be a positive integer."},
	{Name: "ESHU_REPO_SHARD_INDEX", Type: VarInt, Default: "0", Subsystem: "collector", Description: "Zero-based repository shard index; must be non-negative and less than ESHU_REPO_SHARD_COUNT."},
	{Name: "ESHU_SSH_KNOWN_HOSTS_PATH", Type: VarString, Subsystem: "collector", Description: "SSH known_hosts path for host-key verification when ESHU_GIT_AUTH_METHOD=ssh."},
	{Name: "ESHU_SSH_PRIVATE_KEY_PATH", Type: VarString, Subsystem: "collector", Description: "SSH private key path when ESHU_GIT_AUTH_METHOD=ssh."},
	{Name: "ESHU_STREAM_BUFFER", Type: VarInt, Default: "0", Subsystem: "collector", Description: "Buffered generation channel size for the git collector; 0 derives from worker count."},
	{Name: "ESHU_WEBHOOK_MAX_BODY_BYTES", Type: VarInt, Default: "1048576", Subsystem: "collector", Description: "Maximum accepted webhook request body size in bytes for eshu-webhook-intake (default 1 MiB); must be positive."},
	{Name: "ESHU_WEBHOOK_TRIGGER_CLAIM_LIMIT", Type: VarInt, Default: "100", Subsystem: "collector", Description: "Maximum queued Git webhook refresh triggers claimed in one selector pass."},
	{Name: "ESHU_WEBHOOK_TRIGGER_HANDOFF_OWNER", Type: VarString, Default: "ingester", Subsystem: "collector", Description: "Lease owner identity recorded when claiming queued Git webhook refresh triggers (defaults to ingester in cmd/ingester and collector-git in cmd/collector-git)."},

	// component
	{Name: "ESHU_COMPONENT_COSIGN_BINARY", Type: VarString, Default: "cosign", Subsystem: "component", Description: "Optional Cosign binary override for strict component trust verification."},
	{Name: "ESHU_COMPONENT_PROVENANCE_CERTIFICATE_IDENTITY", Type: VarString, Subsystem: "component", Description: "Expected Sigstore certificate identity when ESHU_COMPONENT_TRUST_MODE=strict."},
	{Name: "ESHU_COMPONENT_PROVENANCE_OIDC_ISSUER", Type: VarString, Subsystem: "component", Description: "Expected Sigstore OIDC issuer when ESHU_COMPONENT_TRUST_MODE=strict."},
	{Name: "ESHU_COMPONENT_PROVENANCE_PREDICATE_TYPE", Type: VarString, Default: "slsaprovenance1", Subsystem: "component", Description: "Supported Cosign attestation predicate type for strict component trust verification."},

	// projector
	{Name: "ESHU_LARGE_GEN_MAX_CONCURRENT", Type: VarInt, Default: "2", Subsystem: "projector", Description: "Maximum large source-local generations projected concurrently (defaults to 4 under local_authoritative query profile, 2 otherwise)."},
	{Name: "ESHU_LARGE_GEN_THRESHOLD", Type: VarInt, Default: "10000", Subsystem: "projector", Description: "Fact-count threshold above which a generation uses the large-generation projection semaphore."},
	{Name: "ESHU_PROJECTION_WORKERS", Type: VarInt, Subsystem: "projector", Description: "Concurrent projection workers for bootstrap-index (defaults to min(NumCPU, 8))."},
	{Name: "ESHU_PROJECTOR_RETRY_ONCE_SCOPE_GENERATION", Type: VarString, Subsystem: "projector", Description: "Fault-injection hook that forces one retry for the named scope generation in projector or ingester."},

	// reducer
	{Name: "ESHU_CODE_CALL_EDGE_BATCH_SIZE", Type: VarInt, Default: "1000", Subsystem: "reducer", Description: "Rows per code-call edge write statement in the reducer."},
	{Name: "ESHU_CODE_CALL_EDGE_GROUP_BATCH_SIZE", Type: VarInt, Default: "1", Subsystem: "reducer", Description: "Statements per grouped code-call edge execution in the reducer."},
	{Name: "ESHU_CODE_CALL_PROJECTION_BATCH_LIMIT", Type: VarInt, Default: "100", Subsystem: "reducer", Description: "Claim batch size for the reducer code-call projection sidecar."},
	{Name: "ESHU_CODE_CALL_PROJECTION_LEASE_TTL", Type: VarDuration, Default: "60s", Subsystem: "reducer", Description: "Partition lease TTL for the reducer code-call projection sidecar."},
	{Name: "ESHU_CODE_CALL_PROJECTION_POLL_INTERVAL", Type: VarDuration, Default: "500ms", Subsystem: "reducer", Description: "Idle poll interval for the reducer code-call projection sidecar."},
	{Name: "ESHU_DRIFT_PRIOR_CONFIG_DEPTH", Type: VarInt, Default: "10", Subsystem: "reducer", Description: "Prior repository-snapshot generations walked by the reducer drift loader for Terraform resources removed from config."},
	{Name: "ESHU_GRAPH_PROJECTION_REPAIR_BATCH_LIMIT", Type: VarInt, Default: "100", Subsystem: "reducer", Description: "Rows repaired per batch by the reducer graph projection phase repairer."},
	{Name: "ESHU_GRAPH_PROJECTION_REPAIR_POLL_INTERVAL", Type: VarDuration, Default: "1s", Subsystem: "reducer", Description: "Poll interval for the reducer graph projection phase repairer."},
	{Name: "ESHU_GRAPH_PROJECTION_REPAIR_RETRY_DELAY", Type: VarDuration, Default: "1m", Subsystem: "reducer", Description: "Retry delay for failed rows in the reducer graph projection phase repairer."},
	{Name: "ESHU_INHERITANCE_EDGE_GROUP_BATCH_SIZE", Type: VarInt, Default: "1", Subsystem: "reducer", Description: "Statements per grouped inheritance-edge write in the reducer."},
	{Name: "ESHU_REDUCER_EXPECTED_SOURCE_LOCAL_PROJECTORS", Type: VarInt, Subsystem: "reducer", Description: "Expected source-local projector count gating semantic entity claims in local-authoritative runs."},
	{Name: "ESHU_REPO_DEPENDENCY_PROJECTION_BATCH_LIMIT", Type: VarInt, Default: "100", Subsystem: "reducer", Description: "Claim batch size for the reducer repository-dependency projection sidecar."},
	{Name: "ESHU_REPO_DEPENDENCY_PROJECTION_POLL_INTERVAL", Type: VarDuration, Default: "500ms", Subsystem: "reducer", Description: "Idle poll interval for the reducer repository-dependency projection sidecar."},
	{Name: "ESHU_SQL_RELATIONSHIP_EDGE_GROUP_BATCH_SIZE", Type: VarInt, Default: "1", Subsystem: "reducer", Description: "Statements per grouped SQL relationship write on Neo4j (NornicDB uses single-statement auto-commit)."},
}
