// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"context"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

// Tool name constants for the localgraphquery surface.
const (
	ToolDetectChanges         = "detect_changes"
	ToolGetRepoMap            = "get_repo_map"
	ToolFindSymbol            = "find_symbol"
	ToolGetCallers            = "get_callers"
	ToolGetCallees            = "get_callees"
	ToolFindFunctionCallChain = "find_function_call_chain"
	ToolFindDeadCode          = "find_dead_code"
	ToolGetIndexStatus        = "get_index_status"
)

// Payload metadata constants reported outside truth.backend.
const (
	StoreKindSQLite    = "sqlite"
	FileListTruthExact = "exact"
	// #nosec G101 -- token-estimation method identifier, not a credential.
	TokenEstimateMethod = "bytes_div_4"
)

// Risk level constants emitted by detect_changes.
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

// Default and hard-limit bounds for query parameters.
const (
	DefaultFindSymbolLimit = 20
	MaxFindSymbolLimit     = 200
	MaxStandardOffset      = 10000

	DefaultTraversalMaxDepth = 3
	MaxTraversalDepth        = 10
	DefaultTraversalLimit    = 25
	MaxTraversalLimit        = 200

	DefaultCallChainMaxDepth = 5
	MaxCallChainDepth        = 10
	DefaultCallChainLimit    = 5
	MaxCallChainLimit        = 50
	MaxCallChainOffset       = 1000

	DefaultDeadCodeLimit = 25
	MaxDeadCodeLimit     = 500
	MaxDeadCodeOffset    = 2499

	DefaultDetectChangesMaxDepth  = 3
	MaxDetectChangesDepth         = 6
	DefaultDetectChangesCallers   = 15
	MaxDetectChangesCallers       = 50
	DefaultDetectChangesLimit     = 50
	MaxDetectChangesLimit         = 200
	DefaultRepoMapMaxHubs         = 20
	MaxRepoMapHubs                = 100
	DefaultRepoMapMaxClusters     = 15
	MaxRepoMapClusters            = 100
	DefaultRepoMapMaxBytes        = 6000
	MinRepoMapMaxBytes            = 512
	MaxFieldsCount                = 64
	deadCodeBlindSpotSummary      = "reflection, interface satisfaction, exported API, build tags, generated code"
	untrackedFileMaxLineRangeEnd  = 1<<30 - 1
	ambiguousCandidateSampleLimit = 5
)

// GitCommandRunner runs a git subcommand against worktreeRoot and returns stdout.
type GitCommandRunner func(ctx context.Context, worktreeRoot string, args ...string) ([]byte, error)

// Config configures a Service instance.
type Config struct {
	WorktreeRoot     string
	RepoID           string
	GoASTExactProven bool
	Logger           *slog.Logger
	GitRunner        GitCommandRunner
	Now              func() time.Time
}

// Option customizes a Service created by NewService.
type Option func(*Config)

// WithWorktreeRoot overrides the worktree root used for git commands and repo_id checks.
func WithWorktreeRoot(root string) Option {
	return func(c *Config) {
		c.WorktreeRoot = root
	}
}

// WithRepoID registers an accepted canonical repo_id value for this local worktree.
func WithRepoID(repoID string) Option {
	return func(c *Config) {
		c.RepoID = repoID
	}
}

// WithGoASTExactProven enables truth.level="exact" for find_symbol when all
// returned rows are go_ast and freshness is fresh (C3.8).
func WithGoASTExactProven(proven bool) Option {
	return func(c *Config) {
		c.GoASTExactProven = proven
	}
}

// WithLogger sets the structured slog.Logger used for query telemetry.
func WithLogger(logger *slog.Logger) Option {
	return func(c *Config) {
		c.Logger = logger
	}
}

// WithGitRunner injects a custom git runner (primarily for hermetic unit tests).
func WithGitRunner(runner GitCommandRunner) Option {
	return func(c *Config) {
		c.GitRunner = runner
	}
}

// WithClock overrides the clock used for freshness ObservedAt timestamps.
func WithClock(now func() time.Time) Option {
	return func(c *Config) {
		c.Now = now
	}
}

// FindSymbolRequest specifies parameters for find_symbol.
type FindSymbolRequest struct {
	Symbol      string   `json:"symbol"`
	MatchMode   string   `json:"match_mode,omitempty"`
	EntityType  string   `json:"entity_type,omitempty"`
	EntityTypes []string `json:"entity_types,omitempty"`
	Language    string   `json:"language,omitempty"`
	Limit       int      `json:"limit,omitempty"`
	Offset      int      `json:"offset,omitempty"`
	Fields      []string `json:"fields,omitempty"`
	RepoID      string   `json:"repo_id,omitempty"`
}

