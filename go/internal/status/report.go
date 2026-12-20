// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/cloud"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/status/generation"
	"github.com/eshu-hq/eshu/go/internal/status/queue"
	"github.com/eshu-hq/eshu/go/internal/status/semantic"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
	"github.com/eshu-hq/eshu/go/internal/status/tfstate"
)

// RawSnapshot is the read-only substrate snapshot gathered from Postgres.
type RawSnapshot struct {
	AsOf                  time.Time
	ScopeCounts           []shared.NamedCount
	GenerationCounts      []shared.NamedCount
	ScopeActivity         ScopeActivitySnapshot
	GenerationHistory     GenerationHistorySnapshot
	GenerationTransitions []generation.TransitionSnapshot
	StageCounts           []StageStatusCount
	DomainBacklogs        []DomainBacklog
	ProducerActivity      ProducerActivitySnapshot
	QueueBlockages        []queue.Blockage
	RetryPolicies         []RetryPolicySummary
	Queue                 QueueSnapshot
	LatestQueueFailure    *queue.FailureSnapshot
	Coordinator           *CoordinatorSnapshot
	RegistryCollectors    []RegistryCollectorSnapshot
	AWSCloudScans         []cloud.AWSScanStatus
	AWSFreshness          cloud.AWSFreshnessSnapshot
	InfraInventory        InfraInventorySnapshot
	VulnerabilitySources  []collector.VulnerabilitySourceState
	SemanticExtraction    semantic.ExtractionStatus
	AnswerNarration       AnswerNarrationStatus
	// CollectorGenerationDeadLetters captures commit failures that happened
	// before normal projector/reducer queue rows existed.
	CollectorGenerationDeadLetters collector.GenerationDeadLetterSnapshot
	CollectorFactEvidence          []collector.FactEvidence
	// SupplyChainStuckPartials carries the durable per-scope pass state
	// behind the #10389 degraded reason: one entry per scope whose last
	// recorded supply-chain impact pass ended partial. Empty when no scope
	// is stuck partial or the reader did not surface the section.
	SupplyChainStuckPartials []SupplyChainStuckPartialScope
	// RepositorySelection counts the live repository selection observations
	// by state and, for not_listed rows, by upstream probe classification
	// (#8454). Empty when the reader did not surface selection evidence.
	RepositorySelection RepositorySelectionCounts
	// AWSCloudScansTruncated reports that the reader returned the configured
	// row cap instead of every AWS scan tuple.
	AWSCloudScansTruncated bool
	// AWSCloudScanLimit is the row cap used when AWSCloudScansTruncated is true.
	AWSCloudScanLimit int
	// TerraformStateLastSerials carries the most recent observed serial per
	// active state_snapshot scope, keyed by safe_locator_hash. Empty when the
	// reader does not surface tfstate evidence.
	TerraformStateLastSerials []tfstate.LocatorSerial
	// TerraformStateRecentWarnings carries up to tfstate.MaxRecentWarnings
	// warning_fact rows per safe_locator_hash so operators can see recent
	// warnings without scanning the fact stream.
	TerraformStateRecentWarnings []tfstate.LocatorWarning
	// ActiveWorkSource records whether the queue, stage, backlog, blockage,
	// and latest-failure sections came from the stored summary or the live
	// statement (#7009). Zero when the reader reports none.
	ActiveWorkSource ActiveWorkSource
	// TerraformStateSource records where TerraformStateLastSerials and
	// TerraformStateRecentWarnings came from: the stored terraform_state
	// summary row or the live statements (#7009). Zero when the reader
	// reports none or the selection skipped the Terraform-state reads.
	TerraformStateSource ActiveWorkSource
	// CoordinatorSource records where Coordinator came from: the stored
	// coordinator_snapshot row or the live workflow statements (#8828). A
	// stored row's counts are true at AsOf and its ages are advanced to the
	// read; Age is the freshness bound of the whole section. Zero when the
	// reader reports none.
	CoordinatorSource ActiveWorkSource
}

