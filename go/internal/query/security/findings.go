// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/fields"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func (h *Handler) listCloudSecurityFindings(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		telemetry.SpanQuerySecurityFindings,
		routeSecurityFindings,
		CapabilitySecurityFindingsList,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordFindingsDuration(r.Context(), start, outcome)
		recordFindingsError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilitySecurityFindingsList) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"cloud security findings query requires authoritative graph truth",
			querycontract.ErrorCodeUnsupportedCapability,
			CapabilitySecurityFindingsList,
			h.profile(),
			querycontract.RequiredProfile(CapabilitySecurityFindingsList),
		)
		return
	}

	pq, err := parseFindingsQueryParams(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordFindingsDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := SecurityFindingsResponse{
			Findings:   []CloudSecurityFindingItem{},
			Count:      0,
			Limit:      pq.Limit,
			Offset:     pq.Offset,
			Truncated:  false,
			Pagination: pagination.OffsetExact(0, pq.Limit, pq.Offset, 0, false, suggestedRollupToolSecurityFindings),
			Filters:    pq.Filters,
			Scoped:     true,
		}
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			CapabilitySecurityFindingsList,
			querycontract.TruthBasisNoBackendRead,
			querycontract.ReasonEmptyGrantNoBackendRead,
		)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}

	if h == nil || h.Neo4j == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "graph backend is unavailable")
		return
	}

	page, fallbackMsg, err := h.fetchCloudSecurityFindingsPage(r.Context(), access, pq)
	if err != nil {
		handleFindingsQueryError(w, r, finishErr, err, fallbackMsg)
		return
	}
	rows := page.rows

	var accountNames map[string]string
	if accountIDs := collectFindingAccountIDs(rows); len(accountIDs) > 0 {
		accountNames = h.hydrateAccountNames(r.Context(), access, routeSecurityFindings, accountIDs)
	}

	// view=compact drops affected_resources, so skip its hydration read.
	if findingUIDs := collectFindingUIDs(rows); pq.View != "compact" && len(findingUIDs) > 0 {
		edgeRows, err := h.Neo4j.Run(r.Context(), cloudSecurityFindingAffectedResourcesCypher, map[string]any{
			"finding_uids": findingUIDs,
		})
		if err != nil {
			handleFindingsQueryError(w, r, finishErr, err, "cloud security findings resource hydration failed")
			return
		}
		attachHydratedAffectedResources(rows, edgeRows)
	}

	h.respondCloudSecurityFindings(w, r, start, span, access, pq, rows, accountNames, page.truncated, page.exactTotal, page.hasExactTotal, page.minTotal)
}

func (h *Handler) fetchCloudSecurityFindingsPage(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsQuery,
) (findingsPageResult, string, error) {
	if pq.Filters.Resource != "" {
		jsonQuery, edgeQuery, params, fetchLimit := buildCloudSecurityFindingsResourceQueries(access, pq)
		jsonRows, err := h.Neo4j.Run(ctx, jsonQuery, params)
		if err != nil {
			return findingsPageResult{}, "cloud security findings query failed", fmt.Errorf("resource json query: %w", err)
		}
		edgeMatchRows, err := h.Neo4j.Run(ctx, edgeQuery, params)
		if err != nil {
			return findingsPageResult{}, "cloud security findings resource filter query failed", fmt.Errorf("resource edge query: %w", err)
		}
		hitFetchCap := len(jsonRows) >= fetchLimit || len(edgeMatchRows) >= fetchLimit
		matchedJSONRows := filterResourceJSONRows(jsonRows, pq.Filters.Resource)
		combined := append(append(make([]map[string]any, 0, len(matchedJSONRows)+len(edgeMatchRows)), matchedJSONRows...), edgeMatchRows...)
		if pq.Filters.hasTimeFilter() {
			combined = filterFindingRowsByTime(combined, pq.Filters)
		}
		rows, truncated, matchedTotal := mergeAndPaginateFindingRows(combined, pq.Offset, pq.Limit, hitFetchCap, pq.Filters.Sort, pq.Filters.dedupDelegatedAdminEnabled())
		res := findingsPageResult{rows: rows, truncated: truncated}
		if !hitFetchCap {
			res.exactTotal = matchedTotal
			res.hasExactTotal = true
		} else {
			res.minTotal = matchedTotal
		}
		return res, "", nil
	}
	if pq.Filters.hasTimeFilter() {
		res, err := h.fetchTimeGuardedFindings(ctx, access, pq)
		if err != nil {
			return findingsPageResult{}, "cloud security findings query failed", err
		}
		return res, "", nil
	}

	cypher, params := buildCloudSecurityFindingsQuery(access, pq)
	rawRows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return findingsPageResult{}, "cloud security findings query failed", fmt.Errorf("findings list query: %w", err)
	}
	res := findingsPageResult{rows: rawRows}
	if len(res.rows) > pq.Limit {
		res.truncated = true
		res.rows = res.rows[:pq.Limit]
	}
	if !res.truncated && (pq.Offset == 0 || len(res.rows) > 0) {
		res.exactTotal = pq.Offset + len(res.rows)
		res.hasExactTotal = true
		return res, "", nil
	}
	countCypher, countParams := buildCloudSecurityFindingsCountQuery(access, pq)
	countRows, err := h.Neo4j.Run(ctx, countCypher, countParams)
	if err != nil {
		h.recordPaginationCountError(ctx, routeSecurityFindings, "cloud_security_findings_count", err)
		if len(res.rows) > 0 {
			res.minTotal = pq.Offset + len(res.rows)
		}
		return res, "", nil
	}
	res.exactTotal, res.hasExactTotal = extractCypherCount(countRows)
	if !res.hasExactTotal && len(res.rows) > 0 {
		res.minTotal = pq.Offset + len(res.rows)
	}
	return res, "", nil
}