// FindSymbolData is the canonical response payload for find_symbol.
type FindSymbolData struct {
	Store      string                    `json:"store"`
	Symbol     string                    `json:"symbol"`
	MatchMode  string                    `json:"match_mode"`
	Items      []localgraph.SymbolRecord `json:"items"`
	Count      int                       `json:"count"`
	Total      int                       `json:"total"`
	Limit      int                       `json:"limit"`
	Offset     int                       `json:"offset"`
	Truncated  bool                      `json:"truncated"`
	NextOffset *int                      `json:"next_offset,omitempty"`
}

// TraversalRequest specifies parameters for get_callers and get_callees.
type TraversalRequest struct {
	Symbol   string   `json:"symbol,omitempty"`
	EntityID string   `json:"entity_id,omitempty"`
	UID      string   `json:"uid,omitempty"`
	MaxDepth int      `json:"max_depth,omitempty"`
	Limit    int      `json:"limit,omitempty"`
	Offset   int      `json:"offset,omitempty"`
	Fields   []string `json:"fields,omitempty"`
	RepoID   string   `json:"repo_id,omitempty"`
}

// TraversalData is the canonical response payload for get_callers and get_callees.
type TraversalData struct {
	Store      string                    `json:"store"`
	Direction  string                    `json:"direction"`
	TargetUID  string                    `json:"target_uid"`
	Target     *localgraph.SymbolRecord  `json:"target,omitempty"`
	MaxDepth   int                       `json:"max_depth"`
	Items      []localgraph.TraversalHit `json:"items"`
	Count      int                       `json:"count"`
	Total      int                       `json:"total"`
	Limit      int                       `json:"limit"`
	Offset     int                       `json:"offset"`
	Truncated  bool                      `json:"truncated"`
	NextOffset *int                      `json:"next_offset,omitempty"`
}

// FindFunctionCallChainRequest specifies parameters for find_function_call_chain.
type FindFunctionCallChainRequest struct {
	Start         string   `json:"start,omitempty"`
	StartEntityID string   `json:"start_entity_id,omitempty"`
	End           string   `json:"end,omitempty"`
	EndEntityID   string   `json:"end_entity_id,omitempty"`
	MaxDepth      int      `json:"max_depth,omitempty"`
	Limit         int      `json:"limit,omitempty"`
	Offset        int      `json:"offset,omitempty"`
	Fields        []string `json:"fields,omitempty"`
	RepoID        string   `json:"repo_id,omitempty"`
	CrossRepo     bool     `json:"cross_repo,omitempty"`
	StartRepoID   string   `json:"start_repo_id,omitempty"`
	EndRepoID     string   `json:"end_repo_id,omitempty"`
}

// CallChainData is the canonical response payload for find_function_call_chain.
type CallChainData struct {
	Store      string                 `json:"store"`
	StartUID   string                 `json:"start_uid"`
	EndUID     string                 `json:"end_uid"`
	MaxDepth   int                    `json:"max_depth"`
	Chains     []localgraph.CallChain `json:"chains"`
	Count      int                    `json:"count"`
	Total      int                    `json:"total"`
	Limit      int                    `json:"limit"`
	Offset     int                    `json:"offset"`
	Truncated  bool                   `json:"truncated"`
	NextOffset *int                   `json:"next_offset,omitempty"`
}

// FindDeadCodeRequest specifies parameters for find_dead_code.
type FindDeadCodeRequest struct {
	ExcludeDecoratedWith []string `json:"exclude_decorated_with,omitempty"`
	Limit                int      `json:"limit,omitempty"`
	Offset               int      `json:"offset,omitempty"`
	Fields               []string `json:"fields,omitempty"`
	RepoID               string   `json:"repo_id,omitempty"`
}

// DeadCodeData is the canonical response payload for find_dead_code.
type DeadCodeData struct {
	Store                string                    `json:"store"`
	ExcludeDecoratedWith []string                  `json:"exclude_decorated_with,omitempty"`
	Items                []localgraph.SymbolRecord `json:"items"`
	Count                int                       `json:"count"`
	Total                int                       `json:"total"`
	Limit                int                       `json:"limit"`
	Offset               int                       `json:"offset"`
	Truncated            bool                      `json:"truncated"`
	NextOffset           *int                      `json:"next_offset,omitempty"`
}

// GetIndexStatusRequest specifies parameters for get_index_status.
type GetIndexStatusRequest struct {
	Fields []string `json:"fields,omitempty"`
}

// IndexStatusData is the canonical response payload for get_index_status.
type IndexStatusData struct {
	Store        string                     `json:"store"`
	Status       localgraph.IndexStatus     `json:"status"`
	Freshness    localgraph.FreshnessReport `json:"freshness"`
	QueryMetrics MetricsSnapshot            `json:"query_metrics"`
}

// DetectChangesRequest specifies parameters for detect_changes.
type DetectChangesRequest struct {
	BaseRef             string   `json:"base_ref,omitempty"`
	Staged              bool     `json:"staged,omitempty"`
	IncludeUntracked    bool     `json:"include_untracked,omitempty"`
	MaxDepth            int      `json:"max_depth,omitempty"`
	MaxCallersPerSymbol int      `json:"max_callers_per_symbol,omitempty"`
	Limit               int      `json:"limit,omitempty"`
	Offset              int      `json:"offset,omitempty"`
	Fields              []string `json:"fields,omitempty"`
	RepoID              string   `json:"repo_id,omitempty"`
}

