// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package posture

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/security/exposure"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

const (
	// DefaultListLimit bounds GET /api/v0/security/compute-posture when limit is omitted.
	DefaultListLimit = 25
	// MaxListLimit caps one list page.
	MaxListLimit = 100
	// DefaultSummaryLimit bounds grouped rollup rows when limit is omitted.
	DefaultSummaryLimit = 50
	// MaxSummaryLimit caps grouped rollup rows.
	MaxSummaryLimit = 200
	// MaxOffset caps offset-based pagination depth.
	MaxOffset = 100000
	// MaxResponseBytes enforces the canonical 256 KiB response byte ceiling.
	MaxResponseBytes = 256 * 1024
	// MaxSummaryResponseBytes enforces the canonical 4 KiB summary byte ceiling.
	MaxSummaryResponseBytes = 4096
	// SuggestedRollupTool names the paired MCP rollup tool on list pagination metadata.
	SuggestedRollupTool = "count_compute_posture"

	routeComputePostureList    = "GET /api/v0/security/compute-posture"
	routeComputePostureSummary = "GET /api/v0/security/compute-posture/summary"
)

// PostureStore is the narrow read-only port backed by *cloudposture.PostureStore.
type PostureStore interface {
	List(ctx context.Context, filter cloudposture.PostureFilter) ([]cloudposture.PostureRow, error)
	Count(ctx context.Context, filter cloudposture.PostureFilter) (cloudposture.PostureTotals, error)
	Rollup(ctx context.Context, filter cloudposture.PostureFilter, groupBy string, limit int) ([]cloudposture.PostureRollupGroup, error)
}

// AccountMetadataStore is the optional account metadata read port backed by
// *cloudposture.AccountMetadataStore for alias and environment enrichment.
type AccountMetadataStore interface {
	List(ctx context.Context, filter cloudposture.AccountMetadataFilter) ([]cloudposture.AccountMetadataRow, error)
}

// ECRRuntimeReferenceReader optionally resolves active runtime references for
// ECR container image digests so ECR posture rows inherit runtime exposure.
type ECRRuntimeReferenceReader interface {
	ListECRRuntimeReferences(ctx context.Context, scopeIDs []string, imageDigests []string) (map[string][]exposure.ECRRuntimeReference, error)
}

var (
	_ PostureStore         = (*cloudposture.PostureStore)(nil)
	_ AccountMetadataStore = (*cloudposture.AccountMetadataStore)(nil)
)

// FilterSummary echoes validated request filters on both list and summary responses.
type FilterSummary struct {
	AccountID        string `json:"account_id,omitempty"`
	Environment      string `json:"env,omitempty"`
	Region           string `json:"region,omitempty"`
	ResourceType     string `json:"resource_type,omitempty"`
	Platform         string `json:"platform,omitempty"`
	EOLOnly          bool   `json:"eol_only,omitempty"`
	ExposureTier     string `json:"exposure_tier,omitempty"`
	HasPublicExploit *bool  `json:"has_public_exploit,omitempty"`
	FixAvailable     *bool  `json:"fix_available,omitempty"`
	ImageDigest      string `json:"image_digest,omitempty"`
	ScanStatus       string `json:"scan_status,omitempty"`
	GroupBy          string `json:"group_by,omitempty"`
}

// ResourceItem is one bounded compute resource posture row in ListResponse.
type ResourceItem struct {
	Provider                       string     `json:"provider"`
	SourceService                  string     `json:"source_service"`
	AccountID                      string     `json:"account_id"`
	AccountAlias                   string     `json:"account_alias,omitempty"`
	Environment                    string     `json:"env,omitempty"`
	Region                         string     `json:"region"`
	ResourceType                   string     `json:"resource_type"`
	ResourceID                     string     `json:"resource_id"`
	ResourceARN                    string     `json:"resource_arn,omitempty"`
	ImageDigest                    string     `json:"image_digest,omitempty"`
	ImageTags                      []string   `json:"image_tags,omitempty"`
	RepositoryName                 string     `json:"repository_name,omitempty"`
	Platform                       string     `json:"platform,omitempty"`
	EOLStatus                      string     `json:"eol_status,omitempty"`
	ExposureTier                   string     `json:"exposure_tier,omitempty"`
	ExposureSource                 string     `json:"exposure_source,omitempty"`
	OpenInternetPorts              []int32    `json:"open_internet_ports,omitempty"`
	ScanStatus                     string     `json:"scan_status"`
	ScanStatusReason               string     `json:"scan_status_reason,omitempty"`
	Truncated                      bool       `json:"truncated,omitempty"`
	CriticalCount                  int64      `json:"critical_count"`
	HighCount                      int64      `json:"high_count"`
	MediumCount                    int64      `json:"medium_count"`
	LowCount                       int64      `json:"low_count"`
	InformationalCount             int64      `json:"informational_count"`
	TotalFindingsCount             int64      `json:"total_findings_count"`
	PublicExploitCount             int64      `json:"public_exploit_count"`
	CriticalWithExploitAndFixCount int64      `json:"critical_with_exploit_and_fix_count"`
	FixOSUpdate                    int64      `json:"fix_os_update"`
	FixKernelReboot                int64      `json:"fix_kernel_reboot"`
	FixAppDep                      int64      `json:"fix_app_dep"`
	NoFixYet                       int64      `json:"no_fix_yet"`
	LastScannedAt                  *time.Time `json:"last_scanned_at,omitempty"`
	ObservedAt                     time.Time  `json:"observed_at"`
}

// ListResponse is the bounded payload returned by GET /api/v0/security/compute-posture.
type ListResponse struct {
	Items      []ResourceItem      `json:"items"`
	Count      int                 `json:"count"`
	Limit      int                 `json:"limit"`
	Offset     int                 `json:"offset"`
	Truncated  bool                `json:"truncated"`
	Pagination pagination.Metadata `json:"pagination"`
	Filters    FilterSummary       `json:"filters"`
	Scoped     bool                `json:"scoped,omitempty"`
}

// SummaryResponse is the grouped rollup payload returned by
// GET /api/v0/security/compute-posture/summary.
type SummaryResponse struct {
	Totals     cloudposture.PostureTotals        `json:"totals"`
	GroupBy    string                            `json:"group_by,omitempty"`
	Groups     []cloudposture.PostureRollupGroup `json:"groups"`
	Limit      int                               `json:"limit"`
	Offset     int                               `json:"offset"`
	NextOffset *int                              `json:"next_offset"`
	Truncated  bool                              `json:"truncated"`
	Pagination pagination.Metadata               `json:"pagination"`
	Filters    FilterSummary                     `json:"filters"`
	Scoped     bool                              `json:"scoped,omitempty"`
}

func nextPostureOffset(offset, returned int, hasMore bool) *int {
	if !hasMore || returned <= 0 {
		return nil
	}
	next := offset + returned
	if next > MaxOffset {
		return nil
	}
	return &next
}