// SnapshotSelection controls which optional, expensive sections a status reader
// gathers. The index status surface excludes the fact_records-derived sections
// it never renders so it avoids full-table aggregates that dominate read time at
// repository scale.
type SnapshotSelection struct {
	// Mode selects the standard status read by default or the explicit
	// semantic-only read. A semantic-only selection cannot request other
	// optional sections.
	Mode SnapshotMode
	// IncludeCollectorFactEvidence requests RawSnapshot.CollectorFactEvidence,
	// which aggregates the active fact_records table.
	IncludeCollectorFactEvidence bool
	// IncludeRegistryCollectors requests RawSnapshot.RegistryCollectors, which
	// reads registry collector status from fact_records.
	IncludeRegistryCollectors bool
	// SkipTerraformStateEvidence omits the Terraform-only serial and warning
	// reads for callers that do not render them, including the ingester,
	// collector, readiness, operations, control-plane, freshness, governance,
	// and answer-narration status routes, runtime /metrics, and the live
	// evidence bundle. Full pipeline and index status, runtime /admin/status
	// (JSON and text), and cmd/admin-status retain these reads and their errors
	// by default.
	SkipTerraformStateEvidence bool
	// StoredActiveWorkOnly makes the active-work part of the snapshot come
	// from the stored summary row alone, never from the live statement (#7009).
	// It is for a caller that polls on a timer from every process, the runtime
	// /metrics scrape, where a live fallback herd would recreate the load the
	// stored row removes. A row that cannot be served is answered with the
	// newest row the process can decode, stale included, or the zero summary
	// when it can decode none, and ActiveWorkSource says which (with Stale true).
	// The scrape never runs the live statement while a servable stored row
	// exists, even with the stored-summary reader flag off: a flag-off
	// process serves the same stored row under the same fences (#10872).
	// With no servable row the flag-off scrape runs the live statement
	// (reason flag_off) instead of presenting zeros. The flag only decides
	// whether status routes may use the stored row.
	StoredActiveWorkOnly bool
}

// WithStoredActiveWorkOnly returns a copy of s that never runs the live
// active-work statement while a servable stored row exists, whether the
// stored-summary reader is on or off (#10872); with no servable row the
// flag-off scrape runs the live statement instead. It applies to the
// standard mode only; a semantic-only selection fails Validate.
func (s SnapshotSelection) WithStoredActiveWorkOnly() SnapshotSelection {
	s.StoredActiveWorkOnly = true
	return s
}

// WithoutTerraformStateEvidence returns a copy of s that omits the
// Terraform-state serial and warning reads and keeps every other section
// request unchanged. Use it only for callers that never read
// Report.TerraformState. It applies to the standard mode only: a semantic-only
// selection issues no Terraform statement, so the copy it returns for
// SemanticOnlySnapshotSelection fails Validate rather than widening that mode.
func (s SnapshotSelection) WithoutTerraformStateEvidence() SnapshotSelection {
	s.SkipTerraformStateEvidence = true
	return s
}

// SnapshotMode identifies the status read shape. The zero value preserves
// the standard snapshot path and its optional-section flags.
type SnapshotMode string

const (
	// SnapshotModeStandard is the existing status read with optional sections
	// controlled by SnapshotSelection's flags.
	SnapshotModeStandard SnapshotMode = ""
	// SnapshotModeSemanticOnly reads only semantic-extraction observability.
	SnapshotModeSemanticOnly SnapshotMode = "semantic_only"
)

// SemanticOnlySnapshotSelection opts a reader into the semantic-only status
// read. Its result is only suitable for semantic extraction projection.
func SemanticOnlySnapshotSelection() SnapshotSelection {
	return SnapshotSelection{Mode: SnapshotModeSemanticOnly}
}

// Validate rejects unsupported modes and contradictory section requests.
func (s SnapshotSelection) Validate() error {
	switch s.Mode {
	case SnapshotModeStandard:
		return nil
	case SnapshotModeSemanticOnly:
		if s.IncludeCollectorFactEvidence || s.IncludeRegistryCollectors || s.SkipTerraformStateEvidence || s.StoredActiveWorkOnly {
			return fmt.Errorf("semantic-only status cannot include other sections")
		}
		return nil
	default:
		return fmt.Errorf("unsupported status snapshot mode %q", s.Mode)
	}
}

// FullSnapshotSelection returns the selection that includes every optional
// section. It is the back-compatible default used by full status-report
// surfaces (CLI status, runtime admin status, pipeline status). Surfaces that
// never render Terraform-state evidence use
// FullSnapshotSelection().WithoutTerraformStateEvidence().
func FullSnapshotSelection() SnapshotSelection {
	return SnapshotSelection{
		IncludeCollectorFactEvidence: true,
		IncludeRegistryCollectors:    true,
	}
}

