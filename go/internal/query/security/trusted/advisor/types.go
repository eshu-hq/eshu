// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisor

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

const (
	// DefaultListLimit bounds check and resource list pages when limit is omitted.
	DefaultListLimit = 25
	// MaxListLimit caps one list page.
	MaxListLimit = 100
	// DefaultSummaryLimit bounds grouped summary rows when limit is omitted.
	DefaultSummaryLimit = 50
	// MaxSummaryLimit caps grouped summary rows.
	MaxSummaryLimit = 200
	// MaxOffset caps offset-based pagination depth.
	MaxOffset = 100000
	// MaxResponseBytes enforces the canonical 256 KiB response ceiling.
	MaxResponseBytes = 256 * 1024
	// MaxSummaryResponseBytes enforces the canonical 4 KiB summary ceiling.
	MaxSummaryResponseBytes = 4096
	// SuggestedRollupTool names the paired MCP rollup tool on pagination metadata.
	SuggestedRollupTool = "count_trusted_advisor_checks"

	routeChecksSummary = "GET /api/v0/security/trusted-advisor/checks/summary"
	routeChecksList    = "GET /api/v0/security/trusted-advisor/checks"
	routeResourcesList = "GET /api/v0/security/trusted-advisor/resources"
)

// Store is the narrow read-only port satisfied by *cloudposture.TrustedAdvisorStore.
type Store interface {
	ListChecks(ctx context.Context, filter cloudposture.TrustedAdvisorCheckFilter) ([]cloudposture.TrustedAdvisorCheckRow, error)
	CountChecks(ctx context.Context, filter cloudposture.TrustedAdvisorCheckFilter, groupBy string, limit int) (cloudposture.TrustedAdvisorCheckSummary, error)
	ListResources(ctx context.Context, filter cloudposture.TrustedAdvisorResourceFilter) ([]cloudposture.TrustedAdvisorResourceRow, error)
	CountResources(ctx context.Context, filter cloudposture.TrustedAdvisorResourceFilter) (int64, error)
}

var _ Store = (*cloudposture.TrustedAdvisorStore)(nil)

// CheckFilterSummary echoes validated check filters.
type CheckFilterSummary struct {
	AccountID  string `json:"account_id,omitempty"`
	CheckID    string `json:"check_id,omitempty"`
	Status     string `json:"status,omitempty"`
	Source     string `json:"source,omitempty"`
	AWSService string `json:"aws_service,omitempty"`
	Category   string `json:"category,omitempty"`
	GroupBy    string `json:"group_by,omitempty"`
}

// ResourceFilterSummary echoes validated resource filters.
type ResourceFilterSummary struct {
	AccountID        string `json:"account_id,omitempty"`
	CheckID          string `json:"check_id,omitempty"`
	Status           string `json:"status,omitempty"`
	TargetResourceID string `json:"target_resource_id,omitempty"`
	ResourceARN      string `json:"resource_arn,omitempty"`
	IncludeExcluded  bool   `json:"include_excluded,omitempty"`
}

// CheckItem is one Trusted Advisor check entry returned by CheckListResponse.
type CheckItem struct {
	Provider          string     `json:"provider"`
	AccountID         string     `json:"account_id"`
	Region            string     `json:"region,omitempty"`
	CheckID           string     `json:"check_id"`
	RecommendationARN string     `json:"recommendation_arn,omitempty"`
	Name              string     `json:"name"`
	Status            string     `json:"status"`
	Source            string     `json:"source"`
	AWSService        string     `json:"aws_service,omitempty"`
	Category          string     `json:"category,omitempty"`
	Pillars           []string   `json:"pillars,omitempty"`
	Description       string     `json:"description,omitempty"`
	RecommendedAction string     `json:"recommended_action,omitempty"`
	ErrorCount        int64      `json:"error_count"`
	WarningCount      int64      `json:"warning_count"`
	OKCount           int64      `json:"ok_count"`
	SuppressedCount   int64      `json:"suppressed_count"`
	ConsoleURL        string     `json:"console_url,omitempty"`
	LastUpdatedAt     *time.Time `json:"last_updated_at,omitempty"`
	ObservedAt        time.Time  `json:"observed_at"`
}

// ResourceItem is one flagged Trusted Advisor resource entry returned by ResourceListResponse.
type ResourceItem struct {
	Provider           string            `json:"provider"`
	AccountID          string            `json:"account_id"`
	Region             string            `json:"region,omitempty"`
	CheckID            string            `json:"check_id"`
	RecommendationARN  string            `json:"recommendation_arn,omitempty"`
	ResourceID         string            `json:"resource_id"`
	TargetResourceID   string            `json:"target_resource_id,omitempty"`
	ResourceType       string            `json:"resource_type,omitempty"`
	ResourceARN        string            `json:"resource_arn,omitempty"`
	Status             string            `json:"status"`
	Source             string            `json:"source,omitempty"`
	AWSService         string            `json:"aws_service,omitempty"`
	ExclusionStatus    string            `json:"exclusion_status,omitempty"`
	IsExcluded         bool              `json:"is_excluded"`
	CorrelationAnchors []string          `json:"correlation_anchors,omitempty"`
	Metadata           map[string]string `json:"metadata,omitempty"`
	LastUpdatedAt      *time.Time        `json:"last_updated_at,omitempty"`
	ObservedAt         time.Time         `json:"observed_at"`
}

// CheckSummaryResponse is returned by GET /api/v0/security/trusted-advisor/checks/summary.
type CheckSummaryResponse struct {
	Summary    cloudposture.TrustedAdvisorCheckSummary `json:"summary"`
	GroupBy    string                                  `json:"group_by,omitempty"`
	Groups     []cloudposture.TrustedAdvisorCheckGroup `json:"groups"`
	Limit      int                                     `json:"limit"`
	Offset     int                                     `json:"offset"`
	NextOffset *int                                    `json:"next_offset"`
	Truncated  bool                                    `json:"truncated"`
	Pagination pagination.Metadata                     `json:"pagination"`
	Filters    CheckFilterSummary                      `json:"filters"`
	Scoped     bool                                    `json:"scoped,omitempty"`
}

func nextAdvisorOffset(offset, returned int, hasMore bool) *int {
	if !hasMore || returned <= 0 {
		return nil
	}
	next := offset + returned
	if next > MaxOffset {
		return nil
	}
	return &next
}

// CheckListResponse is returned by GET /api/v0/security/trusted-advisor/checks.
type CheckListResponse struct {
	Checks     []CheckItem         `json:"checks"`
	Count      int                 `json:"count"`
	Limit      int                 `json:"limit"`
	Offset     int                 `json:"offset"`
	Truncated  bool                `json:"truncated"`
	Pagination pagination.Metadata `json:"pagination"`
	Filters    CheckFilterSummary  `json:"filters"`
	Scoped     bool                `json:"scoped,omitempty"`
}

// ResourceListResponse is returned by GET /api/v0/security/trusted-advisor/resources.
type ResourceListResponse struct {
	Resources  []ResourceItem        `json:"resources"`
	Count      int                   `json:"count"`
	Limit      int                   `json:"limit"`
	Offset     int                   `json:"offset"`
	Truncated  bool                  `json:"truncated"`
	Pagination pagination.Metadata   `json:"pagination"`
	Filters    ResourceFilterSummary `json:"filters"`
	Scoped     bool                  `json:"scoped,omitempty"`
}
