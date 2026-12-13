// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deadcode

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/codeshaping"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/code"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const crossRepoDeadCodeCapability = "code_quality.dead_code"

type CrossRepoDeadCodeRequest struct {
	RepoID               string   `json:"repo_id"`
	Language             string   `json:"language"`
	Limit                int      `json:"limit"`
	Offset               int      `json:"offset"`
	ConsumerRepoIDs      []string `json:"consumer_repo_ids"`
	ExcludeDecoratedWith []string `json:"exclude_decorated_with"`
	// EvidenceDetail is "full" (the HTTP default) or "handles": under handles
	// each row's consumer_evidence ships as capped group objects instead of
	// every item (#7129). The MCP adapter sends handles unless the caller asks
	// for full.
	EvidenceDetail string `json:"evidence_detail"`
}

type CrossRepoDeadCodeEvidence struct {
	ConsumerRepoID   string
	ConsumerRepoName string
	ConsumerEntityID string
	RelationshipType string
	EvidenceFamily   string
	Citation         string
	Confidence       float64
	ConfidenceLabel  string
	ResolutionMethod string
	Depth            int
	GenerationID     string
	GenerationStatus string
	ObservedAt       time.Time
	Ambiguous        bool
	NeedsEvidence    bool
	Reason           string
}

// crossRepoDeadCodeEvidenceStore reads active consumer evidence for producer
// candidates. reads names the consumer repositories the evidence page is bound
// to in SQL -- the row cap falls on those, not on a mixed set -- and the grant
// the ungranted-consumer probe runs against. The second return value is that
// probe's answer: the producer entities with a consumer outside the grant,
// which is how the handler can still answer "there is a consumer you cannot
// see" instead of "dead" (#5167).
type crossRepoDeadCodeEvidenceStore interface {
	CrossRepoDeadCodeConsumerEvidence(
		ctx context.Context,
		producerRepoID string,
		entityIDs []string,
		reads code.CrossRepoDeadCodeConsumerReads,
	) (map[string][]CrossRepoDeadCodeEvidence, code.CrossRepoDeadCodeHiddenConsumers, error)
}

type CrossRepoDeadCodeScan struct {
	Active                     []map[string]any
	Suppressed                 []map[string]any
	PolicyStats                codemodel.DeadCodePolicyStats
	DisplayTruncated           bool
	CandidateScanTruncated     bool
	SuppressedTruncated        bool
	SuppressedLimit            int
	CandidateScanLimit         int
	CandidateScanLimitPerLabel int
	CandidateScanPages         int
	CandidateScanRows          int
}

