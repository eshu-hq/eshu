// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/model"
	runtimedeclaration "github.com/eshu-hq/eshu/go/internal/collector/repo/runtime/declaration"
	"github.com/eshu-hq/eshu/go/internal/parser"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// RepositorySelector selects the repositories for one collector cycle.
type RepositorySelector interface {
	SelectRepositories(context.Context) (SelectionBatch, error)
}

// RepositorySnapshotter collects one narrowed parser/snapshot payload for one
// selected repository.
type RepositorySnapshotter interface {
	SnapshotRepository(context.Context, SelectedRepository) (RepositorySnapshot, error)
}

// SelectionBatch is one narrowed repository-selection batch for Go-owned fact
// shaping.
type SelectionBatch struct {
	ObservedAt   time.Time
	Repositories []SelectedRepository
}

// SelectedRepository is one repository chosen for the current collector cycle.
type SelectedRepository struct {
	RepoPath string `json:"repo_path"`
	// GitTreePath is the local Git checkout used for committed-tree reads when
	// RepoPath is a managed filesystem copy without its source .git directory.
	// Empty means RepoPath itself is the Git tree source.
	GitTreePath          string   `json:"git_tree_path,omitempty"`
	RemoteURL            string   `json:"remote_url"`
	IsDependency         bool     `json:"is_dependency"`
	DisplayName          string   `json:"display_name"`
	Language             string   `json:"language"`
	FileTargets          []string `json:"file_targets"`
	GitRefs              []GitRef `json:"git_refs,omitempty"`
	Delta                bool     `json:"delta,omitempty"`
	DeltaIncremental     bool     `json:"delta_incremental,omitempty"`
	DeletedRelativePaths []string `json:"deleted_relative_paths,omitempty"`
	// DeltaBaselineCommitSHA is the commit a Delta selection was diffed from
	// (#7319). Empty unless Delta is true.
	DeltaBaselineCommitSHA string `json:"delta_baseline_commit_sha,omitempty"`
	// DeltaUnionBaseCommitSHA is the commit of the newest activated full
	// generation the Delta selection's changed set was diffed from (#8780),
	// the union base the projector overlays it on. Empty unless Delta is true.
	DeltaUnionBaseCommitSHA string `json:"delta_union_base_commit_sha,omitempty"`
	// Reconcile marks a forced full reconciliation observation whose generation
	// must bypass the freshness-hint skip so it always re-projects and retracts
	// any drift the delta path missed (epic #2340).
	Reconcile bool `json:"reconcile,omitempty"`
	// ReconcileReason is the bounded reconcile decision reason (for example
	// interval_elapsed or graph_dirty) when Reconcile is true; empty otherwise.
	ReconcileReason string `json:"reconcile_reason,omitempty"`
	// DefaultBranchChanged marks a full observation taken because the remote
	// default branch changed (#7678). Its generation bypasses the
	// freshness-hint skip without being a reconciliation, so the repository
	// fact's default branch re-projects even when the tree did not change.
	// Only the default-branch selection carries it, never a pinned-ref entry.
	DefaultBranchChanged bool `json:"default_branch_changed,omitempty"`
	// SourceCommitSHA carries a commit identity proven by the selector. Git-sync
	// modes populate it after checkoutRemoteBranch resolves and checks out the
	// remote SHA. Filesystem managed-copy mode populates it only when the source
	// starts clean and every copied regular-file byte matches its immutable Git
	// blob. Other paths leave it empty. Snapshot code uses this
	// value directly instead of re-reading a mutable source checkout.
	SourceCommitSHA string `json:"source_commit_sha,omitempty"`
	// PreparseIdentity is the pre-parse identity of this full, clean
	// selection (#7978 follow-up, ruling a9-143). The generation stores it so a
	// later reconcile with an equal identity can skip the parse. Empty for a
	// delta, a dirty checkout, filesystem mode, or with the feature off.
	PreparseIdentity string `json:"preparse_identity,omitempty"`
	// Ref names a non-default git ref (branch or tag) being snapped for this
	// repository. When set, the scope identity becomes repo_id@ref and emitted
	// facts carry a ref payload field so multi-ref coverage is distinguishable.
	// Empty on the default-branch selection (canonical identity unchanged).
	// Enabler for epic #5393 / issue #5417.
	Ref string `json:"ref,omitempty"`
	// PrescanCacheDir holds the directory storing per-repo incremental pre-scan
	// caches (<ReposDir>/.eshu-prescan-cache). Empty disables disk cache I/O.
	PrescanCacheDir string `json:"prescan_cache_dir,omitempty"`
	// CommitFSManifest, when set, atomically persists the staged filesystem
	// delta manifest for this repository after its generation commits durably.
	CommitFSManifest func() error `json:"-"`
}

