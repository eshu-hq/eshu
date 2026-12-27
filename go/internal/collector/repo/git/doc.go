// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package git is Eshu's git repository collector: it selects repositories,
// snapshots their working trees, and streams the facts that snapshot produces.
//
// It implements collector.Source. The root collector package owns the seam
// every collector kind plugs into (Service, Source, Committer, CollectedGeneration
// and the claimed-work machinery); this package owns everything specific to
// collecting from a git repository.
//
// Three families make up the core and move as one unit: repository selection
// (selection_*), working-tree snapshotting (snapshot_*), and the source
// that drives them (source*). They form a measured three-way production
// import cycle, so they cannot be split further without a dependency-inversion
// The leaf emitters that CAN stand alone —
// docs, observability, codeowners, submodule, catalog, tfstate, image,
// deadline, and prescancache —
// are nested subpackages, with everything they share below them in model
// (filesystem manifests are shared via internal/fsmanifest).
//
// Snapshot input shape is this package's contract. Git-backed selection captures
// source-observed branch/ref heads so downstream query routes can expose branch
// selectors without inventing names. Raw Terraform-state bytes never enter a
// repository snapshot; only metadata-only state candidates are emitted for the
// Terraform-state collector path to approve and read.
//
// Full Git snapshots emit reducer follow-ups for shell-exec materialization
// alongside the existing workload, code-call, deployment, SQL, and inheritance
// follow-ups. Full and delta Git generations emit one unconditional
// rationale-materialization follow-up after their content-entity facts,
// including generations with no current rationale comments, so downstream
// reconciliation can retract stale EXPLAINS edges.
//
// Remote Git sync emits incremental deltas (activeCommit..newRef) stamped with
// delta_incremental: true on the delta repository fact, keeping
// DeltaBaselineCommitSHA at activeCommit and DeltaUnionBaseCommitSHA at the
// newest activated full commit. Two bounds re-root the chain with a full
// snapshot: a 50% cumulative touched-file valve over fullCommit..newRef
// (delta_exceeds_base_half) and a 32-hop chain cap checked through the optional
// DeltaChainDepthResolver interface (delta_chain_depth_exceeded). Delete-only
// deltas (Delta == true and len(FileTargets) == 0) parse zero files
// (FileCount == 0), emit file and content tombstones, preserve workflow image,
// CODEOWNERS, and .gitmodules metadata, and on a warm cache evict deleted
// entries (refreshing same-directory .kt/.kts siblings on Kotlin deletion)
// before advancing HeadCommitSHA.
//
// WebhookTriggerRepositorySelector leaves its scheduled reconcile interval at
// zero (Interval: 0) so periodic 24-hour reconciles and graph_dirty recovery
// stay owned by NativeRepositorySelector, while explicit fleet and
// per-repository reindex watermarks remain active on webhook-triggered scopes.
//
// Filesystem-mode selection uses per-repository atomic manifests in
// internal/fsmanifest (stat-first diffing, clean-git fast path, in-place
// managed copy, and shard-0 discovered-repository tracking) to emit
// incremental deltas and skip unchanged repositories instead of wiping and
// re-copying the workspace. Snapshot discovery and pre-scan reuse
// prescancache v2 (keyed by ScopeID, canonical RepoRoot,
// GoModDigest/GoModRelPaths, ParserVersion, DiscoveryConfigDigest, strict
// non-empty HeadCommitSHA on fenced deltas, and per-file capped SHA256) so
// warm fenced deltas skip the full-repo discovery walk and O(N) stat loops,
// re-scan only changed files (plus same-directory .kt/.kts siblings and Go
// packages whose InterfaceReturnsDigest changed), and fall back cleanly to
// full discovery and full pre-scan on cache miss, key mismatch, control-file
// changes, or symlinks.
//
// The periodic reconciliation sweep also forces a full snapshot for a scope
// with #7389 uncovered projection writers (reason graph_dirty), subject only to
// the in-flight and retry-backoff throttle. ReconcileSweepDecision exposes that
// decision. A reconciliation snapshot keeps its content freshness hint (v3,
// which folds GenerationContentVersion: the content epoch of the committed
// ledger in package epoch, the parser registry, and the fact-schema registry)
// and carries the decision reason on
// ScopeGeneration.ReconcileReason. When the hint and commit equal the active
// generation's, the ingestion store re-projects that generation instead of
// storing a duplicate (#7978).
//
// Behind the priority selector, a scheduled sweep yields to a queued
// webhook trigger at a repository boundary (#8123): the native selector
// probes the durable trigger queue every few repositories, returns the
// partial selection when one is queued, and resumes the unvisited tail
// after the trigger's cycle, bounded per logical sweep so a trigger
// stream cannot starve coverage.
//
// Documentation extraction lives in the docs subpackage; see its doc.go for
// the format list and the metadata-only boundaries (DOCX comments and tracked
// changes, legacy XLS, PPTX hidden slides and speaker notes). Prose surfaces may
// emit non-authoritative document-evidence claim candidates, but API contract
// operations, schemas, channels, GraphQL SDL fields, spreadsheet cells, slide
// text, archive membership, and diagram labels or links remain documentation
// evidence; they do not prove service ownership. Declared Grafana,
// Prometheus/Mimir, Loki, and Tempo observability rows plus applied
// Argo CD/Kubernetes observability state rows become metadata-only observability
// source facts in the observability subpackage; reducers and query surfaces own any
// later declared/applied/observed coverage truth.
//
// SCIP indexing is opt-in: SCIP_INDEXER=1/true/yes/on enables it when a selected
// file group's external scip-* binary is available. Unset, unrecognized,
// false/off/0/no values keep native-only parsing. SCIP groups are planned by
// bounded language priority and package/workspace root, then run through a
// bounded worker pool before supplementing native parser output with call facts
// for matching files only. SCIP must not shrink the discovered parser file set:
// files selected by discovery but omitted from index.scip still parse through
// the native parser and emit normal content facts. Value-flow catalog content
// hashes are freshness-only snapshot metadata: they retrigger gated taint
// analysis when matcher rules change without streaming extra facts or changing
// gate-off snapshots.
//
// No-Regression Evidence:
// `TestLoadSnapshotSCIPConfigDefaultsDisabledForTopLanguageList` covers the
// native-only default, and `TestSCIPSnapshotKeepsSelectedFilesMissingFromIndex`
// covers an explicitly enabled SCIP snapshot where one selected Python file is
// missing from SCIP output and still emits native parser metadata.
//
// Observability Evidence: the completeness guard reuses the existing
// `collector snapshot stage completed` parse summary,
// `eshu_dp_file_parse_duration_seconds`, file parsed counters, fact emission
// signals, `eshu_dp_scip_snapshot_attempts_total` outcome counter, and
// `eshu_dp_scip_process_wait_seconds` process-slot wait histogram. SCIP binary,
// indexer, and parser fallback reasons are logged with bounded language,
// reason, and failure_class fields; limiter slot acquisition logs bounded
// language and wait_seconds fields. The path adds no worker, queue, graph write,
// status field, span, or runtime setting.
package git
