// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/impact/reverse"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	defaultListLimit = 50
	maxListLimit     = 200
)

func normalizeImpactListLimit(limit int) int {
	if limit <= 0 {
		return defaultListLimit
	}
	if limit > maxListLimit {
		return maxListLimit
	}
	return limit
}

func trimImpactRows(rows []map[string]any, limit int) ([]map[string]any, bool) {
	if len(rows) <= limit {
		return rows, false
	}
	return rows[:limit], true
}

// impactMaxOffset bounds the offset every paged impact route accepts (#12741).
// A page reads offset+limit+1 rows, so the cap also bounds the deepest read.
const impactMaxOffset = 10000

// validateImpactOffset rejects an offset outside 0..impactMaxOffset so the
// route answers 400 instead of silently clamping a continuation argument.
func validateImpactOffset(offset int) error {
	if offset < 0 {
		return fmt.Errorf("offset must be >= 0")
	}
	if offset > impactMaxOffset {
		return fmt.Errorf("offset must be <= %d", impactMaxOffset)
	}
	return nil
}

// pageImpactRows returns rows[offset:offset+limit] of an already
// deterministically ordered row set, and whether rows remain after the page.
// The caller reads at least offset+limit+1 rows (the probe) so a row past the
// page proves more exist; saturated reports that a bounded upstream read hit
// its own probe, which also means more rows may exist past the page.
func pageImpactRows(rows []map[string]any, offset, limit int, saturated bool) ([]map[string]any, bool) {
	end := offset + limit
	hasMore := saturated || len(rows) > end
	if offset >= len(rows) {
		return []map[string]any{}, hasMore
	}
	if end > len(rows) {
		end = len(rows)
	}
	return rows[offset:end], hasMore
}

// impactSectionPager cuts the same [offset, offset+limit) window from every
// section list of a sectioned impact answer, so one continuation offset
// advances all sections together (#12741). returned is the longest section
// page, which equals limit whenever a section has rows past the page.
type impactSectionPager struct {
	offset   int
	limit    int
	returned int
	hasMore  bool
}

// page returns one section's window; saturated reports that the section's
// bounded read hit its own probe, so rows may exist past the page.
func (p *impactSectionPager) page(rows []map[string]any, saturated bool) []map[string]any {
	page, more := pageImpactRows(rows, p.offset, p.limit, saturated)
	p.hasMore = p.hasMore || more
	p.returned = max(p.returned, len(page))
	return page
}

// attachImpactPagination writes the continuation fields every paged impact
// route emits beside its legacy limit/truncated echo: offset, next_offset, and
// the canonical offset-mode pagination block. Totals are lower bounds because
// no route runs a separate count read. The next page starts after the
// returned rows.
func attachImpactPagination(resp map[string]any, returned, limit, offset int, hasMore bool) {
	attachImpactPaginationAdvance(resp, returned, returned, limit, offset, hasMore)
}

// attachImpactPaginationAdvance is attachImpactPagination for a route whose
// offset counts rows read rather than rows returned: the continuation advances
// by advance, so a page a post-read filter emptied still continues. A
// continuation past impactMaxOffset is withheld (has_more stays true) so no
// response names an offset the route would reject with 400.
func attachImpactPaginationAdvance(resp map[string]any, returned, advance, limit, offset int, hasMore bool) {
	meta := pagination.OffsetLowerBound(returned, limit, offset, hasMore, "")
	next := offset + advance
	var nextOffset any
	if hasMore && advance > 0 && next <= impactMaxOffset {
		nextOffset = next
		meta.NextArgs = map[string]any{"offset": next}
	} else {
		meta.NextArgs = nil
	}
	resp["offset"] = offset
	resp["next_offset"] = nextOffset
	resp["pagination"] = meta
}

// withholdImpactContinuationAt clears the continuation of a paged response
// whose next offset is at or past ceiling, the row bound of the route's
// upstream read: a page there could only be empty. has_more stays as the read
// reported it, the same way attachImpactPaginationAdvance treats
// impactMaxOffset.
func withholdImpactContinuationAt(resp map[string]any, ceiling int) {
	next, ok := resp["next_offset"].(int)
	if !ok || next < ceiling {
		return
	}
	resp["next_offset"] = nil
	if meta, ok := resp["pagination"].(pagination.Metadata); ok {
		meta.NextArgs = nil
		resp["pagination"] = meta
	}
}