// composerRuntimeSnapshot binds a normalized extraction to its parsed source digest.
type composerRuntimeSnapshot struct {
	Extraction runtimedeclaration.Extraction
	Digest     string
}

// rubyRuntimeSnapshot binds one parser outcome to its exact source bytes.
type rubyRuntimeSnapshot struct {
	Extraction runtimedeclaration.Extraction
	Digest     string
}

type jvmRuntimeSnapshot struct {
	Extraction runtimedeclaration.Extraction
	Digest     string
}

type iacRuntimeSnapshot struct {
	Extraction runtimedeclaration.Extraction
	Digest     string
}

type rustRuntimeSnapshot struct {
	Extraction runtimedeclaration.Extraction
	Digest     string
}

// elixirRuntimeSnapshot binds one mix.exs parser outcome to its exact bytes.
type elixirRuntimeSnapshot struct {
	Extraction runtimedeclaration.Extraction
	Digest     string
}

type haskellRuntimeSnapshot struct {
	Extraction runtimedeclaration.Extraction
	Digest     string
}

// swiftRuntimeSnapshot binds one Package.swift tools-version outcome to its
// exact source bytes.
type swiftRuntimeSnapshot struct {
	Extraction runtimedeclaration.Extraction
	Digest     string
}

type pythonRuntimeSnapshot struct {
	Extraction runtimedeclaration.Extraction
	Digest     string
}

// dotNetRuntimeSnapshot binds one .NET parser outcome to its exact bytes.
type dotNetRuntimeSnapshot struct {
	Extraction runtimedeclaration.Extraction
	Digest     string
}

// dartRuntimeSnapshot binds one Dart parser outcome to its exact bytes.
type dartRuntimeSnapshot struct {
	Extraction runtimedeclaration.Extraction
	Digest     string
}

// composerRuntimeUnparsed is a discovered Composer file without accepted parser
// evidence. A deterministic skip is bound to the failed file's bytes (or its
// over-cap state); empty SkipReason leaves a transient parser miss to retry.
type composerRuntimeUnparsed struct {
	Path       string
	ByteSize   int
	Digest     string
	SkipReason string
}