// Reader loads the raw status snapshot from an underlying storage backend.
type Reader interface {
	// ReadStatusSnapshot returns the full snapshot. It behaves as
	// ReadStatusSnapshotFiltered called with FullSnapshotSelection().
	ReadStatusSnapshot(context.Context, time.Time) (RawSnapshot, error)
	// ReadStatusSnapshotFiltered returns a snapshot whose optional sections are
	// gathered according to the selection. Excluded sections are left at their
	// zero value so callers that never render them avoid the underlying cost.
	ReadStatusSnapshotFiltered(context.Context, time.Time, SnapshotSelection) (RawSnapshot, error)
}

// ReadinessChecker validates the status store's core schema without loading
// the operator snapshot. It is used only by the /readyz dependency probe.
type ReadinessChecker interface {
	CheckStatusReadiness(context.Context) error
}

func checkReaderReadiness(ctx context.Context, reader Reader) error {
	checker, ok := reader.(ReadinessChecker)
	if !ok {
		return errors.New("status reader does not support readiness checks")
	}
	return checker.CheckStatusReadiness(ctx)
}

// Options controls operator-health projection behavior.
type Options struct {
	StallAfter  time.Duration
	DomainLimit int
}

// HealthSummary captures the operator-facing health verdict and reasons.
type HealthSummary struct {
	State   string   `json:"state"`
	Reasons []string `json:"reasons"`
}

// StageSummary collapses queue counts into one row per stage.
type StageSummary struct {
	Stage      string `json:"stage"`
	Pending    int    `json:"pending"`
	Claimed    int    `json:"claimed"`
	Running    int    `json:"running"`
	Retrying   int    `json:"retrying"`
	Succeeded  int    `json:"succeeded"`
	Failed     int    `json:"failed"`
	DeadLetter int    `json:"dead_letter"`
}

// RepositorySelectionCounts is the aggregate status section for the
// repository selection observations (#8454): live observation rows by
// state, and the not_listed rows by upstream probe verdict. The zero value
// (both maps empty or nil) means the reader surfaced no selection evidence
// and renders as absent.
type RepositorySelectionCounts struct {
	States          map[string]int
	Classifications map[string]int
}

// Empty reports whether no selection evidence was surfaced.
func (c RepositorySelectionCounts) Empty() bool {
	return len(c.States) == 0 && len(c.Classifications) == 0
}

// Report is the operator-facing summary rendered by CLI and future admin APIs.
type Report struct {
	AsOf                  time.Time
	Health                HealthSummary
	FlowSummaries         []FlowSummary
	Queue                 QueueSnapshot
	RetryPolicies         []RetryPolicySummary
	ScopeActivity         ScopeActivitySnapshot
	GenerationHistory     GenerationHistorySnapshot
	GenerationTransitions []generation.TransitionSnapshot
	ScopeTotals           map[string]int
	GenerationTotals      map[string]int
	// RepositorySelection counts the live repository selection observations
	// by state and, for not_listed rows, by upstream probe classification
	// (#8454). Empty when the reader did not surface selection evidence.
	RepositorySelection            RepositorySelectionCounts
	StageSummaries                 []StageSummary
	DomainBacklogs                 []DomainBacklog
	QueueBlockages                 []queue.Blockage
	LatestQueueFailure             *queue.FailureSnapshot
	Coordinator                    *CoordinatorSnapshot
	RegistryCollectors             []RegistryCollectorSnapshot
	AWSCloudScans                  []cloud.AWSScanStatus
	AWSFreshness                   cloud.AWSFreshnessSnapshot
	InfraInventory                 InfraInventorySnapshot
	VulnerabilitySources           []collector.VulnerabilitySourceState
	SemanticExtraction             semantic.ExtractionStatus
	AnswerNarration                AnswerNarrationStatus
	CollectorGenerationDeadLetters collector.GenerationDeadLetterSnapshot
	CollectorFactEvidence          []collector.FactEvidence
	// SupplyChainStuckPartials projects RawSnapshot.SupplyChainStuckPartials
	// unchanged: the drilldown behind the degraded reason, empty when no
	// scope is stuck partial.
	SupplyChainStuckPartials []SupplyChainStuckPartialScope
	AWSCloudScansTruncated   bool
	AWSCloudScanLimit        int
	// DomainBacklogsTruncated reports that more non-empty materialization
	// domains existed than DomainBacklogsLimit, so DomainBacklogs holds only
	// the top DomainBacklogsLimit rows by outstanding work (topDomainBacklogs,
	// status.go). Consumers that snapshot DomainBacklogs into a portable
	// artifact -- such as the live evidence bundle route (#4045) -- MUST
	// surface this flag rather than let a capped list read as complete.
	DomainBacklogsTruncated bool
	// DomainBacklogsLimit is the opts.DomainLimit cap actually applied when
	// DomainBacklogsTruncated is true.
	DomainBacklogsLimit int
	// TerraformState carries the operator-facing tfstate admin status section
	// derived from RawSnapshot.TerraformStateLastSerials and
	// RawSnapshot.TerraformStateRecentWarnings. Empty when the reader did not
	// surface tfstate evidence.
	TerraformState tfstate.Report
	// ActiveWorkSource carries RawSnapshot.ActiveWorkSource through unchanged.
	ActiveWorkSource ActiveWorkSource
	// TerraformStateSource carries RawSnapshot.TerraformStateSource through
	// unchanged.
	TerraformStateSource ActiveWorkSource
	// CoordinatorSource carries RawSnapshot.CoordinatorSource through unchanged.
	CoordinatorSource ActiveWorkSource
}