// Closed span attribute keys for the trace-resource-to-code traversal stage
// (#7931 option C). Values are request-shape facts (labels, bounds, counts,
// timings), never ids, names, paths, or statement text, so the set stays
// low-cardinality.
const (
	resourceToCodeAttrStartLabel       = "eshu.query.resource_to_code.start_label"
	resourceToCodeAttrMaxDepth         = "eshu.query.resource_to_code.max_depth"
	resourceToCodeAttrLimit            = "eshu.query.resource_to_code.limit"
	resourceToCodeAttrOffset           = "eshu.query.resource_to_code.offset"
	resourceToCodeAttrScoped           = "eshu.query.resource_to_code.scoped"
	resourceToCodeAttrRowsExpanded     = "eshu.query.resource_to_code.rows_expanded"
	resourceToCodeAttrRowsReturned     = "eshu.query.resource_to_code.rows_returned"
	resourceToCodeAttrMaxDepthReached  = "eshu.query.resource_to_code.max_depth_reached"
	resourceToCodeAttrTraversalMS      = "eshu.query.resource_to_code.traversal_ms"
	resourceToCodeAttrOutcome          = "eshu.query.resource_to_code.outcome"
	resourceToCodeAttrAnchorOutcome    = "eshu.query.resource_to_code.anchor_outcome"
	resourceToCodeAttrAnchorMS         = "eshu.query.resource_to_code.anchor_ms"
	resourceToCodeAttrAnchorCandidates = "eshu.query.resource_to_code.anchor_candidates"
)

// Closed outcome values for the traversal graph-stage histogram, matching
// the impact ownership-check convention.
const (
	resourceToCodeOutcomeOK    = "ok"
	resourceToCodeOutcomeError = "error"
)

// Closed outcome values for trace-resource-to-code start-anchor resolution
// (#12461). Values are low-cardinality outcomes, never raw selectors or ids.
const (
	resourceToCodeAnchorOutcomeResolved  = "resolved"
	resourceToCodeAnchorOutcomeAmbiguous = "ambiguous"
	resourceToCodeAnchorOutcomeNotFound  = "not_found"
	resourceToCodeAnchorOutcomeError     = "error"
)

// observeResourceToCodeAnchor records closed anchor-resolution outcome,
// candidate count, and duration attributes onto the active request span and
// returns elapsed milliseconds for propagation onto the traversal span when
// traversal runs (#12461).
func observeResourceToCodeAnchor(
	ctx context.Context,
	elapsed time.Duration,
	start *deployment.ResolvedImpactAnchor,
	ambiguous []map[string]any,
	err error,
) float64 {
	outcome := resourceToCodeAnchorOutcomeNotFound
	candidates := 0
	switch {
	case err != nil:
		outcome = resourceToCodeAnchorOutcomeError
	case len(ambiguous) > 1:
		outcome = resourceToCodeAnchorOutcomeAmbiguous
		candidates = len(ambiguous)
	case start != nil:
		outcome = resourceToCodeAnchorOutcomeResolved
		candidates = 1
	}
	anchorMS := float64(elapsed.Nanoseconds()) / 1e6
	attrs := []attribute.KeyValue{
		attribute.String(resourceToCodeAttrAnchorOutcome, outcome),
		attribute.Float64(resourceToCodeAttrAnchorMS, anchorMS),
		attribute.Int(resourceToCodeAttrAnchorCandidates, candidates),
	}
	if start != nil && start.Label != "" {
		attrs = append(attrs, attribute.String(resourceToCodeAttrStartLabel, start.Label))
	}
	trace.SpanFromContext(ctx).SetAttributes(attrs...)
	return anchorMS
}

// resourceToCodeTraversal is the #7931 option-C stage timer for one
// trace-resource-to-code traversal. It opens the
// query.resource_to_code.traversal span, times the graph stage (traversal
// build plus the bounded graph run), and records
// eshu_dp_query_resource_to_code_traversal_duration_seconds. The traversal
// statements and the response are unchanged; only stage timing is observed.
//
// The timer lives beside the page-bound helpers because every count it
// reports is a bound of the same bounded page: the requested max depth and
// limit, the rows the traversal expanded, the rows the page returned, and
// the depth the traversal reached.
type resourceToCodeTraversal struct {
	span  trace.Span
	ctx   context.Context
	begin time.Time
	label string
}