// RepositorySnapshot captures one repository parse snapshot and content transport.
type RepositorySnapshot struct {
	RepoPath    string `json:"repo_path"`
	GitTreePath string `json:"git_tree_path,omitempty"`
	RemoteURL   string `json:"remote_url"`
	FileCount   int    `json:"file_count"`
	// HeadCommitSHA is the Git commit the snapshot content reflects (the
	// checked-out HEAD). It becomes ScopeGeneration.SourceCommitSHA, the durable
	// baseline a later delta sync diffs against. Empty for non-git snapshots.
	HeadCommitSHA string              `json:"head_commit_sha,omitempty"`
	ImportsMap    map[string][]string `json:"imports_map"`
	FileData      []map[string]any    `json:"file_data"`
	// ComposerRuntime carries guarded parser evidence only for this live snapshot.
	ComposerRuntime         map[string]composerRuntimeSnapshot `json:"-"`
	ComposerRuntimeExpected bool                               `json:"-"`
	ComposerRuntimeUnparsed []composerRuntimeUnparsed          `json:"-"`
	// PythonRuntime holds guarded interpreter evidence from the native parser.
	PythonRuntime         map[string]pythonRuntimeSnapshot `json:"-"`
	PythonRuntimeExpected bool                             `json:"-"`
	RubyRuntime           map[string]rubyRuntimeSnapshot   `json:"-"`
	RubyRuntimeExpected   bool                             `json:"-"`
	JVMRuntime            map[string]jvmRuntimeSnapshot    `json:"-"`
	JVMRuntimeExpected    bool                             `json:"-"`
	DotNetRuntime         map[string]dotNetRuntimeSnapshot `json:"-"`
	DotNetRuntimeExpected bool                             `json:"-"`
	DartRuntime           map[string]dartRuntimeSnapshot   `json:"-"`
	DartRuntimeExpected   bool                             `json:"-"`
	IACRuntime            map[string]iacRuntimeSnapshot    `json:"-"`
	IACRuntimeExpected    bool                             `json:"-"`
	RustRuntime           map[string]rustRuntimeSnapshot   `json:"-"`
	RustRuntimeExpected   bool                             `json:"-"`
	ElixirRuntime         map[string]elixirRuntimeSnapshot `json:"-"`
	ElixirRuntimeExpected bool                             `json:"-"`
	// HaskellRuntime carries guarded Stack resolver evidence only for this
	// live snapshot.
	HaskellRuntime         map[string]haskellRuntimeSnapshot `json:"-"`
	HaskellRuntimeExpected bool                              `json:"-"`
	SwiftRuntime           map[string]swiftRuntimeSnapshot   `json:"-"`
	SwiftRuntimeExpected   bool                              `json:"-"`
	ContentFiles           []model.ContentFileSnapshot       `json:"content_files"`
	ContentEntities        []model.ContentEntitySnapshot     `json:"content_entities"`
	// GitRefs carries source-observed branch/ref heads for this repository.
	GitRefs []GitRef `json:"git_refs,omitempty"`
	// TerraformStateCandidates carries metadata-only repo-local state-file
	// candidates. Raw .tfstate bytes never enter repository snapshots.
	TerraformStateCandidates []TerraformStateCandidate `json:"terraform_state_candidates,omitempty"`
	// OversizeSkippedFiles lists the parser files of the full discovery whose
	// size is over shared.SourceReadCap (#8986). They are never read, parsed,
	// or streamed; snapshotOneRepository logs each one with the repository,
	// scope, and generation ids once the generation exists.
	OversizeSkippedFiles []SkippedOversizeFile `json:"oversize_skipped_files,omitempty"`
	// DiscoveryAdvisory summarizes noisy repo discovery and materialization
	// shapes for focused operator tuning.
	DiscoveryAdvisory *collector.DiscoveryAdvisoryReport `json:"discovery_advisory,omitempty"`
	// ContentFileMetas holds body-free file metadata for two-phase snapshots.
	// When populated, streamFacts re-reads bodies from AbsolutePath at emit time
	// instead of carrying all bodies in memory.
	ContentFileMetas []model.ContentFileMeta `json:"content_file_metas,omitempty"`
	// DocumentationFileMetas holds body-free repository documentation metadata
	// for files that should emit documentation facts without parser content rows.
	DocumentationFileMetas []model.ContentFileMeta `json:"documentation_file_metas,omitempty"`
	// WorkflowImageFileMetas holds current workflow files that were not part of
	// an ordinary delta target. streamFacts reads them only for static image
	// evidence, without creating source-local file or content rows.
	WorkflowImageFileMetas []model.ContentFileMeta `json:"workflow_image_file_metas,omitempty"`
	// ContentStores maps a repo-relative path to the non-store content-store
	// policy its parser definition binds (#8812). It is sparse: a path that
	// stores its body verbatim is absent, so the map is empty until a
	// definition binds metadata or redact. streamFacts applies it to the body it
	// re-reads from disk.
	ContentStores map[string]parser.ContentStore `json:"content_stores,omitempty"`
	// ContentStoreFallbackRegistry is the parser registry the snapshot was
	// built with, carried for emit time and never serialized. streamFacts
	// consults it when the ContentStores map misses a path, so a governed path
	// that lost its map entry fails closed under its definition's policy
	// instead of emitting its raw body (#8833). The zero registry binds no
	// non-store policy, so snapshots built without it keep the map-only
	// contract.
	ContentStoreFallbackRegistry parser.Registry `json:"-"`
	// Delta marks snapshots that contain only file-scoped changes from a Git
	// resync rather than a full repository view.
	Delta bool `json:"delta,omitempty"`
	// DeltaIncremental marks snapshots whose changed set was diffed
	// incrementally from the active predecessor (v2 chain) rather than
	// cumulatively from the root full generation.
	DeltaIncremental bool `json:"delta_incremental,omitempty"`
	// DeltaRelativePaths holds every repo-relative path touched by a delta
	// generation, including deleted paths that have no parsed file payload.
	DeltaRelativePaths []string `json:"delta_relative_paths,omitempty"`
	// DeletedRelativePaths holds repo-relative paths that disappeared between
	// Git revisions and must be retracted from content and graph projections.
	DeletedRelativePaths []string `json:"deleted_relative_paths,omitempty"`
	// DeltaBaselineCommitSHA is the commit a Delta snapshot was diffed from
	// (#7319). It becomes ScopeGeneration.DeltaBaselineCommitSHA.
	DeltaBaselineCommitSHA string `json:"delta_baseline_commit_sha,omitempty"`
	// DeltaUnionBaseCommitSHA is the union-base commit a Delta snapshot's
	// changed set was diffed from (#8780). It becomes
	// ScopeGeneration.DeltaUnionBaseCommitSHA.
	DeltaUnionBaseCommitSHA string `json:"delta_union_base_commit_sha,omitempty"`
	// Reconcile marks a forced full reconciliation snapshot (epic #2340). Its
	// generation keeps the content freshness hint and carries ReconcileReason;
	// when it matches the active generation, the ingestion store re-projects
	// that generation instead of storing a duplicate (#7978).
	Reconcile bool `json:"reconcile,omitempty"`
	// ReconcileReason is the bounded reconcile decision reason when Reconcile
	// is true; empty otherwise.
	ReconcileReason string `json:"reconcile_reason,omitempty"`
	// PreparseIdentity carries SelectedRepository.PreparseIdentity to the
	// generation.
	PreparseIdentity string `json:"preparse_identity,omitempty"`
	// DefaultBranchChanged marks a full snapshot taken because the remote
	// default branch changed (#7678). Its generation carries the flag, so the
	// ingestion store always stores it; it does not mark the generation a
	// reconciliation.
	DefaultBranchChanged bool `json:"default_branch_changed,omitempty"`
	// TaintEvidence carries intraprocedural value-flow taint findings resolved to
	// the graph Function entity they concern. Empty unless the parser emitted
	// taint_findings (gated by ESHU_EMIT_DATAFLOW), so the snapshot is
	// byte-identical when the value-flow gate is off. It is evidence with
	// confidence and provenance, never canonical truth.
	TaintEvidence []TaintEvidenceSnapshot `json:"taint_evidence,omitempty"`
	// InterprocTaintEvidence carries cross-function value-flow findings, each
	// resolved to the source and sink Function entities it spans. Empty unless the
	// parser emitted interproc_findings (gated by ESHU_EMIT_DATAFLOW); byte-
	// identical when off. Evidence, never canonical truth.
	InterprocTaintEvidence []InterprocTaintEvidenceSnapshot `json:"interproc_taint_evidence,omitempty"`
	// FunctionSummaries carries each function's raw value-flow Effects read from
	// the parser's dataflow_summaries bucket, keyed by the durable FunctionID. The
	// reducer persists them to the function-summary store for cross-repo
	// composition. Empty unless the parser emitted dataflow_summaries (gated by
	// ESHU_EMIT_DATAFLOW and a supplied RepositoryID); byte-identical when off.
	FunctionSummaries []FunctionSummarySnapshot `json:"function_summaries,omitempty"`
	// FunctionSources carries each function's param-level value-flow taint sources
	// read from the parser's dataflow_sources bucket. The reducer persists them as
	// interproc source ports for the cross-repo fixpoint. Empty unless the parser
	// emitted dataflow_sources; byte-identical when off.
	FunctionSources []FunctionSourceSnapshot `json:"function_sources,omitempty"`
	// DataflowFunctions carries raw per-function CFG, reaching-definition, and
	// control-dependence parser facts read from the dataflow_functions bucket.
	// These exact parser facts back API/MCP code-flow summaries without re-running
	// parsers. Empty unless the value-flow gate emitted dataflow_functions.
	DataflowFunctions []DataflowFunctionSnapshot `json:"dataflow_functions,omitempty"`
	// DataflowCatalogVersions carries parser-emitted value-flow catalog content
	// hashes. It is folded into snapshot freshness so catalog-only changes force
	// re-evaluation even when a file produces no findings. Empty when the
	// dataflow gate is off.
	DataflowCatalogVersions []DataflowCatalogVersionSnapshot `json:"dataflow_catalog_versions,omitempty"`
	// DataflowScanned records that the value-flow gate (ESHU_EMIT_DATAFLOW) was on
	// for this snapshot, independent of whether TaintEvidence or
	// InterprocTaintEvidence produced any findings. It drives a per-generation
	// marker fact so the reducer reconciles (and retracts stale) value-flow
	// evidence even when the current finding set is empty. False — and omitted —
	// when the gate is off, preserving the byte-identical-when-off guarantee.
	DataflowScanned bool `json:"dataflow_scanned,omitempty"`
}

