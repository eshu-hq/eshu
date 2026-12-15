// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgseccov "github.com/eshu-hq/eshu/go/internal/storage/postgres/security/coverage"
)

// FindingsCoverageFilter scopes active-generation security findings coverage
// warning reads to the caller's grants and request filters.
type FindingsCoverageFilter struct {
	Scoped          bool
	AllowedScopeIDs []string
	AccountID       string
	Region          string
	SourceService   string
}

// FindingsCoverageSummary holds distinct affected scope counts by gap category
// and canonical finding source service.
type FindingsCoverageSummary struct {
	UnreadByService        map[string]int
	CappedByService        map[string]int
	NotSubscribedByService map[string]int
	ScopesTruncated        bool
	WarningsTruncated      bool
}

// FindingsCoverageMatrixFilter scopes active-generation AWS scan coverage
// matrix reads to the caller's grants and request filters.
type FindingsCoverageMatrixFilter struct {
	Scoped          bool
	AllowedScopeIDs []string
	AccountID       string
	Region          string
	SourceService   string
	Status          string
}

// FindingsCoverageMatrix holds the filtered, sorted per-(account_id, region,
// source_service) matrix rows, top-level rollup summary, and truncation flags.
type FindingsCoverageMatrix struct {
	Rows              []pgseccov.MatrixRow
	Summary           pgseccov.MatrixSummary
	ObservedData      bool
	ScopesTruncated   bool
	AttemptsTruncated bool
	WarningsTruncated bool
}

// FindingsCoverageStore reads active-generation security findings coverage gaps
// (unread, capped, not subscribed) and the per-account, per-region coverage
// matrix across authorized AWS scopes.
type FindingsCoverageStore interface {
	SummarizeFindingsCoverage(context.Context, FindingsCoverageFilter) (FindingsCoverageSummary, error)
	ReadCoverageMatrix(context.Context, FindingsCoverageMatrixFilter) (FindingsCoverageMatrix, error)
}

// PostgresFindingsCoverageStore adapts storage/postgres/security/coverage.Store
// onto the query security FindingsCoverageStore port.
type PostgresFindingsCoverageStore struct {
	store *pgseccov.Store
}

// NewPostgresFindingsCoverageStoreWithReadStore builds a bounded security
// findings coverage reader over reader. Returns nil when reader is nil.
func NewPostgresFindingsCoverageStoreWithReadStore(reader db.Queryer) FindingsCoverageStore {
	store := pgseccov.NewStore(reader)
	if store == nil {
		return nil
	}
	return PostgresFindingsCoverageStore{store: store}
}

// SummarizeFindingsCoverage returns distinct affected scope counts by gap kind
// and finding source service.
func (s PostgresFindingsCoverageStore) SummarizeFindingsCoverage(
	ctx context.Context,
	filter FindingsCoverageFilter,
) (FindingsCoverageSummary, error) {
	if s.store == nil {
		return FindingsCoverageSummary{}, fmt.Errorf("security findings coverage reader is required")
	}
	summary, err := s.store.SummarizeGaps(ctx, pgseccov.Filter{
		Scoped:          filter.Scoped,
		AllowedScopeIDs: filter.AllowedScopeIDs,
		AccountID:       filter.AccountID,
		Region:          filter.Region,
		SourceService:   filter.SourceService,
	})
	if err != nil {
		return FindingsCoverageSummary{}, fmt.Errorf("summarize security findings coverage: %w", err)
	}
	return FindingsCoverageSummary{
		UnreadByService:        summary.UnreadByService,
		CappedByService:        summary.CappedByService,
		NotSubscribedByService: summary.NotSubscribedByService,
		ScopesTruncated:        summary.ScopesTruncated,
		WarningsTruncated:      summary.WarningsTruncated,
	}, nil
}

// ReadCoverageMatrix returns the deterministic per-account, per-region AWS scan
// coverage matrix and rollup summary across authorized active AWS scopes.
func (s PostgresFindingsCoverageStore) ReadCoverageMatrix(
	ctx context.Context,
	filter FindingsCoverageMatrixFilter,
) (FindingsCoverageMatrix, error) {
	if s.store == nil {
		return FindingsCoverageMatrix{}, fmt.Errorf("security findings coverage reader is required")
	}
	res, err := s.store.ReadMatrix(ctx, pgseccov.MatrixFilter{
		Scoped:          filter.Scoped,
		AllowedScopeIDs: filter.AllowedScopeIDs,
		AccountID:       filter.AccountID,
		Region:          filter.Region,
		SourceService:   filter.SourceService,
		Status:          filter.Status,
	})
	if err != nil {
		return FindingsCoverageMatrix{}, fmt.Errorf("read security findings coverage matrix: %w", err)
	}
	return FindingsCoverageMatrix{
		Rows:              res.Rows,
		Summary:           res.Summary,
		ObservedData:      res.ObservedData,
		ScopesTruncated:   res.ScopesTruncated,
		AttemptsTruncated: res.AttemptsTruncated,
		WarningsTruncated: res.WarningsTruncated,
	}, nil
}