// startResourceToCodeTraversal opens the traversal stage span with the
// closed request-shape facts (start label, max depth, limit, offset, scoped). It
// returns the request carrying the traversal context — the bounded graph
// read runs under it so graph-read spans nest under the traversal, and
// downstream error/cancel reporting attributes to it — plus the stage timer,
// which the caller must End (usually deferred).
func startResourceToCodeTraversal(r *http.Request, label string, maxDepth, limit, offset int, scoped bool) (*http.Request, *resourceToCodeTraversal) {
	ctx, span := queryHandlerTracer.Start(r.Context(), telemetry.SpanQueryResourceToCodeTraversal)
	span.SetAttributes(
		attribute.String(resourceToCodeAttrStartLabel, label),
		attribute.Int(resourceToCodeAttrMaxDepth, maxDepth),
		attribute.Int(resourceToCodeAttrLimit, limit),
		attribute.Int(resourceToCodeAttrOffset, offset),
		attribute.Bool(resourceToCodeAttrScoped, scoped),
	)
	return r.WithContext(ctx), &resourceToCodeTraversal{span: span, ctx: ctx, begin: time.Now(), label: label}
}

// Context returns the traversal stage context for the bounded graph run.
func (t *resourceToCodeTraversal) Context() context.Context {
	return t.ctx
}

// End closes the traversal span.
func (t *resourceToCodeTraversal) End() {
	t.span.End()
}

// ObserveRun records one graph run on the span and the duration histogram.
// outcome is error when the run failed, in which case rows is nil and the
// expanded count and reached depth record zero. A nil Instruments or a nil
// histogram records no metric, so handlers built without the telemetry
// stack keep working; the span attributes are always set.
func (t *resourceToCodeTraversal) ObserveRun(ctx context.Context, instruments *telemetry.Instruments, rows []map[string]any, runErr error) {
	outcome := resourceToCodeOutcomeOK
	if runErr != nil {
		outcome = resourceToCodeOutcomeError
	}
	elapsed := time.Since(t.begin)
	t.span.SetAttributes(
		attribute.Int(resourceToCodeAttrRowsExpanded, len(rows)),
		attribute.Int(resourceToCodeAttrMaxDepthReached, maxResourceToCodeDepth(rows)),
		attribute.Float64(resourceToCodeAttrTraversalMS, float64(elapsed.Nanoseconds())/1e6),
		attribute.String(resourceToCodeAttrOutcome, outcome),
	)
	if instruments == nil || instruments.QueryResourceToCodeTraversalDuration == nil {
		return
	}
	instruments.QueryResourceToCodeTraversalDuration.Record(ctx, elapsed.Seconds(),
		metric.WithAttributes(
			telemetry.AttrRoute(ownership.RouteTraceResourceToCode),
			telemetry.AttrNodeLabel(t.label),
			telemetry.AttrOutcome(outcome),
		))
}

// SetReturned records the shaped page size on the span once paths are built.
func (t *resourceToCodeTraversal) SetReturned(n int) {
	t.span.SetAttributes(attribute.Int(resourceToCodeAttrRowsReturned, n))
}

// maxResourceToCodeDepth returns the greatest depth across raw traversal
// rows, or zero when the traversal expanded nothing.
func maxResourceToCodeDepth(rows []map[string]any) int {
	max := 0
	for _, row := range rows {
		if depth := querycontract.IntVal(row, "depth"); depth > max {
			max = depth
		}
	}
	return max
}

// normalizeResourceToCodeBounds defaults and clamps max_depth (default 8,
// cap 20; the <= 0 default makes a < 1 floor unreachable), normalizes limit,
// and rejects an out-of-range offset for trace_resource_to_code.
func normalizeResourceToCodeBounds(maxDepth, limit, offset int) (int, int, error) {
	if maxDepth <= 0 {
		maxDepth = 8
	}
	if maxDepth > 20 {
		maxDepth = 20
	}
	if err := validateImpactOffset(offset); err != nil {
		return 0, 0, err
	}
	return maxDepth, normalizeImpactListLimit(limit), nil
}

// attachFirstPageReverseProvenance runs the start-anchored reverse provenance
// enrichment only on the first page. It appends derived paths to the page, so
// running it on a later offset page would repeat them on every page; anchor
// enrichment therefore rides page one (#12741).
func attachFirstPageReverseProvenance(
	ctx context.Context,
	graph querycontract.GraphQuery,
	checker ownership.Checker,
	access querycontract.RepositoryAccessFilter,
	start *deployment.ResolvedImpactAnchor,
	offset int,
	limit int,
	resp map[string]any,
	paths *[]map[string]any,
) error {
	if offset > 0 {
		return nil
	}
	return reverse.AttachReverseTraceProvenance(ctx, graph, checker, access, start, limit, resp, paths)
}

