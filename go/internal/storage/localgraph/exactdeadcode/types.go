// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exactdeadcode

// Closed truth levels emitted on Report.Truth.Level.
const (
	TruthExact   = "exact"
	TruthDerived = "derived"
)

// Canonical truth envelope constants for localgraph dead-code evaluation.
const (
	TruthBasisSemanticFacts      = "semantic_facts"
	TruthBasisContentIndex       = "content_index"
	TruthBasisHybrid             = "hybrid"
	TruthProfileLocalLightweight = "local_lightweight"
	TruthCapabilityFindDeadCode  = "localgraph.find_dead_code"
	StoreSQLite                  = "sqlite"
)

// Closed file_exactness coverage methods.
const (
	CoverageCompilerGo = "compiler_go"
	CoverageSCIP       = "scip"
	CoverageHeuristic  = "heuristic"
)

// Edge kinds recognized in Snapshot.Edges.
const (
	EdgeKindCalls      = "CALLS"
	EdgeKindReferences = "REFERENCES"
	EdgeKindImplements = "IMPLEMENTS"
	EdgeKindImports    = "IMPORTS"
	EdgeKindInherits   = "INHERITS"
)

// Candidate classification values.
const (
	ClassificationUnused   = "unused"
	ClassificationTestOnly = "test_only_consumers"
)

// Closed exactness blocker kinds matching gotypecheck and the dead-code spec.
const (
	BlockerReflectUsage             = "reflect_usage"
	BlockerUnsafeUsage              = "unsafe_usage"
	BlockerPluginUsage              = "plugin_usage"
	BlockerGoLinkname               = "go_linkname"
	BlockerGoEmbed                  = "go_embed"
	BlockerTemplateDispatch         = "template_dispatch"
	BlockerEncodingReflection       = "encoding_reflection"
	BlockerCgoUsage                 = "cgo_usage"
	BlockerUnmodeledRouter          = "unmodeled_router"
	BlockerUncompiledBuildTag       = "uncompiled_build_tag"
	BlockerTypecheckError           = "typecheck_error"
	BlockerSkippedSourceFile        = "skipped_source_file"
	BlockerMissingCompilerCoverage  = "missing_compiler_coverage"
	BlockerUnsupportedExactLanguage = "unsupported_exact_language"
	BlockerPartialModuleScope       = "partial_module_scope"
)

// Closed root categories aligned with dead-code-reachability-spec.md.
const (
	RootCategoryLanguageEntrypoints    = "language_entrypoints"
	RootCategoryGeneratedAndToolOwned  = "generated_and_tool_owned"
	RootCategoryLibraryPublicAPI       = "library_public_api"
	RootCategoryCLICommandRoots        = "cli_command_roots"
	RootCategoryHTTPAndRPCRoots        = "http_and_rpc_roots"
	RootCategoryFrameworkCallbackRoots = "framework_callback_roots"
	RootCategoryTestRoots              = "test_roots"
)

// Closed modeled Go framework identifiers.
const (
	FrameworkNetHTTP           = "net_http"
	FrameworkChi               = "chi"
	FrameworkGin               = "gin"
	FrameworkEcho              = "echo"
	FrameworkFiber             = "fiber"
	FrameworkCobra             = "cobra"
	FrameworkControllerRuntime = "controller_runtime"
)

var allBlockerKinds = []string{
	BlockerCgoUsage,
	BlockerEncodingReflection,
	BlockerGoEmbed,
	BlockerGoLinkname,
	BlockerMissingCompilerCoverage,
	BlockerPartialModuleScope,
	BlockerPluginUsage,
	BlockerReflectUsage,
	BlockerSkippedSourceFile,
	BlockerTemplateDispatch,
	BlockerTypecheckError,
	BlockerUncompiledBuildTag,
	BlockerUnmodeledRouter,
	BlockerUnsafeUsage,
	BlockerUnsupportedExactLanguage,
}