func (a *Analyzer) HandleCrossRepoDeadCode(w http.ResponseWriter, r *http.Request) {
	r, span := a.deps.StartSpan(
		r,
		telemetry.SpanQueryDeadCodeInvestigation,
		"POST /api/v0/code/dead-code/cross-repo",
		crossRepoDeadCodeCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(a.deps.Profile, crossRepoDeadCodeCapability) {
		a.deps.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"cross-repo dead code requires authoritative graph mode",
			querycontract.ErrorCodeUnsupportedCapability,
			crossRepoDeadCodeCapability,
			a.deps.Profile,
			querycontract.RequiredProfile(crossRepoDeadCodeCapability),
		)
		return
	}

	var req CrossRepoDeadCodeRequest
	if err := a.deps.ReadJSON(r, &req); err != nil {
		a.deps.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := normalizeCrossRepoDeadCodeRequest(&req); err != nil {
		a.deps.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !a.deps.ApplySelector(w, r, &req.RepoID, crossRepoDeadCodeCapability) {
		return
	}
	if !a.applyConsumerRepositorySelectors(w, r, req.ConsumerRepoIDs, crossRepoDeadCodeCapability) {
		return
	}

	scan, err := a.ScanCrossRepoDeadCodeCandidates(r.Context(), req)
	if err != nil {
		a.writeStoreError(w, r, err, crossRepoDeadCodeCapability, crossRepoScanFailedMessage)
		return
	}
	clippedDocstrings := clipCrossRepoDeadCodeDocstrings(&scan)
	evidence, hiddenConsumers, evidenceAvailable, err := a.crossRepoDeadCodeConsumerEvidence(
		r.Context(),
		req.RepoID,
		a.deps.ResultEntityIDs(scan.Active),
		req.ConsumerRepoIDs,
	)
	if err != nil {
		a.writeStoreError(w, r, err, crossRepoDeadCodeCapability, crossRepoEvidenceFailedMessage)
		return
	}

	coverage, err := a.crossRepoDeadCodeConsumerCoverage(r.Context(), len(scan.Active), req.ConsumerRepoIDs, evidenceAvailable)
	if err != nil {
		a.writeStoreError(w, r, err, crossRepoDeadCodeCapability, crossRepoCoverageFailedMessage)
		return
	}

	var rootPaths map[string]string
	if !crossRepoDeadCodeConsumerSetBounded(req, coverage) {
		rootPaths, err = a.crossRepoDeadCodeConsumerRootPaths(r.Context(), evidence)
		if err != nil {
			a.writeStoreError(w, r, err, crossRepoDeadCodeCapability, crossRepoRootPathsFailedMessage)
			return
		}
	}

	boundaryEvidence := a.crossRepoDeadCodeRepositoryBoundaryEvidence(r.Context(), req.RepoID)
	buckets, boundaryVisible := a.bucketCrossRepoDeadCodeResults(r.Context(), req, scan, crossRepoDeadCodeConsumerEvidenceSet{
		Evidence:        evidence,
		HiddenConsumers: hiddenConsumers,
		Boundary:        boundaryEvidence,
		Available:       evidenceAvailable,
		Coverage:        coverage,
		RootPaths:       rootPaths,
	})
	// Counts and analysis read the classified buckets; shaping only changes what
	// ships, so they are identical in full and handles (#7129).
	bucketCounts := crossRepoDeadCodeBucketCounts(buckets)
	analysis := codemodel.BuildDeadCodeAnalysisForLanguage(
		crossRepoDeadCodeAnalysisRows(buckets),
		req.ExcludeDecoratedWith,
		scan.PolicyStats,
		req.Language,
	)
	shaped := shapeCrossRepoDeadCodeEvidence(buckets, boundaryVisible, req.EvidenceDetail)
	truncated := scan.DisplayTruncated || scan.CandidateScanTruncated
	pageMeta := pagination.OffsetLowerBound(len(scan.Active), req.Limit, req.Offset, truncated, "")
	var nextOffset any
	if truncated && len(scan.Active) > 0 && req.Offset+len(scan.Active) <= DeadCodeMaxOffset {
		nextOffset = req.Offset + len(scan.Active)
	} else if req.Offset+len(scan.Active) > DeadCodeMaxOffset {
		pageMeta.NextArgs = nil
	}
	data := map[string]any{
		"repo_id":                        req.RepoID,
		"language":                       req.Language,
		"limit":                          req.Limit,
		"offset":                         req.Offset,
		"next_offset":                    nextOffset,
		"pagination":                     pageMeta,
		"consumer_repo_ids":              req.ConsumerRepoIDs,
		"query_shape":                    "bounded_cross_repo_dead_code",
		"truncated":                      truncated,
		"display_truncated":              scan.DisplayTruncated,
		"candidate_scan_truncated":       scan.CandidateScanTruncated,
		"suppressed_truncated":           scan.SuppressedTruncated,
		"suppressed_limit":               scan.SuppressedLimit,
		"candidate_scan_limit":           scan.CandidateScanLimit,
		"candidate_scan_limit_per_label": scan.CandidateScanLimitPerLabel,
		"candidate_scan_pages":           scan.CandidateScanPages,
		"candidate_scan_rows":            scan.CandidateScanRows,
		"candidate_buckets":              shaped.Buckets,
		"bucket_counts":                  bucketCounts,
		"analysis":                       analysis,
	}
	// The boundary list and detail-mode keys: the repository-boundary evidence
	// every fallback row used to repeat, returned once (#7129).
	for key, value := range shaped.Data {
		data[key] = value
	}
	if summary := coverage.summary(); summary != nil {
		data["consumer_coverage"] = summary
	}
	truth := querycontract.BuildTruthEnvelope(a.deps.Profile, crossRepoDeadCodeCapability, querycontract.TruthBasisHybrid, "resolved from bounded candidate scan plus active cross-repo consumer evidence")
	truth.Omissions = shaped.Omissions
	a.deps.WriteSuccess(w, r, http.StatusOK, withDocstringClipMarkers(clippedDocstrings, data), truth)
}

func normalizeCrossRepoDeadCodeRequest(req *CrossRepoDeadCodeRequest) error {
	if strings.TrimSpace(req.RepoID) == "" {
		return fmt.Errorf("repo_id is required")
	}
	if req.Limit < 0 {
		return fmt.Errorf("limit must be >= 1")
	}
	if req.Limit == 0 {
		req.Limit = codeshaping.DeadCodeDefaultLimit
	}
	if req.Offset < 0 {
		return fmt.Errorf("offset must be >= 0")
	}
	if req.Offset > DeadCodeMaxOffset {
		return fmt.Errorf("offset must be <= %d", DeadCodeMaxOffset)
	}
	if req.Limit > DeadCodeMaxLimit {
		req.Limit = DeadCodeMaxLimit
	}
	req.Language = normalizeDeadCodeLanguage(req.Language)
	req.ConsumerRepoIDs = cleanCrossRepoDeadCodeStrings(req.ConsumerRepoIDs)
	detail, err := normalizeCrossRepoDeadCodeEvidenceDetail(req.EvidenceDetail)
	if err != nil {
		return err
	}
	req.EvidenceDetail = detail
	return nil
}

func (a *Analyzer) applyConsumerRepositorySelectors(
	w http.ResponseWriter,
	r *http.Request,
	consumerRepoIDs []string,
	capability string,
) bool {
	for i := range consumerRepoIDs {
		if !a.deps.ApplySelector(w, r, &consumerRepoIDs[i], capability) {
			return false
		}
	}
	return true
}

func (a *Analyzer) ScanCrossRepoDeadCodeCandidates(
	ctx context.Context,
	req CrossRepoDeadCodeRequest,
) (CrossRepoDeadCodeScan, error) {
	windowLimit := req.Offset + req.Limit
	pageLimit := codeshaping.DeadCodeCandidateQueryLimit(windowLimit)
	totalLimit := codeshaping.DeadCodeCandidateScanLimit(windowLimit)
	scan := CrossRepoDeadCodeScan{
		Active:                     make([]map[string]any, 0, windowLimit+1),
		Suppressed:                 make([]map[string]any, 0),
		SuppressedLimit:            suppressedBucketLimit(req.Limit),
		CandidateScanLimit:         totalLimit,
		CandidateScanLimitPerLabel: totalLimit,
	}
	seenEntityIDs := make(map[string]struct{}, windowLimit+1)
	schedule := codeshaping.NewDeadCodeCandidateSchedule(
		DeadCodeCandidateLabelsForLanguage(req.Language),
		pageLimit,
		totalLimit,
	)

	for {
		page, ok := schedule.NextPage()
		if !ok {
			break
		}
		rows, err := a.deps.CandidateRows(ctx, req.RepoID, page.Label, req.Language, page.Limit, page.Offset)
		if err != nil {
			return scan, err
		}
		scan.CandidateScanPages++
		rowCount := len(rows)
		scan.CandidateScanRows += rowCount
		schedule.Record(page, rowCount)
		rows = FilterDuplicateDeadCodeRows(rows, seenEntityIDs)
		results, contentByID, err := a.buildDeadCodeResults(ctx, rows)
		if err != nil {
			return scan, err
		}
		downgraded := a.LoadDeadCodeDowngradedRoots(ctx, results)
		active, suppressed, stats := partitionDeadCodeInvestigationResults(
			results,
			contentByID,
			req.ExcludeDecoratedWith,
			downgraded,
		)
		addDeadCodePolicyStats(&scan.PolicyStats, stats)
		scan.addSuppressed(suppressed)
		active, err = a.filterCrossRepoDeadCodeResultsWithoutProducerLocalIncomingEdges(ctx, active, page.Label)
		if err != nil {
			return scan, err
		}
		scan.Active = append(scan.Active, active...)
		if len(scan.Active) > windowLimit {
			scan.DisplayTruncated = true
			scan.Active = scan.Active[req.Offset:windowLimit]
			return scan, nil
		}
	}
	if req.Offset > 0 {
		if req.Offset >= len(scan.Active) {
			scan.Active = []map[string]any{}
		} else {
			scan.Active = scan.Active[req.Offset:]
		}
	}
	scan.CandidateScanTruncated = schedule.CandidateScanTruncated()
	return scan, nil
}

// crossRepoDeadCodeConsumerEvidenceSet is everything the bucketing pass needs
// about consumers: the grant-bound evidence page per producer entity, the
// producer entities the ungranted-consumer probe flagged, the
// repository-boundary fallback, and whether the content store answered at all.
//
// HiddenConsumers carries no consumer identity and no consumer count -- only
// which producer entities have a consumer outside the caller's grant. A
// flagged entity adds one to that entity's hidden count, which is what turns
// its answer into unknown_needs_evidence with permission_hidden_consumer
// instead of dead. The count is deliberately not a total: the route needs the
// yes/no, and a total would cost the enumeration this probe exists to avoid.
//
// A request that named a consumer selector gets an empty set, because the probe
// is not run for it. That is the structural half of the rule the selector needs:
// a consumer the caller did not ask about must not override the evidence of one
// it did, and the probe cannot report one if it never runs.
type crossRepoDeadCodeConsumerEvidenceSet struct {
	Evidence        map[string][]CrossRepoDeadCodeEvidence
	HiddenConsumers code.CrossRepoDeadCodeHiddenConsumers
	Boundary        []CrossRepoDeadCodeEvidence
	Available       bool
	// Coverage is the per-request consumer-coverage check (#7547): whether any
	// consumer repository this answer is judged against has no reachability
	// watermark for its active generation, a truncated one, or an older-epoch one. A symbol with no
	// consumer row is only dead when none does.
	Coverage crossRepoDeadCodeConsumerCoverageResult
	// RootPaths is the relative path of each consumer root entity, read once
	// per request (#7603). A row is flagged test_only_consumers only from it.
	RootPaths map[string]string
}

func (a *Analyzer) crossRepoDeadCodeConsumerEvidence(
	ctx context.Context,
	producerRepoID string,
	entityIDs []string,
	consumerRepoIDs []string,
) (map[string][]CrossRepoDeadCodeEvidence, code.CrossRepoDeadCodeHiddenConsumers, bool, error) {
	store, ok := a.deps.Content.(crossRepoDeadCodeEvidenceStore)
	if !ok {
		return map[string][]CrossRepoDeadCodeEvidence{}, code.CrossRepoDeadCodeHiddenConsumers{}, false, nil
	}
	// The consumer side takes the caller's own grant, not the producer anchor:
	// producerRepoID is already grant-resolved by the selector, but the
	// consumers this read returns belong to other repositories.
	reads, ok := CrossRepoDeadCodeConsumerReadPlan(a.deps.GrantFilter(ctx), consumerRepoIDs)
	if !ok {
		// Nothing this caller may read can answer the question they asked, and
		// an unbounded read is not the fallback. Reporting the evidence as
		// unavailable keeps every candidate at unknown_needs_evidence instead
		// of letting an unread consumer become "dead".
		return map[string][]CrossRepoDeadCodeEvidence{}, code.CrossRepoDeadCodeHiddenConsumers{}, false, nil
	}
	evidence, hidden, err := store.CrossRepoDeadCodeConsumerEvidence(
		ctx,
		producerRepoID,
		entityIDs,
		reads,
	)
	if err != nil {
		return nil, nil, true, err
	}
	return evidence, hidden, true, nil
}

func (a *Analyzer) bucketCrossRepoDeadCodeResults(
	ctx context.Context,
	req CrossRepoDeadCodeRequest,
	scan CrossRepoDeadCodeScan,
	consumers crossRepoDeadCodeConsumerEvidenceSet,
) (map[string]any, []CrossRepoDeadCodeEvidence) {
	allowedConsumers := crossRepoDeadCodeConsumerSet(req.ConsumerRepoIDs)
	access := a.deps.GrantFilter(ctx)
	// The boundary filter depends on the request's selector and grant, never on
	// the entity, so it runs once. The second return value is the visible list
	// the handler hoists into data.boundary_consumer_evidence, or nil when no
	// row used it: the list is unbounded, so it ships only to explain a row.
	boundaryUsed := false
	boundaryVisible, boundaryHidden := filterCrossRepoDeadCodeEvidence(consumers.Boundary, allowedConsumers, access)
	buckets := map[string]any{
		"dead":             []any{},
		"live_by_consumer": []any{},
		"unknown":          []any{},
		"suppressed":       crossRepoDeadCodeAnySlice(scan.Suppressed),
	}
	for _, result := range scan.Active {
		entityID := querycontract.StringVal(result, "entity_id")
		row := cloneCrossRepoDeadCodeResult(result)
		visible, hidden := filterCrossRepoDeadCodeEvidence(consumers.Evidence[entityID], allowedConsumers, access)
		// The probe already applied the grant in SQL and reports no consumer
		// identity, so an entity it flagged adds exactly one to the hidden
		// count. It runs only for a request that named no consumer selector, so
		// a consumer the caller excluded can never be what raises this count
		// and turn a symbol a requested consumer proves live into
		// unknown_needs_evidence.
		hiddenCount := len(hidden)
		if consumers.HiddenConsumers.Has(entityID) {
			hiddenCount++
		}
		usedBoundary := false
		if len(visible) == 0 && hiddenCount == 0 {
			// Classification keeps reading the boundary items through visible;
			// only the row's output omits them (see setCrossRepoDeadCodeRowEvidence).
			visible = append(visible, boundaryVisible...)
			hiddenCount += len(boundaryHidden)
			usedBoundary = len(boundaryVisible) > 0
			boundaryUsed = boundaryUsed || usedBoundary
		}
		setCrossRepoDeadCodeRowEvidence(row, visible, usedBoundary)
		if hiddenCount > 0 {
			row["hidden_consumer_evidence_count"] = hiddenCount
		}

		// A strong granted consumer outranks a hidden one, the order
		// ApplyDeadCodeIncomingEdges (deadcode/candidates.go) applies on the
		// other two dead-code routes; the invariant is in this package's
		// README.md. The count stays on the row, so a live answer still says a
		// consumer is hidden. Only the count is outranked -- every other reason,
		// consumer_evidence_truncated included, still forces unknown.
		strongLiveEvidence := crossRepoDeadCodeHasStrongLiveEvidence(visible)
		unknownHiddenCount := hiddenCount
		if strongLiveEvidence {
			unknownHiddenCount = 0
		}
		// An incomplete consumer snapshot is outranked the same way: strong
		// evidence from a consumer proves use whatever another one's snapshot
		// lacks, but with none the missing row proves nothing (#7547).
		coverageIncomplete := consumers.Coverage.incomplete() && !strongLiveEvidence
		reasons := crossRepoDeadCodeUnknownReasons(
			row, visible, unknownHiddenCount, consumers.Available && !consumers.Coverage.Unavailable, coverageIncomplete,
		)
		if len(reasons) > 0 {
			row["classification"] = "unknown_needs_evidence"
			row["needs_evidence_reasons"] = reasons
			row["confidence_label"] = "unknown"
			buckets["unknown"] = append(buckets["unknown"].([]any), row)
			continue
		}
		if strongLiveEvidence {
			row["classification"] = "live_by_consumer"
			row["confidence_label"] = crossRepoDeadCodeStrongestConfidenceLabel(visible)
			// "Only tests call this" needs the whole consumer set, where liveness
			// needs one consumer. Only entity-level evidence names consumer
			// roots, and the flag stays off when a consumer may be unseen: a
			// hidden one, or a bounded consumer set (see
			// crossRepoDeadCodeConsumerSetBounded).
			// Liveness is untouched (#7603).
			consumerSetSeen := hiddenCount == 0 && !crossRepoDeadCodeConsumerSetBounded(req, consumers.Coverage)
			if !usedBoundary && consumerSetSeen && crossRepoDeadCodeTestOnlyConsumers(visible, consumers.RootPaths) {
				row["test_only_consumers"] = true
			}
			buckets["live_by_consumer"] = append(buckets["live_by_consumer"].([]any), row)
			continue
		}
		row["classification"] = "dead"
		row["confidence_label"] = "medium"
		row["evidence_citations"] = []any{
			"content_entities:" + req.RepoID + "/" + entityID,
			"code_reachability_rows:no_active_cross_repo_consumer_evidence",
		}
		buckets["dead"] = append(buckets["dead"].([]any), row)
	}
	if !boundaryUsed {
		return buckets, nil
	}
	return buckets, boundaryVisible
}