// runTraceToCodePathQuery runs the bounded trace_resource_to_code traversal
// from the resolved start anchor. The start pattern and its bound value come
// from the same anchor (Pattern and AnchorValue), so a CloudResource with a uid
// seeds the traversal through the uid unique constraint (#12428).
//
// Offset counts raw traversal rows in (depth, repo_name, repo_id) order: the
// read probes offset+limit+1 rows, the page is the raw rows at
// [offset, offset+limit), and only then does the scoped interior filter drop
// rows. A filtered page can be short or empty, but the continuation (the
// returned consumed count) always advances past every raw row the page
// judged, so a scoped walk never dead-ends or repeats a row. This exposes the
// raw count the way truncated already does. A full probe (rawSaturated)
// drives the continuation; truncated is rawSaturated or a capped ownership
// check, so a capped last raw page reports truncated without naming a
// next_offset that could only return an empty page (#12741).
func (h *Handler) runTraceToCodePathQuery(
	w http.ResponseWriter,
	r *http.Request,
	checker ownership.Checker,
	access querycontract.RepositoryAccessFilter,
	start *deployment.ResolvedImpactAnchor,
	maxDepth int,
	offset int,
	limit int,
	anchorMS float64,
) (paths []map[string]any, rawSaturated, truncated bool, consumed int, handled bool) {
	window := offset + limit
	r, traversal := startResourceToCodeTraversal(r, start.Label, maxDepth, limit, offset, access.Scoped())
	defer traversal.End()
	traversal.span.SetAttributes(
		attribute.String(resourceToCodeAttrAnchorOutcome, resourceToCodeAnchorOutcomeResolved),
		attribute.Float64(resourceToCodeAttrAnchorMS, anchorMS),
	)
	cypher := fmt.Sprintf(deployment.ImpactRepoPathCypher, start.Pattern("start", "start_id"), maxDepth)
	params := map[string]any{"start_id": start.AnchorValue(), "limit": window + 1}
	if access.Scoped() {
		cypher = fmt.Sprintf(deployment.ImpactScopedRepoPathCypher, start.Pattern("start", "start_id"), maxDepth)
		params["allowed_repository_ids"], params["allowed_scope_ids"] = ownership.TerminalGrantParams(access)
	}
	rows, rerr := h.Neo4j.Run(traversal.Context(), cypher, params)
	if rerr != nil {
		traversal.ObserveRun(r.Context(), h.Instruments, nil, rerr)
		if tracing.WriteGraphReadError(w, r, rerr, "platform_impact.resource_to_code") {
			return nil, false, false, 0, true
		}
		tracing.WriteServerFailure(w, r, rerr, http.StatusInternalServerError, resourceToCodePathsFailedMessage)
		return nil, false, false, 0, true
	}
	traversal.ObserveRun(r.Context(), h.Instruments, rows, nil)
	rawSaturated = len(rows) > window
	truncated = rawSaturated
	rawPage, _ := pageImpactRows(rows, offset, limit, false)
	trimmed := rawPage
	if access.Scoped() {
		var capped bool
		var err error
		trimmed, capped, err = checker.FilterRows(r.Context(), access, rawPage, func(row map[string]any) []ownership.Node {
			nodes := ownership.FromIdentities(h.pathProbe().PathNodes(row["ns"]))
			if start.Label == "ContainerImage" && len(nodes) > 0 && isAdmittedStartContainerImage(start, nodes[0]) {
				return nodes[1:]
			}
			return nodes
		})
		if err != nil {
			if tracing.WriteGraphReadError(w, r, err, "platform_impact.resource_to_code") {
				return nil, false, false, 0, true
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resourceToCodeOwnershipFailedMessage)
			return nil, false, false, 0, true
		}
		truncated = truncated || capped
	}
	paths = make([]map[string]any, 0, len(trimmed))
	for _, row := range trimmed {
		repoID := querycontract.StringVal(row, "repo_id")
		if repoID == "" {
			continue
		}
		paths = append(paths, map[string]any{
			"repo_id":   repoID,
			"repo_name": querycontract.StringVal(row, "repo_name"),
			"depth":     querycontract.IntVal(row, "depth"),
			"hops":      h.pathProbe().TraceHops(row["rels"]),
		})
	}
	traversal.SetReturned(len(paths))
	return paths, rawSaturated, truncated, len(rawPage), false
}

func isAdmittedStartContainerImage(start *deployment.ResolvedImpactAnchor, node ownership.Node) bool {
	if start == nil || start.Label != "ContainerImage" {
		return false
	}
	startKey := querycontract.FirstNonEmptyString(start.UID, start.ID)
	nodeKey := querycontract.FirstNonEmptyString(node.UID, node.ID)
	return startKey != "" && startKey == nodeKey
}