var modeledGoFrameworks = []string{
	FrameworkChi,
	FrameworkCobra,
	FrameworkControllerRuntime,
	FrameworkEcho,
	FrameworkFiber,
	FrameworkGin,
	FrameworkNetHTTP,
}

// AllBlockerKinds returns a sorted copy of all 15 closed blocker kinds.
func AllBlockerKinds() []string {
	out := make([]string, len(allBlockerKinds))
	copy(out, allBlockerKinds)
	return out
}

// IsKnownBlockerKind reports whether kind is in the closed 15-value blocker set.
func IsKnownBlockerKind(kind string) bool {
	for _, k := range allBlockerKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// ModeledGoFrameworks returns a sorted copy of the 7 modeled Go frameworks.
func ModeledGoFrameworks() []string {
	out := make([]string, len(modeledGoFrameworks))
	copy(out, modeledGoFrameworks)
	return out
}

// FileRecord describes one indexed file projected from the localgraph files table.
type FileRecord struct {
	Path        string `json:"path"`
	Language    string `json:"language"`
	ContentHash string `json:"content_hash"`
	Extractor   string `json:"extractor"`
	IsGenerated bool   `json:"is_generated"`
	IsTest      bool   `json:"is_test"`
}

// FileCoverage describes one normalized row from the file_exactness table.
type FileCoverage struct {
	Path           string `json:"path"`
	CoverageMethod string `json:"coverage_method"`
	ContentHash    string `json:"content_hash"`
}

// NodeRecord describes one indexed symbol node from localgraph.
type NodeRecord struct {
	UID        string `json:"uid"`
	Path       string `json:"path"`
	Name       string `json:"name"`
	Qualified  string `json:"qualified"`
	Kind       string `json:"kind"`
	Language   string `json:"language"`
	Receiver   string `json:"receiver,omitempty"`
	ModulePath string `json:"module_path,omitempty"`
	Signature  string `json:"signature,omitempty"`
	Exported   bool   `json:"exported"`
	IsTest     bool   `json:"is_test"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
}

// EdgeRecord describes one directed code edge from localgraph.
type EdgeRecord struct {
	SourceUID        string `json:"source_uid"`
	TargetUID        string `json:"target_uid"`
	EdgeKind         string `json:"edge_kind"`
	SourcePath       string `json:"source_path"`
	ResolutionMethod string `json:"resolution_method"`
	Line             int    `json:"line"`
}

// BlockerRecord describes one exactness blocker from exactness_blockers or
// synthesized during certification.
type BlockerRecord struct {
	Path   string `json:"path"`
	Kind   string `json:"blocker_kind"`
	Line   int    `json:"line,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// SymbolRootRecord describes one live root entry from symbol_roots or derived
// by ClassifyGoRoots / ClassifyGoFileRoots.
type SymbolRootRecord struct {
	UID       string `json:"uid"`
	Path      string `json:"path"`
	Category  string `json:"root_category"`
	Kind      string `json:"root_kind"`
	Framework string `json:"framework,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// Snapshot holds the normalized, transport-free graph and exactness state for
// a single worktree.
type Snapshot struct {
	WorktreeID   string             `json:"worktree_id"`
	Files        []FileRecord       `json:"files"`
	SkippedFiles []string           `json:"skipped_files,omitempty"`
	Coverage     []FileCoverage     `json:"coverage"`
	Nodes        []NodeRecord       `json:"nodes"`
	Edges        []EdgeRecord       `json:"edges"`
	Blockers     []BlockerRecord    `json:"blockers"`
	Roots        []SymbolRootRecord `json:"roots"`
}

// Options configures one dead-code evaluation and scope certification pass.
type Options struct {
	ScopePrefix      string   `json:"scope_prefix,omitempty"`
	IncludeTests     bool     `json:"include_tests,omitempty"`
	IncludeGenerated bool     `json:"include_generated,omitempty"`
	ExcludeDecorated []string `json:"exclude_decorated,omitempty"`
	ClosedWorld      bool     `json:"closed_world,omitempty"`
	Limit            int      `json:"limit,omitempty"`
	Offset           int      `json:"offset,omitempty"`
	MaxBytes         int      `json:"max_bytes,omitempty"`
	CandidateScanCap int      `json:"candidate_scan_cap,omitempty"`
}

// Truth carries wire-level truth metadata for a localgraph dead-code report.
// Backend is intentionally omitted per Arbiter Fork 3 C3.1; Store lives on Report.
type Truth struct {
	Level      string `json:"level"`
	Basis      string `json:"basis"`
	Profile    string `json:"profile"`
	Capability string `json:"capability"`
	Reason     string `json:"reason,omitempty"`
}

// Candidate represents one dead or test-only-consumed callable symbol.
type Candidate struct {
	UID               string   `json:"uid"`
	Path              string   `json:"path"`
	Name              string   `json:"name"`
	Qualified         string   `json:"qualified"`
	Kind              string   `json:"kind"`
	Language          string   `json:"language"`
	Receiver          string   `json:"receiver,omitempty"`
	StartLine         int      `json:"start_line"`
	EndLine           int      `json:"end_line"`
	Exported          bool     `json:"exported"`
	Classification    string   `json:"classification"`
	TestOnlyConsumers bool     `json:"test_only_consumers,omitempty"`
	TestConsumerPaths []string `json:"test_consumer_paths,omitempty"`
}

// SuppressedSymbol represents a candidate kept live by an explicit or derived root.
type SuppressedSymbol struct {
	UID          string `json:"uid"`
	Path         string `json:"path"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	RootCategory string `json:"root_category"`
	RootKind     string `json:"root_kind"`
	Framework    string `json:"framework,omitempty"`
	StartLine    int    `json:"start_line"`
}

// ScopeCoverageSummary reports normalized file_exactness coverage counts in scope.
type ScopeCoverageSummary struct {
	TotalFiles         int `json:"total_files"`
	CompilerGoFiles    int `json:"compiler_go_files"`
	SCIPFiles          int `json:"scip_files"`
	HeuristicFiles     int `json:"heuristic_files"`
	UncoveredFiles     int `json:"uncovered_files"`
	StaleCoverageFiles int `json:"stale_coverage_files"`
	SkippedFiles       int `json:"skipped_files"`
	TestFiles          int `json:"test_files"`
	GeneratedFiles     int `json:"generated_files"`
}

// Certification is the fail-closed output of CertifyScope.
type Certification struct {
	Exact            bool                 `json:"exact"`
	Truth            Truth                `json:"truth"`
	ObservedBlockers []BlockerRecord      `json:"observed_blockers"`
	Coverage         ScopeCoverageSummary `json:"coverage"`
}

// Analysis describes the root policy, recognized frameworks, coverage, and
// blockers observed during evaluation.
type Analysis struct {
	ExactnessCertified    bool                 `json:"exactness_certified"`
	RootCategoriesUsed    []string             `json:"root_categories_used"`
	FrameworksRecognized  []string             `json:"frameworks_recognized"`
	ModeledFrameworks     []string             `json:"modeled_frameworks"`
	ObservedBlockers      []BlockerRecord      `json:"observed_blockers"`
	TestsExcluded         bool                 `json:"tests_excluded"`
	GeneratedCodeExcluded bool                 `json:"generated_code_excluded"`
	Coverage              ScopeCoverageSummary `json:"coverage"`
}

// Report is the complete deterministic result of Evaluate.
type Report struct {
	Store               string             `json:"store"`
	ScopePrefix         string             `json:"scope_prefix,omitempty"`
	Truth               Truth              `json:"truth"`
	Dead                []Candidate        `json:"dead"`
	TestOnlyConsumers   []Candidate        `json:"test_only_consumers"`
	Suppressed          []SuppressedSymbol `json:"suppressed"`
	Truncated           bool               `json:"truncated"`
	SuppressedTruncated bool               `json:"suppressed_truncated"`
	TotalDead           int                `json:"total_dead"`
	TotalTestOnly       int                `json:"total_test_only"`
	Analysis            Analysis           `json:"analysis"`
}