// DataflowCatalogVersionSnapshot is one parser-emitted value-flow catalog
// content hash used only for freshness.
type DataflowCatalogVersionSnapshot struct {
	Language string `json:"language"`
	Catalog  string `json:"catalog"`
	Version  string `json:"version"`
}

// TaintEvidenceSnapshot is one intraprocedural value-flow taint finding resolved
// to the graph Function entity it concerns. The finding-to-entity join is done
// here in the collector, where the parse payload carries both the function
// entities and the findings, so the reducer can project the evidence against the
// Function node by uid without re-resolving names.
type TaintEvidenceSnapshot struct {
	FunctionUID  string  `json:"function_uid"`
	RelativePath string  `json:"relative_path"`
	FunctionName string  `json:"function_name"`
	Language     string  `json:"language"`
	Kind         string  `json:"kind"`
	SinkKind     string  `json:"sink_kind"`
	SourceKind   string  `json:"source_kind"`
	Binding      string  `json:"binding"`
	SourceLine   int     `json:"source_line"`
	SinkLine     int     `json:"sink_line"`
	Confidence   float64 `json:"confidence"`
	ClassContext string  `json:"class_context,omitempty"`
	SinkLabel    string  `json:"sink_label,omitempty"`
	SourceLabel  string  `json:"source_label,omitempty"`
	GuardReason  string  `json:"guard_reason,omitempty"`
}

