// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workflow

import (
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

// CollectorMode describes how one collector instance is expected to run.
type CollectorMode string

const (
	CollectorModeContinuous CollectorMode = "continuous"
	CollectorModeScheduled  CollectorMode = "scheduled"
	CollectorModeManual     CollectorMode = "manual"
)

// Validate checks that the collector mode is known.
func (m CollectorMode) Validate() error {
	switch m {
	case CollectorModeContinuous, CollectorModeScheduled, CollectorModeManual:
		return nil
	default:
		return fmt.Errorf("unknown collector mode %q", m)
	}
}

// TriggerKind identifies why a workflow run was created.
type TriggerKind string

const (
	TriggerKindBootstrap        TriggerKind = "bootstrap"
	TriggerKindSchedule         TriggerKind = "schedule"
	TriggerKindWebhook          TriggerKind = "webhook"
	TriggerKindReplay           TriggerKind = "replay"
	TriggerKindOperatorRecovery TriggerKind = "operator_recovery"
)

// Validate checks that the trigger kind is known.
func (k TriggerKind) Validate() error {
	switch k {
	case TriggerKindBootstrap, TriggerKindSchedule, TriggerKindWebhook, TriggerKindReplay, TriggerKindOperatorRecovery:
		return nil
	default:
		return fmt.Errorf("unknown workflow trigger kind %q", k)
	}
}

// RunStatus describes layered workflow completion.
type RunStatus string

const (
	RunStatusCollectionPending  RunStatus = "collection_pending"
	RunStatusCollectionActive   RunStatus = "collection_active"
	RunStatusCollectionComplete RunStatus = "collection_complete"
	RunStatusReducerConverging  RunStatus = "reducer_converging"
	RunStatusComplete           RunStatus = "complete"
	RunStatusFailed             RunStatus = "failed"
)

// Validate checks that the workflow status is known.
func (s RunStatus) Validate() error {
	switch s {
	case RunStatusCollectionPending, RunStatusCollectionActive, RunStatusCollectionComplete, RunStatusReducerConverging, RunStatusComplete, RunStatusFailed:
		return nil
	default:
		return fmt.Errorf("unknown workflow run status %q", s)
	}
}

// WorkItemStatus describes the durable lifecycle of one bounded collector slice.
type WorkItemStatus string

const (
	WorkItemStatusPending         WorkItemStatus = "pending"
	WorkItemStatusClaimed         WorkItemStatus = "claimed"
	WorkItemStatusCompleted       WorkItemStatus = "completed"
	WorkItemStatusFailedRetryable WorkItemStatus = "failed_retryable"
	WorkItemStatusFailedTerminal  WorkItemStatus = "failed_terminal"
	WorkItemStatusExpired         WorkItemStatus = "expired"
)

// Validate checks that the work-item status is known.
func (s WorkItemStatus) Validate() error {
	switch s {
	case WorkItemStatusPending, WorkItemStatusClaimed, WorkItemStatusCompleted, WorkItemStatusFailedRetryable, WorkItemStatusFailedTerminal, WorkItemStatusExpired:
		return nil
	default:
		return fmt.Errorf("unknown workflow work-item status %q", s)
	}
}

// ClaimStatus describes the lifecycle of one ownership epoch.
type ClaimStatus string

const (
	ClaimStatusActive          ClaimStatus = "active"
	ClaimStatusCompleted       ClaimStatus = "completed"
	ClaimStatusFailedRetryable ClaimStatus = "failed_retryable"
	ClaimStatusFailedTerminal  ClaimStatus = "failed_terminal"
	ClaimStatusExpired         ClaimStatus = "expired"
	ClaimStatusReleased        ClaimStatus = "released"
)

// Validate checks that the claim status is known.
func (s ClaimStatus) Validate() error {
	switch s {
	case ClaimStatusActive, ClaimStatusCompleted, ClaimStatusFailedRetryable, ClaimStatusFailedTerminal, ClaimStatusExpired, ClaimStatusReleased:
		return nil
	default:
		return fmt.Errorf("unknown workflow claim status %q", s)
	}
}

// Run is the durable root record for one workflow execution.
type Run struct {
	RunID              string
	TriggerKind        TriggerKind
	Status             RunStatus
	RequestedScopeSet  string
	RequestedCollector string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	FinishedAt         time.Time
}

// Validate checks that the run carries the minimum durable identity.
func (r Run) Validate() error {
	if err := validateIdentifier("run_id", r.RunID); err != nil {
		return err
	}
	if err := r.TriggerKind.Validate(); err != nil {
		return err
	}
	if err := r.Status.Validate(); err != nil {
		return err
	}
	if err := validateTime("created_at", r.CreatedAt); err != nil {
		return err
	}
	if err := validateTime("updated_at", r.UpdatedAt); err != nil {
		return err
	}
	if r.UpdatedAt.Before(r.CreatedAt) {
		return fmt.Errorf("updated_at must not be before created_at")
	}
	if !r.FinishedAt.IsZero() && r.FinishedAt.Before(r.CreatedAt) {
		return fmt.Errorf("finished_at must not be before created_at")
	}
	return nil
}

// WorkItem is the durable unit claimed by one collector instance.
type WorkItem struct {
	WorkItemID          string
	RunID               string
	CollectorKind       scope.CollectorKind
	CollectorInstanceID string
	SourceSystem        string
	ScopeID             string
	TenantID            string
	WorkspaceID         string
	SubjectClass        string
	PolicyRevisionHash  string
	AcceptanceUnitID    string
	SourceRunID         string
	GenerationID        string
	FairnessKey         string
	// ClaimPriority orders claims across target classes before any
	// round-robin rotation: lower claims first. It carries the scheduler's
	// target-class rank (see schedule.TargetClassRank), replacing the
	// microsecond spacing inside created_at that used to encode priority.
	ClaimPriority int
	// ClaimEcosystem is the operator-facing ecosystem label for the work
	// item (package registry ecosystem, vulnerability source ecosystem).
	// It retires the positional SPLIT_PART(fairness_key, ':', 4) parse the
	// registry status surface used to read.
	ClaimEcosystem      string
	Status              WorkItemStatus
	AttemptCount        int
	CurrentClaimID      string
	CurrentFencingToken int64
	CurrentOwnerID      string
	LeaseExpiresAt      time.Time
	VisibleAt           time.Time
	LastClaimedAt       time.Time
	LastCompletedAt     time.Time
	LastFailureClass    string
	LastFailureMessage  string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// OwnedPackageDependencyTarget is one active dependency declaration that can
// bound package-registry or vulnerability-intelligence collector planning.
type OwnedPackageDependencyTarget struct {
	Ecosystem      string
	PackageName    string
	Version        string
	Lockfile       bool
	RepositoryID   string
	FactID         string
	SourceLocation string
	// KeyHashLow24 is the low 24 bits of the reader's sha256 slot key
	// (ecosystem|package|version, #9422) the statement already computes to
	// place the target in its hash slot. The vulnerability planner groups
	// slot scopes (#9432) on it directly and never rehashes in Go, so the
	// two cannot drift. Zero when the target did not come from the reader;
	// it then plans into virtual slot 0 deterministically.
	KeyHashLow24 uint32
	// SBTCrossVersion is the row's sbt_cross_version label and
	// SBTBinaryArtifact is its sbt_binary_artifact coordinate. Both are
	// sbt-only: the vulnerability derivation maps sbt rows onto Maven OSV
	// targets through the same cross-version rule the reducer join uses
	// (see packageidentity.ManifestConsumptionKeys). Other ecosystems leave
	// both blank.
	SBTCrossVersion   string
	SBTBinaryArtifact string
}

// OwnedPackageDependencyTargetFilter bounds active dependency target reads.
type OwnedPackageDependencyTargetFilter struct {
	Ecosystems []string
	// Limit is the read limit: the most rows one read returns. Callers pass
	// the target limit plus the one lookahead row.
	Limit int
	// TargetLimit is the configured target limit L that sizes the hash slots
	// ([OwnedPackageTargetSlotCount]). Zero or less means one slot: the read
	// takes the first Limit targets of the whole set (single_pass).
	TargetLimit     int
	VersionSpecific bool
	// RotationBucket is the truncated-clock bucket of the reconcile window.
	// The read selects slot RotationBucket mod P; single_pass passes 0.
	RotationBucket int64
	// SlotProgress opts the read into progress-ordered virtual-slot selection
	// (#9776). The zero value keeps the clock slot, the rollback state.
	SlotProgress vulnconfig.OwnedTargetSlotSelector
	// ExpandPackageManagerAliases makes the read select every raw
	// package_manager alias of each requested ecosystem (for example gradle
	// for maven) and report them under the canonical ecosystem name. The zero
	// value keeps the raw package_manager match.
	ExpandPackageManagerAliases bool
	// IncludeSBTOwnedTargets makes a maven read also select raw sbt rows,
	// reported under the sbt ecosystem with their sbt_cross_version and
	// sbt_binary_artifact columns, so the vulnerability derivation can map
	// them onto Maven OSV targets through the cross-version rule (#9313).
	// The zero value selects no sbt rows: package-registry callers leave it
	// off and keep the base alias selection.
	IncludeSBTOwnedTargets bool
}

// OSPackageAdvisoryTarget is one active installed OS package fact that can
// bound advisory target planning when vendor source and exact installed
// version evidence are present.
type OSPackageAdvisoryTarget struct {
	Ecosystem            string
	PackageName          string
	InstalledVersion     string
	PackageManager       string
	VendorAdvisorySource string
	RepositoryClass      string
	PURL                 string
	// SourcePackage is the installed database's Source field verbatim (the
	// source package the binary was built from, for example "openssl" for
	// "libssl3"). Empty when the fact carries no source_package key.
	// A cross-scope consumer reconstructs it into the envelope payload so
	// the reducer's source-key join sees the same value the SQL narrowed
	// read indexed on; the coordinator's planning consumer keeps its own
	// source-name query derivation.
	SourcePackage string
	FactID        string
	ScopeID       string
	// GenerationID is the source fact's generation, additive alongside ScopeID
	// so a cross-scope consumer (the reducer's supply-chain-impact evidence
	// pipeline, go/internal/reducer/supplychain/evaluate/os_package_advisory_load.go)
	// can reconstruct a vulnerability.os_package envelope that keys the
	// scanner-analysis-scope join (ScopeID+GenerationID) exactly like a
	// natively loaded fact. The coordinator's planning consumer ignores it.
	GenerationID string
	// Distro, DistroVersion, and Arch are additive alongside Ecosystem (which
	// only carries the merged vendor_advisory_source-or-distro value) so a
	// cross-scope consumer can reconstruct a vulnerability.os_package envelope
	// satisfying that fact kind's required-field decode contract (distro,
	// distro_version, package_manager, name, arch, installed_version_raw; see
	// sdk/go/factschema/vulnerability/v1/os_package.go). The coordinator's
	// planning consumer ignores them.
	Distro        string
	DistroVersion string
	Arch          string
}

// OSPackageAdvisoryTargetFilter bounds active installed OS package target reads.
type OSPackageAdvisoryTargetFilter struct {
	Ecosystems     []string
	Limit          int
	RotationOffset int64
}

// SBOMComponentAdvisoryTarget is one active attached SBOM component fact that
// can bound advisory target planning when package source, subject attachment,
// and exact version evidence are present.
type SBOMComponentAdvisoryTarget struct {
	Ecosystem     string
	PackageName   string
	Version       string
	PURL          string
	DocumentID    string
	SubjectDigest string
	FactID        string
}

// SBOMComponentAdvisoryTargetFilter bounds active SBOM component target reads.
type SBOMComponentAdvisoryTargetFilter struct {
	Ecosystems     []string
	Limit          int
	RotationOffset int64
}

// Validate checks that the work item has durable identity and lifecycle shape.
func (w WorkItem) Validate() error {
	if err := validateIdentifier("work_item_id", w.WorkItemID); err != nil {
		return err
	}
	if err := validateIdentifier("run_id", w.RunID); err != nil {
		return err
	}
	if err := validateIdentifier("collector_kind", string(w.CollectorKind)); err != nil {
		return err
	}
	if err := validateIdentifier("collector_instance_id", w.CollectorInstanceID); err != nil {
		return err
	}
	if err := validateIdentifier("source_system", w.SourceSystem); err != nil {
		return err
	}
	if err := validateIdentifier("scope_id", w.ScopeID); err != nil {
		return err
	}
	if err := validateTenantBoundary(w); err != nil {
		return err
	}
	if err := validateIdentifier("acceptance_unit_id", w.AcceptanceUnitID); err != nil {
		return err
	}
	if err := validateIdentifier("source_run_id", w.SourceRunID); err != nil {
		return err
	}
	if err := validateIdentifier("generation_id", w.GenerationID); err != nil {
		return err
	}
	if err := w.Status.Validate(); err != nil {
		return err
	}
	if w.AttemptCount < 0 {
		return fmt.Errorf("attempt_count must not be negative")
	}
	if w.CurrentFencingToken < 0 {
		return fmt.Errorf("current_fencing_token must not be negative")
	}
	if err := validateTime("created_at", w.CreatedAt); err != nil {
		return err
	}
	if err := validateTime("updated_at", w.UpdatedAt); err != nil {
		return err
	}
	if w.UpdatedAt.Before(w.CreatedAt) {
		return fmt.Errorf("updated_at must not be before created_at")
	}
	return nil
}

func validateTenantBoundary(w WorkItem) error {
	values := []string{
		w.TenantID,
		w.WorkspaceID,
		w.SubjectClass,
		w.PolicyRevisionHash,
	}
	present := 0
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			present++
		}
	}
	if present == 0 {
		return nil
	}
	if present != len(values) {
		return fmt.Errorf("tenant_id, workspace_id, subject_class, and policy_revision_hash must be set together")
	}
	return nil
}

