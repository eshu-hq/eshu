// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"errors"
	"time"
)

const (
	// DefaultQueryLimit is applied when a filter omits or passes a non-positive Limit.
	DefaultQueryLimit = 100
	// MaxQueryLimit caps every bounded read method against unbounded scans.
	MaxQueryLimit = 1000
	// upsertBatchSize bounds per-statement UNNEST parameter array length.
	upsertBatchSize = 500
)

// ErrTransactionRequired reports a store built over a non-transactional DB handle.
var ErrTransactionRequired = errors.New("cloudposture store requires a transactional database")

// Closed prune outcome labels returned in WriteResult.PruneStatus.
const (
	PruneStatusNotComplete = "not_complete"
	PruneStatusApplied     = "applied"
	PruneStatusSkipped     = "skipped"
	PruneStatusSuperseded  = "superseded"
)

// Closed prune fence provenance labels returned in WriteResult.PruneFenceSource.
const (
	PruneFenceSourceBatch        = "batch"
	PruneFenceSourceCommitFence  = "commit_fence"
	PruneFenceSourceGenWatermark = "generation_watermark"
)

// WriteResult summarizes one transactional generation write.
type WriteResult struct {
	Upserted         int64
	StaleSkipped     int64
	Pruned           int64
	Superseded       bool
	PruneStatus      string
	PruneFenceSource string
}

// PostureRow is one row in cloud_vulnerability_posture_current.
type PostureRow struct {
	ScopeID                        string
	Provider                       string
	SourceService                  string
	AccountID                      string
	Region                         string
	ResourceType                   string
	ResourceID                     string
	GenerationID                   string
	FencingToken                   int64
	ResourceARN                    string
	ImageDigest                    string
	ImageTags                      []string
	RepositoryName                 string
	Platform                       string
	EOLStatus                      string
	ExposureTier                   string
	OpenInternetPorts              []int32
	ScanStatus                     string
	ScanStatusReason               string
	Truncated                      bool
	CriticalCount                  int64
	HighCount                      int64
	MediumCount                    int64
	LowCount                       int64
	InformationalCount             int64
	TotalFindingsCount             int64
	PublicExploitCount             int64
	CriticalWithExploitAndFixCount int64
	FixOSUpdate                    int64
	FixKernelReboot                int64
	FixAppDep                      int64
	NoFixYet                       int64
	LastScannedAt                  *time.Time
	ObservedAt                     time.Time
	UpdatedAt                      time.Time
}

// PostureGenerationWrite replaces or updates one scope generation in
// cloud_vulnerability_posture_current.
type PostureGenerationWrite struct {
	ScopeID         string
	GenerationID    string
	Complete        bool
	FencingToken    int64
	HasFencingToken bool
	PruneWatermark  time.Time
	Rows            []PostureRow
}

// PostureFilter bounds reads from cloud_vulnerability_posture_current.
type PostureFilter struct {
	ScopeIDs         []string
	AccountID        string
	Environment      string
	Region           string
	ResourceType     string
	Platform         string
	EOLOnly          bool
	ImageDigest      string
	ExposureTier     string
	HasPublicExploit *bool
	FixAvailable     *bool
	ScanStatus       string
	Limit            int
	Offset           int
}

// SnapshotRow is one immutable daily row in cloud_vulnerability_snapshots.
type SnapshotRow struct {
	ScopeID          string
	SnapshotDate     time.Time
	Provider         string
	SourceService    string
	AccountID        string
	Region           string
	ResourceType     string
	ResourceID       string
	CVEID            string
	PackageName      string
	FindingKey       string
	InstalledVersion string
	FixedVersion     string
	ScanStatus       string
	Truncated        bool
	ResourceActive   bool
	SeverityLabel    string
	FixAvailable     *bool
	ExploitAvailable *bool
	Platform         string
	ImageDigest      string
	GenerationID     string
	LastScannedAt    *time.Time
	CapturedAt       time.Time
}

// SnapshotFilter bounds reads from cloud_vulnerability_snapshots.
type SnapshotFilter struct {
	ScopeIDs      []string
	SnapshotDate  time.Time
	Provider      string
	SourceService string
	AccountID     string
	Region        string
	ResourceType  string
	ResourceID    string
	CVEID         string
	PackageName   string
	FindingKey    string
	Limit         int
	Offset        int
}

// FindingRow is one row in cloud_vulnerability_findings.
type FindingRow struct {
	ScopeID           string
	Provider          string
	SourceService     string
	DedupKey          string
	FindingID         string
	FindingType       string
	Title             string
	AccountID         string
	Region            string
	ResourceType      string
	ResourceID        string
	ResourceARN       string
	ImageDigest       string
	ImageTags         []string
	RepositoryName    string
	Platform          string
	CVEID             string
	PackageName       string
	InstalledVersion  string
	FixedVersion      string
	RemediationAction string
	SeverityLabel     string
	SeverityScore     *float64
	FixAvailable      *bool
	ExploitAvailable  *bool
	EPSSScore         *float64
	RecordState       string
	ArchivedCount     int64
	FirstSeenAt       *time.Time
	LastSeenAt        *time.Time
	GenerationID      string
	FencingToken      int64
	ObservedAt        time.Time
	UpdatedAt         time.Time
}

