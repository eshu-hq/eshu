// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/githost/fscopy"
	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// FilesystemSyncSelection aliases fscopy.SyncSelection for host selectors.
type FilesystemSyncSelection = fscopy.SyncSelection

// RepositorySelector selects the repositories for one collector cycle.
type RepositorySelector interface {
	SelectRepositories(context.Context) (SelectionBatch, error)
}

// SatelliteStreamer is the pure-Go streaming boundary to eshu-collector-git-satellite.
type SatelliteStreamer interface {
	VerifyReadiness(context.Context) (gitsatellite.VersionInfo, error)
	StreamRepository(context.Context, gitsatellite.CollectRequest) (collector.CollectedGeneration, error)
}

// PathGlobRule pairs an ignored path glob with its bounded skip reason.
type PathGlobRule struct {
	Pattern string
	Reason  string
}

// DiscoveryOptions carries operator-supplied discovery path-glob overlays
// forwarded to the Git satellite over stdin Request.Config.
type DiscoveryOptions struct {
	IgnoredPathGlobs   []PathGlobRule
	PreservedPathGlobs []string
}

// SnapshotSCIPConfig captures the SCIP runtime contract forwarded to the Git
// satellite and folded into pre-parse identities.
type SnapshotSCIPConfig struct {
	Enabled       bool
	Languages     []string
	Workers       int
	ArtifactPaths []string
}

// SatelliteOptions carries the per-snapshot options forwarded to the Git
// satellite and folded into host pre-parse identities.
type SatelliteOptions struct {
	BinaryPath       string
	ReposDir         string
	SCIP             SnapshotSCIPConfig
	GoTypesEnabled   *bool
	ParseWorkers     int
	DiscoveryOptions DiscoveryOptions
	EmitDataflow     bool
	GitlabHost       string
}

// SelectionBatch is one narrowed repository-selection batch for Go-owned host
// orchestration.
type SelectionBatch struct {
	ObservedAt   time.Time
	Repositories []SelectedRepository
}

// SelectedRepository is one repository chosen for the current collector cycle.
type SelectedRepository struct {
	RepoPath                string       `json:"repo_path"`
	GitTreePath             string       `json:"git_tree_path,omitempty"`
	RemoteURL               string       `json:"remote_url"`
	IsDependency            bool         `json:"is_dependency"`
	DisplayName             string       `json:"display_name"`
	Language                string       `json:"language"`
	FileTargets             []string     `json:"file_targets"`
	GitRefs                 []GitRef     `json:"git_refs,omitempty"`
	Delta                   bool         `json:"delta,omitempty"`
	DeltaIncremental        bool         `json:"delta_incremental,omitempty"`
	DeletedRelativePaths    []string     `json:"deleted_relative_paths,omitempty"`
	DeltaBaselineCommitSHA  string       `json:"delta_baseline_commit_sha,omitempty"`
	DeltaUnionBaseCommitSHA string       `json:"delta_union_base_commit_sha,omitempty"`
	Reconcile               bool         `json:"reconcile,omitempty"`
	ReconcileReason         string       `json:"reconcile_reason,omitempty"`
	DefaultBranchChanged    bool         `json:"default_branch_changed,omitempty"`
	SourceCommitSHA         string       `json:"source_commit_sha,omitempty"`
	PreparseIdentity        string       `json:"preparse_identity,omitempty"`
	Ref                     string       `json:"ref,omitempty"`
	CommitFSManifest        func() error `json:"-"`
}

// GitSource coordinates repository discovery, two-lane scheduling, readiness
// verification, and streaming collection via eshu-collector-git-satellite.
type GitSource struct {
	Component              string
	Selector               RepositorySelector
	Satellite              SatelliteStreamer
	SnapshotOptions        SatelliteOptions
	Tracer                 trace.Tracer
	Instruments            *telemetry.Instruments
	Logger                 *slog.Logger
	SnapshotWorkers        int
	LargeRepoThreshold     int
	LargeRepoMaxConcurrent int
	StreamBuffer           int

	readinessMu sync.Mutex
	readyInfo   gitsatellite.VersionInfo
	readyOK     bool

	stream    chan collector.CollectedGeneration
	streamErr error
	started   bool
}
