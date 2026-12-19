// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import "time"

// Fence orders writes for one row key (#12769). Token is the fact's lease
// fencing token, which is monotonic only within one generation's work item:
// it restarts at 1 for every new generation. So the order depends on whether
// the two writes share a generation:
//
//   - Same GenerationID: the higher Token wins, then the later ObservedAt. A
//     generation's own lease retry outranks its stale lease even under clock
//     skew.
//   - Different GenerationID: the later ObservedAt wins, then the higher
//     Token, then the bytewise greater GenerationID. A newer generation on
//     its first lease outranks an older generation that retried, and a late
//     retry of the older generation never regresses the newer one. The
//     GenerationID tie-break makes the cross-generation order antisymmetric:
//     of two generations with the same (ObservedAt, Token), exactly one wins
//     in either arrival order, so the row never flaps between them.
//
// An empty GenerationID means the write's own generation; the store fills it
// from the write before it compares or binds the fence.
type Fence struct {
	GenerationID string
	Token        int64
	ObservedAt   time.Time
}

// newerOrEqual reports whether f outranks or equals other under the
// generation-aware fencing rule.
func (f Fence) newerOrEqual(other Fence) bool {
	if f.GenerationID == other.GenerationID {
		if f.Token != other.Token {
			return f.Token > other.Token
		}
		return !f.ObservedAt.Before(other.ObservedAt)
	}
	return f.crossGenerationAfter(other)
}

// After reports whether f strictly outranks other under the
// generation-aware fencing rule.
func (f Fence) After(other Fence) bool {
	if f.GenerationID == other.GenerationID {
		return !other.newerOrEqual(f)
	}
	return f.crossGenerationAfter(other)
}

// crossGenerationAfter orders fences of two different generations: the
// later ObservedAt, then the higher Token, then the bytewise greater
// GenerationID. The generations differ, so the fences are never equal and
// exactly one of f and other wins.
func (f Fence) crossGenerationAfter(other Fence) bool {
	if !f.ObservedAt.Equal(other.ObservedAt) {
		return f.ObservedAt.After(other.ObservedAt)
	}
	if f.Token != other.Token {
		return f.Token > other.Token
	}
	return f.GenerationID > other.GenerationID
}

// orGeneration returns f with an empty GenerationID set to generationID,
// the generation of the write that carries it.
func (f Fence) orGeneration(generationID string) Fence {
	if f.GenerationID == "" {
		f.GenerationID = generationID
	}
	return f
}

// SBOMComponent is one sbom_components_current row.
type SBOMComponent struct {
	Fence
	DocumentID      string
	ComponentKey    string
	FactID          string
	ComponentID     string
	PURL            string
	PackageName     string
	Ecosystem       string
	Version         string
	Licenses        []string
	PackageID       string
	CPE             string
	ComponentType   string
	DependencyScope string
	SupplierName    string
	SubjectDigest   string
	RepositoryIDs   []string
	WorkloadIDs     []string
}

// SBOMComponentDeletion is positive evidence (a tombstoned sbom.component
// fact) that one component left its document.
type SBOMComponentDeletion struct {
	Fence
	DocumentID   string
	ComponentKey string
}

// SBOMDocumentReplace marks a document whose component set the write fully
// replaces: stored components of that document absent from the write and
// strictly older than Fence are pruned. A projector lists a document only
// when every one of its component facts decoded.
type SBOMDocumentReplace struct {
	Fence
	DocumentID string
}

// SBOMComponentWrite is one scope generation's projection into
// sbom_components_current.
type SBOMComponentWrite struct {
	ScopeID      string
	GenerationID string
	Components   []SBOMComponent
	Deletions    []SBOMComponentDeletion
	Documents    []SBOMDocumentReplace
}

// Alert kinds stored in security_scanning_alerts_current.alert_kind.
const (
	AlertKindCodeScanning   = "code_scanning"
	AlertKindSecretScanning = "secret_scanning"
)