func handleFindingsQueryError(
	w http.ResponseWriter,
	r *http.Request,
	finishErr func(string),
	err error,
	fallbackMsg string,
) {
	finishErr("query_error")
	if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityFindingsList) {
		return
	}
	tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, fallbackMsg)
}

func collectFindingUIDs(rows []map[string]any) []string {
	if len(rows) == 0 {
		return nil
	}
	uids := make([]string, 0, len(rows))
	for _, row := range rows {
		if uid := stringValue(row["uid"]); uid != "" {
			uids = append(uids, uid)
		}
	}
	return uids
}

func collectFindingAccountIDs(rows []map[string]any) []string {
	if len(rows) == 0 {
		return nil
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if acct := stringValue(row["account_id"]); acct != "" {
			out = append(out, acct)
		}
	}
	return out
}

func (h *Handler) respondCloudSecurityFindings(
	w http.ResponseWriter,
	r *http.Request,
	start time.Time,
	span interface{ SetAttributes(...attribute.KeyValue) },
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsQuery,
	rows []map[string]any,
	accountNames map[string]string,
	truncated bool,
	exactTotal int,
	hasExactTotal bool,
	minTotal int,
) {
	findings := make([]CloudSecurityFindingItem, 0, len(rows))
	for _, row := range rows {
		item := decodeCloudSecurityFindingRow(row)
		if item.AccountName == "" && item.AccountID != "" {
			item.AccountName = accountNames[item.AccountID]
		}
		if pq.View == "compact" {
			item = compactFindingItem(item)
		}
		findings = append(findings, item)
	}

	var paginationMeta pagination.Metadata
	if hasExactTotal {
		paginationMeta = pagination.OffsetExact(len(findings), pq.Limit, pq.Offset, exactTotal, truncated, suggestedRollupToolSecurityFindings)
	} else {
		paginationMeta = pagination.OffsetLowerBound(len(findings), pq.Limit, pq.Offset, truncated, suggestedRollupToolSecurityFindings).WithMinTotalCount(minTotal)
	}

	resp := SecurityFindingsResponse{
		Findings:   findings,
		Count:      len(findings),
		Limit:      pq.Limit,
		Offset:     pq.Offset,
		Truncated:  truncated,
		Pagination: paginationMeta,
		Filters:    pq.Filters,
		Scoped:     access.Scoped(),
	}

	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		CapabilitySecurityFindingsList,
		querycontract.TruthBasisAuthoritativeGraph,
		"evaluated from materialized CloudSecurityFinding nodes in Neo4j",
	)
	coverage, coverageErr := h.readFindingsCoverage(r.Context(), access, pq.Filters, routeSecurityFindings)
	coverageOmissions := applyFindingsCoverageTruth(truth, coverage, coverageErr)
	resp, truth = fitFindingsResponseBudgetWithFields(resp, truth, fieldsSetForBudget(r), coverageOmissions...)

	recordFindingsDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.result_count", resp.Count),
		attribute.Bool("eshu.truncated", resp.Truncated),
	)
	if h.Logger != nil {
		h.Logger.DebugContext(r.Context(), "served cloud security findings list",
			"count", resp.Count,
			"truncated", resp.Truncated,
			"scoped", access.Scoped(),
		)
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

// compactFindingItem clears the bulky per-finding fields view=compact omits
// (#12853 C2) while keeping the triage fields. AffectedResources becomes an
// empty list rather than null so the required key stays present.
func compactFindingItem(item CloudSecurityFindingItem) CloudSecurityFindingItem {
	item.AffectedResources = []AffectedResourceRef{}
	item.ConsoleURL = ""
	item.FindingARN = ""
	item.DedupKey = ""
	return item
}

// fieldsSetForBudget returns the request's ?fields= set for budget sizing. A
// malformed set yields the empty set here; WriteSuccess still rejects it 400.
func fieldsSetForBudget(r *http.Request) fields.Set {
	set, err := fields.FromRequest(r)
	if err != nil {
		return fields.Set{}
	}
	return set
}

// projectedEnvelopeBytes measures the envelope WriteSuccess will emit for
// data after applying set, mirroring querycontract's projection (JSON decode
// with UseNumber, then Set.Project). Budget trims measure this so a narrow
// ?fields= request fits more rows (#12853 C2); WriteSuccess re-projects the
// trimmed typed response, which is idempotent, so nothing double-projects.
func projectedEnvelopeBytes(data any, truth *querycontract.TruthEnvelope, set fields.Set) int {
	projected := data
	if !set.Empty() {
		encoded, err := json.Marshal(data)
		if err != nil {
			return MaxResponseBytes
		}
		decoder := json.NewDecoder(bytes.NewReader(encoded))
		decoder.UseNumber()
		var decoded any
		if err := decoder.Decode(&decoded); err != nil {
			return MaxResponseBytes
		}
		projected = set.Project(decoded)
	}
	b, err := json.Marshal(querycontract.ResponseEnvelope{Data: projected, Truth: truth})
	if err != nil {
		return MaxResponseBytes
	}
	return len(b)
}

// fitFindingsResponseBudgetWithFields trims trailing findings until the
// ?fields=-projected envelope fits the 256 KiB budget.
func fitFindingsResponseBudgetWithFields(
	resp SecurityFindingsResponse,
	truth *querycontract.TruthEnvelope,
	set fields.Set,
	coverageOmissions ...querycontract.TruthOmission,
) (SecurityFindingsResponse, *querycontract.TruthEnvelope) {
	if resp.Pagination.Mode == "" {
		resp.Pagination = pagination.OffsetLowerBound(resp.Count, resp.Limit, resp.Offset, resp.Truncated, suggestedRollupToolSecurityFindings)
	}
	wasExact := resp.Pagination.TotalCountAccuracy == pagination.AccuracyExact
	knownTotal := resp.Pagination.TotalCount
	syncTruth := func() {
		if resp.Truncated {
			if wasExact {
				resp.Pagination = pagination.OffsetExact(resp.Count, resp.Limit, resp.Offset, knownTotal, true, suggestedRollupToolSecurityFindings)
			} else {
				resp.Pagination = pagination.OffsetLowerBound(resp.Count, resp.Limit, resp.Offset, true, suggestedRollupToolSecurityFindings).WithMinTotalCount(knownTotal)
			}
		}
		truth.Truncated = resp.Truncated
		truth.Omissions = buildCloudSecurityFindingsOmissions(resp, coverageOmissions)
	}
	syncTruth()
	if projectedEnvelopeBytes(resp, truth, set) < MaxResponseBytes-2048 {
		return resp, truth
	}
	resp.Truncated = true
	syncTruth()
	for len(resp.Findings) > 0 && projectedEnvelopeBytes(resp, truth, set) >= MaxResponseBytes-2048 {
		resp.Findings = resp.Findings[:len(resp.Findings)-1]
		resp.Count = len(resp.Findings)
		syncTruth()
	}
	return resp, truth
}

func buildCloudSecurityFindingsOmissions(
	resp SecurityFindingsResponse,
	coverageOmissions []querycontract.TruthOmission,
) []querycontract.TruthOmission {
	var omissions []querycontract.TruthOmission
	if len(resp.Findings) == 0 && !resp.Truncated &&
		resp.Pagination.TotalCount == 0 && resp.Pagination.TotalCountAccuracy == pagination.AccuracyExact {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "findings",
			Detail:  "NOT_OBSERVED: no cloud security findings observed for query filters (collector absent or zero matching findings)",
			Total:   0,
		})
	}
	if resp.Truncated {
		total := resp.Pagination.TotalCount
		if total < resp.Count {
			total = resp.Count
		}
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "findings",
			Detail:  "cloud security findings truncated to bounded page limit or 256 KiB response budget",
			Total:   total,
		})
	}
	return append(omissions, coverageOmissions...)
}

// filterResourceJSONRows narrows jsonQuery pre-filter candidates to structured
// resource identifiers (resource_uid exact match or resource_arn/resource_id
// substring match) so arbitrary JSON keys or unrelated resource_type strings
// cannot produce false-positive resource filter matches.
func filterResourceJSONRows(rows []map[string]any, needle string) []map[string]any {
	needle = strings.TrimSpace(needle)
	if len(rows) == 0 || needle == "" {
		return nil
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		raw := strings.TrimSpace(stringValue(row["affected_resources_json"]))
		if raw == "" {
			continue
		}
		var refs []AffectedResourceRef
		if err := json.Unmarshal([]byte(raw), &refs); err != nil {
			continue
		}
		for _, ref := range refs {
			if ref.ResourceUID == needle ||
				(ref.ResourceARN != "" && strings.Contains(ref.ResourceARN, needle)) ||
				(ref.ResourceID != "" && strings.Contains(ref.ResourceID, needle)) {
				out = append(out, row)
				break
			}
		}
	}
	return out
}