// FindingGenerationWrite replaces or updates one scope generation in
// cloud_vulnerability_findings.
type FindingGenerationWrite struct {
	ScopeID         string
	GenerationID    string
	Complete        bool
	FencingToken    int64
	HasFencingToken bool
	PruneWatermark  time.Time
	// PruneSourceServices limits a complete write's prune to rows of these
	// source services. Nil prunes the whole scope; an empty non-nil slice
	// prunes nothing. The store trims, lower-cases, sorts, and deduplicates
	// the names and drops blank ones; stored source_service is lower case.
	PruneSourceServices []string
	Rows                []FindingRow
}

// FindingFilter bounds reads from cloud_vulnerability_findings.
type FindingFilter struct {
	ScopeIDs      []string
	AccountID     string
	Region        string
	ResourceType  string
	ResourceID    string
	ImageDigest   string
	CVEID         string
	PackageName   string
	SeverityLabel string
	RecordState   string
	Limit         int
	Offset        int
}

// TrustedAdvisorCheckRow is one row in cloud_trusted_advisor_checks_current.
type TrustedAdvisorCheckRow struct {
	ScopeID           string
	Provider          string
	DedupKey          string
	AccountID         string
	Region            string
	CheckID           string
	RecommendationARN string
	Name              string
	Status            string
	Source            string
	AWSService        string
	Category          string
	Pillars           []string
	Description       string
	RecommendedAction string
	ErrorCount        int64
	WarningCount      int64
	OKCount           int64
	SuppressedCount   int64
	ConsoleURL        string
	LastUpdatedAt     *time.Time
	GenerationID      string
	FencingToken      int64
	ObservedAt        time.Time
	UpdatedAt         time.Time
}

// TrustedAdvisorCheckGenerationWrite updates one scope generation in
// cloud_trusted_advisor_checks_current.
type TrustedAdvisorCheckGenerationWrite struct {
	ScopeID         string
	GenerationID    string
	Complete        bool
	FencingToken    int64
	HasFencingToken bool
	PruneWatermark  time.Time
	Rows            []TrustedAdvisorCheckRow
}

// TrustedAdvisorCheckFilter bounds reads from cloud_trusted_advisor_checks_current.
type TrustedAdvisorCheckFilter struct {
	ScopeIDs   []string
	AccountID  string
	CheckID    string
	Status     string
	Source     string
	AWSService string
	Category   string
	Limit      int
	Offset     int
}

// TrustedAdvisorResourceRow is one row in cloud_trusted_advisor_resources_current.
type TrustedAdvisorResourceRow struct {
	ScopeID            string
	Provider           string
	DedupKey           string
	AccountID          string
	Region             string
	CheckID            string
	RecommendationARN  string
	ResourceID         string
	TargetResourceID   string
	ResourceType       string
	ResourceARN        string
	Status             string
	Source             string
	AWSService         string
	ExclusionStatus    string
	IsExcluded         bool
	CorrelationAnchors []string
	Metadata           map[string]string
	LastUpdatedAt      *time.Time
	GenerationID       string
	FencingToken       int64
	ObservedAt         time.Time
	UpdatedAt          time.Time
}

// TrustedAdvisorResourceGenerationWrite updates one scope generation in
// cloud_trusted_advisor_resources_current.
type TrustedAdvisorResourceGenerationWrite struct {
	ScopeID         string
	GenerationID    string
	Complete        bool
	FencingToken    int64
	HasFencingToken bool
	PruneWatermark  time.Time
	Rows            []TrustedAdvisorResourceRow
}

// TrustedAdvisorResourceFilter bounds reads from cloud_trusted_advisor_resources_current.
type TrustedAdvisorResourceFilter struct {
	ScopeIDs         []string
	AccountID        string
	CheckID          string
	Status           string
	TargetResourceID string
	ResourceARN      string
	IncludeExcluded  bool
	Limit            int
	Offset           int
}

// AccountMetadataRow is one row in cloud_account_metadata_current.
type AccountMetadataRow struct {
	ScopeID      string
	Provider     string
	AccountID    string
	Alias        string
	Environment  string
	OrgUnitID    string
	OrgUnitPath  string
	Status       string
	Tags         map[string]string
	GenerationID string
	FencingToken int64
	ObservedAt   time.Time
	UpdatedAt    time.Time
}

// AccountMetadataGenerationWrite updates one scope generation in
// cloud_account_metadata_current.
type AccountMetadataGenerationWrite struct {
	ScopeID         string
	GenerationID    string
	Complete        bool
	FencingToken    int64
	HasFencingToken bool
	PruneWatermark  time.Time
	Rows            []AccountMetadataRow
}

// AccountMetadataFilter bounds reads from cloud_account_metadata_current.
type AccountMetadataFilter struct {
	ScopeIDs    []string
	Provider    string
	AccountID   string
	Environment string
	OrgUnitID   string
	Limit       int
	Offset      int
}