// ScanningAlert is one security_scanning_alerts_current row. It is metadata
// only: no field may carry a raw secret value, a matched snippet, a SARIF
// message, or a free-text comment.
type ScanningAlert struct {
	Fence
	AlertKind              string
	Provider               string
	RepositoryID           string
	AlertKey               string
	FactID                 string
	ProviderRepositoryID   string
	RepositoryName         string
	ProviderAlertID        string
	ProviderAlertNumber    *int64
	State                  string
	Severity               string
	RuleID                 string
	RuleName               string
	RuleSeverity           string
	CWEs                   []string
	ToolName               string
	ToolVersion            string
	Category               string
	DismissedReason        string
	SecretType             string
	SecretTypeDisplayName  string
	Validity               string
	Resolution             string
	PushProtectionBypassed *bool
	PubliclyLeaked         *bool
	MultiRepo              *bool
	LocationType           string
	FilePath               string
	StartLine              *int64
	EndLine                *int64
	CommitSHA              string
	Ref                    string
	SourceURL              string
	ProviderCreatedAt      *time.Time
	ProviderUpdatedAt      *time.Time
	ClosedAt               *time.Time
	// SupersededRepositoryID is the pre-canonicalization repository_id the
	// alert was keyed by before the reducer resolved it to RepositoryID
	// (#12784), or "" when the fact already carried RepositoryID. It is not
	// stored: when set and distinct from RepositoryID, the write deletes the
	// alert's row under this alias key in the same transaction, under the
	// generation-aware fence, so an alert projected before canonicalization
	// never survives as a duplicate row.
	SupersededRepositoryID string
}

// ScanningAlertKey identifies one security_scanning_alerts_current row inside
// a scope.
type ScanningAlertKey struct {
	AlertKind    string
	Provider     string
	RepositoryID string
	AlertKey     string
}

// ScanningAlertDeletion is positive evidence (a tombstoned alert fact) that
// one alert no longer exists.
type ScanningAlertDeletion struct {
	Fence
	ScanningAlertKey
	// SupersededRepositoryID is the tombstoned fact's pre-canonicalization
	// repository_id (see [ScanningAlert.SupersededRepositoryID]). When set
	// and distinct from RepositoryID, the deletion also removes the alert's
	// row under that alias key, under the same fence.
	SupersededRepositoryID string
}

// ScanningAlertWrite is one scope generation's projection into
// security_scanning_alerts_current.
type ScanningAlertWrite struct {
	ScopeID      string
	GenerationID string
	Alerts       []ScanningAlert
	Deletions    []ScanningAlertDeletion
	// Coverage carries the generation's collection-coverage state per
	// (alert_kind, provider), persisted to
	// security_scanning_alert_coverage_current in the same transaction.
	// An empty list is an unstamped legacy write: nothing is persisted and
	// nothing is swept.
	Coverage []ScanningAlertCoverage
}

// Collection coverage states stamped by collectors and persisted in
// security_scanning_alert_coverage_current.coverage_state. They mirror the
// factschema RepositoryAlert collection_coverage_state vocabulary verbatim.
const (
	CoverageStateComplete   = "complete"
	CoverageStateIncomplete = "incomplete"
)

// ScanningAlertCoverage is one (alert_kind, provider) collection-coverage
// verdict for a scope generation (#12785). It is the explicit signal the
// stale-row sweep fails closed on: State must be CoverageStateComplete with
// no truncation and no incomplete reasons, WholeGeneration must assert the
// verdict covers the whole generation rather than one reducer partition's
// slice of it, and QuarantineCount must be zero. Any other shape persists
// its stamped state (when State is non-empty) but never sweeps.
type ScanningAlertCoverage struct {
	Fence
	AlertKind string
	Provider  string
	// State is CoverageStateComplete, CoverageStateIncomplete, or "" for an
	// unstamped legacy generation. Unstamped entries persist nothing.
	State             string
	Truncated         bool
	PagesFetched      *int64
	StateFilter       string
	IncompleteReasons []string
	SourceFreshness   string
	WholeGeneration   bool
	QuarantineCount   int
}

// sweepEligible reports whether c proves a complete whole-generation
// collection with zero quarantined facts. It is deliberately strict: a
// page cap reported only through Truncated or IncompleteReasons on an
// otherwise "complete" stamp still fails closed.
func (c ScanningAlertCoverage) sweepEligible() bool {
	return c.State == CoverageStateComplete &&
		!c.Truncated &&
		len(c.IncompleteReasons) == 0 &&
		c.WholeGeneration &&
		c.QuarantineCount == 0 &&
		c.Provider != ""
}