func (h *Handler) readFindingsCoverage(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	filters SecurityFindingsFilters,
	route string,
) (FindingsCoverageSummary, error) {
	if h == nil || h.FindingsCoverage == nil {
		return FindingsCoverageSummary{}, nil
	}
	covFilter := FindingsCoverageFilter{
		Scoped:        access.Scoped(),
		AccountID:     filters.AccountID,
		Region:        filters.Region,
		SourceService: filters.SourceService,
	}
	if access.Scoped() {
		covFilter.AllowedScopeIDs = ownership.GrantIDs(access)
	}
	summary, err := h.FindingsCoverage.SummarizeFindingsCoverage(ctx, covFilter)
	if err != nil {
		trace.SpanFromContext(ctx).RecordError(err)
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "security findings coverage warnings read failed; continuing with coverage omission",
				"route", route,
				"error", truncateText(err.Error(), 256),
			)
		}
		return FindingsCoverageSummary{}, err
	}
	return summary, nil
}

// applyFindingsCoverageTruth converts active-generation coverage gaps into
// deterministic, bounded truth.Omissions entries and downgrades truth.Freshness
// from fresh to stale on unread scopes (with missing_collector_completion) or
// coverage read failures, without ever upgrading a worse freshness state.
func applyFindingsCoverageTruth(
	truth *querycontract.TruthEnvelope,
	coverage FindingsCoverageSummary,
	coverageErr error,
) []querycontract.TruthOmission {
	var omissions []querycontract.TruthOmission
	if coverageErr != nil {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "coverage",
			Detail:  "collector coverage warnings read failed; unread, capped, or not-subscribed scope gaps could not be verified",
		})
		downgradeFreshnessFromFresh(
			truth,
			"collector coverage warnings read failed; security findings coverage could not be verified",
			"",
		)
		return omissions
	}
	if total := sumServiceScopeCounts(coverage.CappedByService); total > 0 {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "coverage.capped",
			Detail: fmt.Sprintf(
				"collector truncated findings at configured cap in active generation for %s; counts represent a lower bound",
				formatServiceScopeCounts(coverage.CappedByService),
			),
			Total: total,
		})
	}
	if total := sumServiceScopeCounts(coverage.NotSubscribedByService); total > 0 {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "coverage.not_subscribed",
			Detail: fmt.Sprintf(
				"source service is not subscribed in active generation for %s; absent accounts reflect unsubscribed scopes rather than zero findings",
				formatServiceScopeCounts(coverage.NotSubscribedByService),
			),
			Total: total,
		})
	}
	if coverage.ScopesTruncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "coverage.scopes_truncated",
			Detail: fmt.Sprintf(
				"active AWS scope coverage warning inspection reached the %d-scope cap; additional scopes may have unread, capped, or not-subscribed gaps",
				pgseccov.MaxScopes,
			),
		})
	}
	if coverage.WarningsTruncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "coverage.warnings_truncated",
			Detail: fmt.Sprintf(
				"per-scope active AWS coverage warning inspection reached the %d-warning cap; additional warnings may hide unread, capped, or not-subscribed gaps",
				pgseccov.MaxWarningsPerScope,
			),
		})
	}
	if total := sumServiceScopeCounts(coverage.UnreadByService); total > 0 {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "coverage.unread",
			Detail: fmt.Sprintf(
				"collector did not read findings in active generation for %s; absent accounts or zero counts may reflect unread scopes rather than zero findings",
				formatServiceScopeCounts(coverage.UnreadByService),
			),
			Total: total,
		})
		downgradeFreshnessFromFresh(
			truth,
			"one or more active scopes did not complete security findings collection",
			querycontract.FreshnessCauseMissingCollectorCompletion,
		)
	}
	return omissions
}

func downgradeFreshnessFromFresh(
	truth *querycontract.TruthEnvelope,
	detail string,
	cause querycontract.FreshnessCause,
) {
	if truth == nil || truth.Freshness.State != querycontract.FreshnessFresh {
		return
	}
	truth.Freshness.State = querycontract.FreshnessStale
	truth.Freshness.Detail = detail
	if cause != "" {
		querycontract.WithFreshnessCause(truth, cause)
	}
}

func sumServiceScopeCounts(byService map[string]int) int {
	total := 0
	for _, n := range byService {
		if n > 0 {
			total += n
		}
	}
	return total
}

func formatServiceScopeCounts(byService map[string]int) string {
	services := make([]string, 0, len(byService))
	for svc, n := range byService {
		if n > 0 {
			services = append(services, svc)
		}
	}
	sort.Strings(services)
	parts := make([]string, 0, len(services))
	for _, svc := range services {
		n := byService[svc]
		unit := "scopes"
		if n == 1 {
			unit = "scope"
		}
		parts = append(parts, fmt.Sprintf("%s (%d %s)", svc, n, unit))
	}
	return strings.Join(parts, ", ")
}
