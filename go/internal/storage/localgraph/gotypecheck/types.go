// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import "time"

// Closed exactness blocker kinds emitted by gotypecheck.
const (
	BlockerReflectUsage            = "reflect_usage"
	BlockerUnsafeUsage             = "unsafe_usage"
	BlockerPluginUsage             = "plugin_usage"
	BlockerGoLinkname              = "go_linkname"
	BlockerGoEmbed                 = "go_embed"
	BlockerTemplateDispatch        = "template_dispatch"
	BlockerEncodingReflection      = "encoding_reflection"
	BlockerCgoUsage                = "cgo_usage"
	BlockerUnmodeledRouter         = "unmodeled_router"
	BlockerUncompiledBuildTag      = "uncompiled_build_tag"
	BlockerTypecheckError          = "typecheck_error"
	BlockerMissingCompilerCoverage = "missing_compiler_coverage"
)

// Edge kinds emitted by gotypecheck.
const (
	EdgeKindCalls      = "CALLS"
	EdgeKindReferences = "REFERENCES"
	EdgeKindImplements = "IMPLEMENTS"
)

// ResolutionMethodCompilerGo tags edges produced by compiler-exact Go analysis.
const ResolutionMethodCompilerGo = "compiler_go"

// NodeSpan describes an indexed symbol span in a Go source file for deterministic
// node matching against the caller's existing node table.
type NodeSpan struct {
	UID       string
	Path      string
	Name      string
	Kind      string
	Receiver  string
	StartLine int
	EndLine   int
	Exported  bool
	IsTest    bool
}

// Options configures a compiler-exact Go analysis pass over a worktree.
type Options struct {
	WorktreeRoot   string
	Patterns       []string
	IncludeTests   bool
	NodesByPath    map[string][]NodeSpan
	IndexedGoFiles []string
	Timeout        time.Duration
}

// Edge represents a compiler-resolved directed relationship between workspace nodes.
type Edge struct {
	SourceUID  string
	TargetUID  string
	EdgeKind   string
	SourcePath string
	TargetPath string
	Line       int
}

// Blocker records a concrete soundness blocker observed on a Go file.
type Blocker struct {
	Path   string
	Kind   string
	Line   int
	Detail string
}

// RootHint identifies a language entrypoint, test root, framework handler, or
// external/stdlib interface implementation discovered via go/types and AST.
type RootHint struct {
	UID       string
	Path      string
	Category  string
	Kind      string
	Framework string
	Detail    string
}

// ModuleError records a non-fatal module loading or type-checking error.
type ModuleError struct {
	ModuleDir string
	Message   string
}

// TimeoutDetail records a module analysis timeout with the phase and elapsed time
// so callers can emit structured operator logs.
type TimeoutDetail struct {
	ModuleDir string
	Phase     string
	ElapsedMS int64
}

// Stats summarizes the work performed during an Analyze pass.
type Stats struct {
	ModulesFound       int
	ModulesLoaded      int
	PackagesLoaded     int
	PackagesFailed     int
	TimedOutModules    int
	RTASkippedUnseeded int
	CoveredFiles       int
	EdgesEmitted       int
	CallsEmitted       int
	ReferencesEmitted  int
	ImplementsEmitted  int
	BlockersDetected   int
	RootsDetected      int
	DurationMS         int64
}

// Result is the deterministic output of Analyze.
type Result struct {
	CoveredFiles   []string
	GeneratedFiles []string
	Edges          []Edge
	Blockers       []Blocker
	Roots          []RootHint
	ModuleErrors   []ModuleError
	Timeouts       []TimeoutDetail
	Stats          Stats
}

// FileASTScan summarizes pure AST and comment signals for a single Go file.
type FileASTScan struct {
	Path         string
	Generated    bool
	HasBuildTags bool
	Blockers     []Blocker
}