// Claim is one durable ownership epoch for a workflow work item.
type Claim struct {
	ClaimID        string
	WorkItemID     string
	FencingToken   int64
	OwnerID        string
	Status         ClaimStatus
	ClaimedAt      time.Time
	HeartbeatAt    time.Time
	LeaseExpiresAt time.Time
	FinishedAt     time.Time
	FailureClass   string
	FailureMessage string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Validate checks that the claim carries durable ownership identity.
func (c Claim) Validate() error {
	if err := validateIdentifier("claim_id", c.ClaimID); err != nil {
		return err
	}
	if err := validateIdentifier("work_item_id", c.WorkItemID); err != nil {
		return err
	}
	if c.FencingToken <= 0 {
		return fmt.Errorf("fencing_token must be positive")
	}
	if err := validateIdentifier("owner_id", c.OwnerID); err != nil {
		return err
	}
	if err := c.Status.Validate(); err != nil {
		return err
	}
	if err := validateTime("claimed_at", c.ClaimedAt); err != nil {
		return err
	}
	if err := validateTime("heartbeat_at", c.HeartbeatAt); err != nil {
		return err
	}
	if err := validateTime("lease_expires_at", c.LeaseExpiresAt); err != nil {
		return err
	}
	if err := validateTime("created_at", c.CreatedAt); err != nil {
		return err
	}
	if err := validateTime("updated_at", c.UpdatedAt); err != nil {
		return err
	}
	if c.HeartbeatAt.Before(c.ClaimedAt) {
		return fmt.Errorf("heartbeat_at must not be before claimed_at")
	}
	if c.LeaseExpiresAt.Before(c.HeartbeatAt) {
		return fmt.Errorf("lease_expires_at must not be before heartbeat_at")
	}
	if c.UpdatedAt.Before(c.CreatedAt) {
		return fmt.Errorf("updated_at must not be before created_at")
	}
	if !c.FinishedAt.IsZero() && c.FinishedAt.Before(c.ClaimedAt) {
		return fmt.Errorf("finished_at must not be before claimed_at")
	}
	return nil
}

func validateIdentifier(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s must not be blank", field)
	}
	return nil
}

func validateTime(field string, value time.Time) error {
	if value.IsZero() {
		return fmt.Errorf("%s must not be zero", field)
	}
	return nil
}