// ChangedFile represents one git-diffed file and its changed line ranges.
type ChangedFile struct {
	Path   string                 `json:"path"`
	Status string                 `json:"status"`
	Ranges []localgraph.LineRange `json:"ranges"`
}

// ChangedSymbolImpact pairs one modified enclosing symbol with its callers and tests.
type ChangedSymbolImpact struct {
	Symbol           localgraph.SymbolRecord   `json:"symbol"`
	Callers          []localgraph.TraversalHit `json:"callers"`
	AffectedTests    []localgraph.TraversalHit `json:"affected_tests"`
	TotalCallers     int                       `json:"total_callers"`
	CallersTruncated bool                      `json:"callers_truncated,omitempty"`
}

// DetectChangesSummary aggregates blast-radius counts for detect_changes.
type DetectChangesSummary struct {
	ChangedFilesCount   int `json:"changed_files_count"`
	ChangedSymbolsCount int `json:"changed_symbols_count"`
	DirectCallersCount  int `json:"direct_callers_count"`
	TotalCallersCount   int `json:"total_callers_count"`
	AffectedTestsCount  int `json:"affected_tests_count"`
	ExportedTouched     int `json:"exported_touched"`
	CrossModuleCallers  int `json:"cross_module_callers"`
}

// DetectChangesData is the canonical response payload for detect_changes.
type DetectChangesData struct {
	Store          string                    `json:"store"`
	FileListTruth  string                    `json:"file_list_truth"`
	BaseRef        string                    `json:"base_ref,omitempty"`
	Staged         bool                      `json:"staged"`
	Risk           string                    `json:"risk"`
	RiskReasons    []string                  `json:"risk_reasons"`
	Summary        DetectChangesSummary      `json:"summary"`
	ChangedFiles   []ChangedFile             `json:"changed_files"`
	ChangedSymbols []ChangedSymbolImpact     `json:"changed_symbols"`
	AffectedTests  []localgraph.SymbolRecord `json:"affected_tests"`
	Count          int                       `json:"count"`
	Total          int                       `json:"total"`
	Limit          int                       `json:"limit"`
	Offset         int                       `json:"offset"`
	Truncated      bool                      `json:"truncated"`
	NextOffset     *int                      `json:"next_offset,omitempty"`
}

// RepoMapRequest specifies parameters for get_repo_map.
type RepoMapRequest struct {
	MaxHubs     int      `json:"max_hubs,omitempty"`
	MaxClusters int      `json:"max_clusters,omitempty"`
	MaxBytes    int      `json:"max_bytes,omitempty"`
	Fields      []string `json:"fields,omitempty"`
	RepoID      string   `json:"repo_id,omitempty"`
}

// RepoMapHub is a compact high-fan-in hub entry inside get_repo_map.
type RepoMapHub struct {
	UID       string `json:"uid"`
	Name      string `json:"name"`
	Qualified string `json:"qualified,omitempty"`
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	InDegree  int    `json:"in_degree"`
	OutDegree int    `json:"out_degree"`
	Language  string `json:"language,omitempty"`
	Extractor string `json:"extractor,omitempty"`
}

// RepoMapData is the canonical response payload for get_repo_map.
type RepoMapData struct {
	Store               string                     `json:"store"`
	WorktreeRoot        string                     `json:"worktree_root,omitempty"`
	FileCount           int                        `json:"file_count"`
	NodeCount           int                        `json:"node_count"`
	EdgeCount           int                        `json:"edge_count"`
	Languages           []string                   `json:"languages,omitempty"`
	Hubs                []RepoMapHub               `json:"hubs"`
	Clusters            []localgraph.ModuleCluster `json:"clusters"`
	ByteSize            int                        `json:"byte_size"`
	EstimatedTokens     int                        `json:"estimated_tokens"`
	TokenEstimateMethod string                     `json:"token_estimate_method"`
}

// ToolMetrics holds operator counters for one query tool.
type ToolMetrics struct {
	Calls           int64 `json:"calls"`
	Errors          int64 `json:"errors"`
	TotalDurationMS int64 `json:"total_duration_ms"`
	BudgetCuts      int64 `json:"budget_cuts"`
}

// MetricsSnapshot is an immutable snapshot of Service query metrics.
type MetricsSnapshot struct {
	TotalCalls      int64                  `json:"total_calls"`
	TotalErrors     int64                  `json:"total_errors"`
	TotalDurationMS int64                  `json:"total_duration_ms"`
	TotalBudgetCuts int64                  `json:"total_budget_cuts"`
	ByTool          map[string]ToolMetrics `json:"by_tool"`
}