// DefaultOptions returns the baseline operator heuristics for this first live
// status surface.
func DefaultOptions() Options {
	return Options{
		StallAfter:  10 * time.Minute,
		DomainLimit: 5,
	}
}

// InfraInventorySnapshot describes the infra read model (#6793): whether
// unscoped infra aggregate reads use the Postgres table, and if not, why.
// State is one of not_installed, fenced, or ready (see
// storage/postgres/infra/inventory.FenceState; backfilling is legacy after
// #12922 retired the one-shot backfill). Reported is false when the reader did
// not produce the snapshot.
type InfraInventorySnapshot struct {
	Reported       bool
	State          string
	MarkerPresent  bool
	DirtyRepos     int64
	OldestDirtyAge time.Duration
}

type infraInventoryJSON struct {
	State                 string  `json:"state"`
	MarkerPresent         bool    `json:"marker_present"`
	DirtyRepos            int64   `json:"dirty_repos"`
	OldestDirtyAge        string  `json:"oldest_dirty_age"`
	OldestDirtyAgeSeconds float64 `json:"oldest_dirty_age_seconds"`
	// GraphReason explains, when the state is not ready, why unscoped infra
	// aggregate reads are served from the graph.
	GraphReason string `json:"reads_served_from_graph_because,omitempty"`
}

// infraInventoryGraphReasons maps each non-ready state to its explanation.
var infraInventoryGraphReasons = map[string]string{
	"not_installed": "migration 109 is not applied",
	"backfilling":   "the read model backfill has not finished",
	"fenced": "a content write from a session without the derive-aware writer setting (an older binary, " +
		"manual SQL, or a pooler that dropped the setting) left fence marks the reducer has not repaired yet",
}

func cloneInfraInventorySnapshot(snapshot InfraInventorySnapshot) InfraInventorySnapshot {
	snapshot.OldestDirtyAge = shared.NonNegativeDuration(snapshot.OldestDirtyAge)
	return snapshot
}

func renderInfraInventoryLines(snapshot InfraInventorySnapshot) []string {
	if !snapshot.Reported {
		return nil
	}
	return []string{fmt.Sprintf("Infra read model: state=%s dirty_repos=%d oldest_dirty=%s",
		snapshot.State, snapshot.DirtyRepos, snapshot.OldestDirtyAge)}
}

func infraInventoryJSONFromReport(snapshot InfraInventorySnapshot) *infraInventoryJSON {
	if !snapshot.Reported {
		return nil
	}
	return &infraInventoryJSON{
		State:                 snapshot.State,
		MarkerPresent:         snapshot.MarkerPresent,
		DirtyRepos:            snapshot.DirtyRepos,
		OldestDirtyAge:        snapshot.OldestDirtyAge.String(),
		OldestDirtyAgeSeconds: snapshot.OldestDirtyAge.Seconds(),
		GraphReason:           infraInventoryGraphReasons[snapshot.State],
	}
}