// InterprocTaintEvidenceSnapshot is one cross-function value-flow finding
// resolved to the source and sink Function entities it spans. Both endpoints are
// resolved here in the collector by function name within the file (the parser's
// FunctionID carries the name but not the graph uid), so the reducer can project
// a source->sink evidence edge without re-resolving.
type InterprocTaintEvidenceSnapshot struct {
	SourceFunctionUID  string           `json:"source_function_uid"`
	SinkFunctionUID    string           `json:"sink_function_uid"`
	RelativePath       string           `json:"relative_path"`
	SourceFunctionName string           `json:"source_function_name"`
	SinkFunctionName   string           `json:"sink_function_name"`
	Language           string           `json:"language"`
	SinkKind           string           `json:"sink_kind"`
	SourceKind         string           `json:"source_kind"`
	Confidence         float64          `json:"confidence"`
	Cloud              bool             `json:"cloud,omitempty"`
	WhyTrail           []map[string]any `json:"why_trail,omitempty"`
	WhyTrailTruncated  bool             `json:"why_trail_truncated,omitempty"`
}

// GitSource converts narrowed snapshot batches into durable collector
// generations. Generations are streamed through a bounded channel so memory
// stays proportional to the channel buffer size, not the total number of
// repositories.
type GitSource struct {
	Component       string
	Selector        RepositorySelector
	Snapshotter     RepositorySnapshotter
	Tracer          trace.Tracer
	Instruments     *telemetry.Instruments
	Logger          *slog.Logger
	SnapshotWorkers int

	// LargeRepoThreshold is the file-count threshold above which a repository
	// is classified as "large" and must acquire the large-repo semaphore before
	// snapshotting. Default: 500.
	LargeRepoThreshold int
	// LargeRepoMaxConcurrent is the maximum number of large repositories that
	// can be snapshotted concurrently. Small repositories bypass this limit
	// entirely. Default: 2.
	//
	// Tuning guide:
	//   1 = safest for memory; only one large parse at a time
	//   2 = good balance; two large repos + remaining workers on small repos
	//   4 = aggressive; requires more RAM but faster on large-heavy workloads
	//
	// Set via ESHU_LARGE_REPO_MAX_CONCURRENT environment variable.
	LargeRepoMaxConcurrent int

	// StreamBuffer controls the generation stream channel buffer size.
	// When 0 (default), the buffer equals the worker count so completed
	// small-repo snapshots don't block behind slow large-repo commits.
	// Each buffered generation holds metadata and a fact channel reference;
	// file bodies are re-read from disk via two-phase streaming.
	//
	// Set via ESHU_STREAM_BUFFER environment variable.
	StreamBuffer int

	// Streaming state, lazily initialized on first Next call.
	// The channel carries one CollectedGeneration at a time; the coordinator
	// goroutine closes it when all workers finish or on first error.
	stream    chan collector.CollectedGeneration
	streamErr error
	started   bool
}

// Next returns one Go-shaped collected generation, streaming from background
// snapshot workers. On the first call it launches background goroutines that
// discover repos, snapshot them concurrently, and feed results through a
// bounded channel. Subsequent calls read one generation at a time.
//
// When the current batch is fully consumed the stream resets so the next call