// CICDRun is one cicd_runs_current row.
type CICDRun struct {
	Fence
	Provider             string
	RunID                string
	RunAttempt           string
	FactID               string
	RunNumber            string
	RepositoryID         string
	ProviderRepositoryID string
	WorkflowName         string
	WorkflowID           string
	WorkflowPath         string
	Event                string
	Status               string
	Result               string
	Branch               string
	CommitSHA            string
	Environment          string
	Actor                string
	TriggeringActor      string
	URL                  string
	StartedAt            *time.Time
	ProviderUpdatedAt    *time.Time
}

// CICDRunDeletion is positive evidence (a tombstoned ci.run fact) that one run
// attempt no longer exists.
type CICDRunDeletion struct {
	Fence
	Provider   string
	RunID      string
	RunAttempt string
}

// CICDDeployment is one cicd_deployments_current row.
type CICDDeployment struct {
	Fence
	Provider              string
	DeploymentID          string
	FactID                string
	RepositoryID          string
	Environment           string
	OriginalEnvironment   string
	CommitSHA             string
	Branch                string
	Task                  string
	Status                string
	StatusID              string
	ProductionEnvironment *bool
	TransientEnvironment  *bool
	EnvironmentURL        string
	LogURL                string
	ProviderCreatedAt     *time.Time
	ProviderUpdatedAt     *time.Time
}

// CICDDeploymentDeletion is positive evidence (a tombstoned
// ci.deployment_event fact) that one deployment no longer exists.
type CICDDeploymentDeletion struct {
	Fence
	Provider     string
	DeploymentID string
}

// CICDWrite is one scope generation's projection into cicd_runs_current and
// cicd_deployments_current. Both tables commit in one transaction.
type CICDWrite struct {
	ScopeID             string
	GenerationID        string
	Runs                []CICDRun
	RunDeletions        []CICDRunDeletion
	Deployments         []CICDDeployment
	DeploymentDeletions []CICDDeploymentDeletion
}

// TableResult reports what one write changed in one table.
type TableResult struct {
	// Upserted counts rows inserted or updated.
	Upserted int64
	// StaleSkipped counts rows whose stored row outranked them under the
	// generation-aware fencing rule (or, when the write is Superseded, every
	// row of the write), so the upsert left the stored row unchanged.
	StaleSkipped int64
	// Deleted counts rows removed by tombstone deletions.
	Deleted int64
	// Pruned counts rows removed because a replaced document no longer lists
	// them (sbom_components_current), or superseded alias rows an alert
	// stored before its repository_id was canonicalized
	// (security_scanning_alerts_current, #12784).
	Pruned int64
	// Swept counts security_scanning_alerts_current rows removed by the
	// proven-complete whole-generation sweep (#12785): canonical rows of
	// superseded generations the complete collection no longer lists.
	Swept int64
	// LegacyRetained counts superseded-generation rows the sweep proved
	// out of window but deliberately kept because their repository_id was
	// never canonicalized (#12784/#12785). They stay until a re-emitted
	// alert resolves them; the count makes the retention visible instead
	// of silent.
	LegacyRetained int64
}

// WriteResult reports what one write changed.
type WriteResult struct {
	// Tables maps table name to its outcome counts.
	Tables map[string]TableResult
	// Superseded reports that another generation was active for the scope
	// when the scope lock was taken, so the write changed nothing.
	Superseded bool
}

// Table names reported in WriteResult.Tables.
const (
	TableSBOMComponents         = "sbom_components_current"
	TableSecurityScanningAlerts = "security_scanning_alerts_current"
	// TableSecurityScanningAlertCoverage is the coverage table a scanning
	// alert write also reports in WriteResult.Tables when it persisted at
	// least one stamped coverage row.
	TableSecurityScanningAlertCoverage = "security_scanning_alert_coverage_current"
	TableCICDRuns                      = "cicd_runs_current"
	TableCICDDeployments               = "cicd_deployments_current"
)
