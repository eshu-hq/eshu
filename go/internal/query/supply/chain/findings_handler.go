// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/detail"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

// supplyChainImpactFindingsOperation names the log.Operation attribute on
// every stage event this route emits (query_timing.go).
const supplyChainImpactFindingsOperation = "supply_chain_impact_findings_list"

// Fixed failure messages for the impact-findings route (#7674). The three
// probe messages name the probe step and are shared with the explanation
// route, which runs the same probes; the response body is never err.Error().
const (
	impactFindingsReadFailedMessage     = "supply-chain impact findings read failed"
	cloudRuntimeProbeFailedMessage      = "supply-chain impact runtime evidence probe failed"
	kubernetesRuntimeProbeFailedMessage = "supply-chain impact kubernetes runtime evidence probe failed"
	runtimeContextProbeFailedMessage    = "supply-chain impact runtime context probe failed"
)

func (h *Handler) listImpactFindings(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQuerySupplyChainImpactFindings,
		"GET /api/v0/supply-chain/impact/findings",
		ImpactFindingsCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), ImpactFindingsCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"supply-chain impact findings require the Postgres reducer read model",
			querycontract.ErrorCodeUnsupportedCapability,
			ImpactFindingsCapability,
			h.profile(),
			querycontract.RequiredProfile(ImpactFindingsCapability),
		)
		return
	}
	limit, ok := impact.RequiredFindingLimit(w, r)
	if !ok {
		return
	}
	profile, ok := impact.RequestedProfile(w, r)
	if !ok {
		return
	}
	detailMode, ok := detail.ParseFindingsDetail(querycontract.QueryParam(r, "detail"))
	if !ok {
		querycontract.WriteErrorEnvelope(w, r, http.StatusBadRequest, &querycontract.ErrorEnvelope{
			Code:       querycontract.ErrorCodeInvalidArgument,
			Message:    detail.InvalidMessage,
			Capability: ImpactFindingsCapability,
		})
		return
	}
	if !impact.RejectUnsupportedVulnerabilityScannerFilters(w, r, impact.FindingsScannerFilters()) {
		return
	}
	advisoryID := querycontract.QueryParam(r, "advisory_id")
	if advisoryID == "" {
		advisoryID = impact.FirstNonEmptyQueryParam(r, "ghsa_id", "osv_id")
	}
	severity, ok := impact.ParseScannerSeverity(w, r)
	if !ok {
		return
	}
	priorityBucket, minPriorityScore, sort, err := impact.PriorityFilter(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	suppressionState := querycontract.QueryParam(r, "suppression_state")
	if suppressionState != "" && !impact.IsSupportedSuppressionState(suppressionState) {
		querycontract.WriteError(w, http.StatusBadRequest, "suppression_state must be one of active, not_affected, accepted_risk, false_positive, ignored, expired, provider_dismissed, scope_mismatch, advisory_retracted")
		return
	}
	includeSuppressed, ok := impact.ParseIncludeSuppressed(w, r)
	if !ok {
		return
	}
	// KEV and reachability are rank filters on the picked row (#12259): they
	// narrow the page exactly as they narrow the count, but they never satisfy
	// the scope anchor below on their own.
	kev, err := impact.ParseKEVFilter(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	reachability, err := impact.ParseReachabilityFilter(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Resolve scoped-token grants before any reducer or readiness store read.
	// An empty grant returns the bounded zero-findings page without touching
	// the impact, readiness, or repository-selector stores so a scoped caller
	// with no authorized repositories cannot probe cross-tenant evidence.
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		h.writeEmptyImpactFindingsPage(w, r, limit, profile, detailMode)
		return
	}
	repositoryID, ok := h.resolveSupplyChainImpactRepositorySelector(w, r, querycontract.QueryParam(r, "repository_id"), access, ImpactFindingsCapability)
	if !ok {
		return
	}
	filter := impact.FindingFilter{
		CVEID:             querycontract.QueryParam(r, "cve_id"),
		AdvisoryID:        advisoryID,
		PackageID:         querycontract.QueryParam(r, "package_id"),
		RepositoryID:      repositoryID,
		SubjectDigest:     querycontract.QueryParam(r, "subject_digest"),
		ImageRef:          querycontract.QueryParam(r, "image_ref"),
		Status:            querycontract.QueryParam(r, "impact_status"),
		Ecosystem:         querycontract.QueryParam(r, "ecosystem"),
		WorkloadID:        querycontract.QueryParam(r, "workload_id"),
		ServiceID:         querycontract.QueryParam(r, "service_id"),
		Environment:       querycontract.QueryParam(r, "environment"),
		Severity:          severity,
		DetectionProfile:  impact.FilterProfile(profile),
		PriorityBucket:    priorityBucket,
		MinPriorityScore:  minPriorityScore,
		Sort:              sort,
		SuppressionState:  suppressionState,
		IncludeSuppressed: includeSuppressed,
		KEV:               kev,
		Reachability:      reachability,
		AfterFindingID:    querycontract.QueryParam(r, "after_finding_id"),
		Limit:             limit + 1,
	}
	if access.Scoped() {
		filter.AllowedRepositoryIDs = append([]string(nil), access.AllowedRepositoryIDs...)
		filter.AllowedScopeIDs = append([]string(nil), access.AllowedScopeIDs...)
	}
	if !filter.HasScope() {
		querycontract.WriteError(w, http.StatusBadRequest, "cve_id, advisory_id, package_id, repository_id, subject_digest, image_ref, impact_status, ecosystem, workload_id, service_id, environment, severity, priority_bucket, or min_priority_score > 0 is required")
		return
	}
	if h.ImpactFindings == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"supply-chain impact findings require the Postgres reducer read model",
			querycontract.ErrorCodeBackendUnavailable,
			ImpactFindingsCapability,
			h.profile(),
			querycontract.RequiredProfile(ImpactFindingsCapability),
		)
		return
	}

	// #7007: stage-level timing for each backing read this route issues, so
	// an operator can attribute request latency to a specific Postgres query
	// or graph probe instead of seeing only the route's total duration.
	findingsTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainImpactFindingsOperation, filter.RepositoryID, "impact_findings_query")
	// #7545, #11493: scope the stage accumulator and read-route observer to
	// this read only, so the Done line names the reader stages and read_route
	// this findings query used without leaking onto sibling probes.
	readCtx, readerTimings := db.WithStageTimings(r.Context())
	readCtx, routeObserver := impact.WithReadRouteObserver(readCtx)
	rows, err := h.ImpactFindings.ListSupplyChainImpactFindings(readCtx, filter)
	doneAttrs := append(readerStageAttrs(readerTimings), readRouteAttrs(routeObserver)...)
	doneAttrs = append(doneAttrs, slog.Int("rows_fetched", len(rows)), slog.Bool("error", err != nil))
	findingsTimer.Done(r.Context(), doneAttrs...)
	if err != nil {
		// #7548: a stale or timed-out guarded PostgreSQL reader answers the
		// retryable 503 envelope, like the runtime probes below. The mapped
		// verdict is not a handler-owned 500, so it returns before
		// writeStageFailure.
		if querycontract.WriteGraphReadError(w, r, err, ImpactFindingsCapability) {
			return
		}
		// #10880 PR-B2a: a granted call the supports table cannot serve
		// exactly answers 503, never the winners row or an approximate page.
		if errors.Is(err, impact.ErrFindingSupportsUnavailable) {
			h.writeImpactFindingsSupportsUnavailable(w, r)
			return
		}
		writeStageFailure(w, r, findingsTimer, err, impactFindingsReadFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	// #5452: promote findings whose subject digest is observed running on a
	// live cloud resource (ECS task / image-package Lambda) to the
	// runtime_confirmed deployment_truth_tier, naming the running resource. The
	// indexed owner-ledger read is current-inventory + scope authorized (stale
	// or cross-scope resources never promote a finding) and bounded to the
	// page's digests. A probe error fails the request rather than serving a
	// false config_only tier for a vulnerability that is actually running.
	cloudRuntimeTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainImpactFindingsOperation, filter.RepositoryID, "cloud_runtime_evidence")
	cloudRuntimeErr := h.applySupplyChainCloudRuntimeEvidence(r.Context(), access, rows)
	cloudRuntimeTimer.Done(r.Context(), slog.Bool("error", cloudRuntimeErr != nil))
	if cloudRuntimeErr != nil {
		if querycontract.WriteGraphReadError(w, r, cloudRuntimeErr, ImpactFindingsCapability) {
			return
		}
		writeStageFailure(w, r, cloudRuntimeTimer, cloudRuntimeErr, cloudRuntimeProbeFailedMessage)
		return
	}
	// #5834: independently probe exact RUNS_IMAGE digest edges and gate each
	// graph candidate through current, caller-authorized workload-owner and edge
	// generations before allowing it to become live deployment evidence.
	k8sRuntimeTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainImpactFindingsOperation, filter.RepositoryID, "kubernetes_runtime_evidence")
	k8sRuntimeErr := h.applySupplyChainKubernetesRuntimeEvidence(r.Context(), access, rows)
	k8sRuntimeTimer.Done(r.Context(), slog.Bool("error", k8sRuntimeErr != nil))
	if k8sRuntimeErr != nil {
		if querycontract.WriteGraphReadError(w, r, k8sRuntimeErr, ImpactFindingsCapability) {
			return
		}
		writeStageFailure(w, r, k8sRuntimeTimer, k8sRuntimeErr, kubernetesRuntimeProbeFailedMessage)
		return
	}
	// #5746: resolve each finding's runtime context (workloads, services,
	// deployments, environments, catalog refs) from its repository_id at READ
	// time and attach it as a labeled `runtime_context` block — never by
	// backfilling the baked workload_ids/service_ids/environments fields.
	// Filters resolve the same current mappings independently in SQL (#5747).
	// The probe fails loud on error: graph sentinels map to the
	// bounded retryable envelope (503/504) via querycontract.WriteGraphReadError, while
	// Postgres store errors fall to a plain 500 — serving an empty context
	// after a failed read would be indistinguishable from "nothing runs this"
	// on a security surface, so no failure path returns a false empty.
	runtimeContextTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainImpactFindingsOperation, filter.RepositoryID, "runtime_context")
	runtimeContextErr := h.applySupplyChainRuntimeContext(r.Context(), rows, access)
	runtimeContextTimer.Done(r.Context(), slog.Bool("error", runtimeContextErr != nil))
	if runtimeContextErr != nil {
		if querycontract.WriteGraphReadError(w, r, runtimeContextErr, ImpactFindingsCapability) {
			return
		}
		writeStageFailure(w, r, runtimeContextTimer, runtimeContextErr, runtimeContextProbeFailedMessage)
		return
	}
	resolvedContextCount := 0
	resolvedWorkloadCount := 0
	for _, row := range rows {
		if row.RuntimeContext == nil {
			continue
		}
		resolvedContextCount++
		resolvedWorkloadCount += len(row.RuntimeContext.WorkloadIDs)
	}
	span.SetAttributes(
		attribute.Int("eshu.query.runtime_context_findings", resolvedContextCount),
		attribute.Int("eshu.query.runtime_context_workloads", resolvedWorkloadCount),
	)
	results := make([]packet.FindingResult, 0, len(rows))
	for i := range rows {
		results = append(results, impact.BuildFindingResult(&rows[i]))
	}
	var hydrationOmissions []querycontract.TruthOmission
	if err := detail.HydrateRepositoryNames(r.Context(), h.Content, results); err != nil {
		span.RecordError(err)
		if h.Logger != nil {
			h.Logger.WarnContext(r.Context(), "supply-chain impact findings repository name hydration failed",
				slog.String("error", err.Error()),
				slog.Int("results_count", len(results)),
			)
		}
		hydrationOmissions = append(hydrationOmissions, querycontract.TruthOmission{
			Section: "findings.repository_name",
			Detail:  "repository_name hydration failed; repository_id values are still present",
			Total:   len(results),
		})
	}
	projectedFindings, detailOmissions := detail.ProjectFindingResults(results, detailMode)
	scope := packet.TargetScope{
		CVEID:         filter.CVEID,
		AdvisoryID:    filter.AdvisoryID,
		PackageID:     filter.PackageID,
		RepositoryID:  filter.RepositoryID,
		SubjectDigest: filter.SubjectDigest,
		ImageRef:      filter.ImageRef,
		Ecosystem:     filter.Ecosystem,
		WorkloadID:    filter.WorkloadID,
		ServiceID:     filter.ServiceID,
		Environment:   filter.Environment,
		Severity:      filter.Severity,
		Status:        filter.Status,
	}
	readinessTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainImpactFindingsOperation, filter.RepositoryID, "readiness_snapshot")
	snapshot, readinessErr := h.readSupplyChainImpactReadinessSnapshot(r, scope)
	doneReadinessStage(r.Context(), readinessTimer, readinessErr, len(snapshot.EvidenceSources))
	var readiness packet.ReadinessEnvelope
	if readinessErr != nil {
		// Readiness lookup failed (transient Postgres error, statement
		// timeout, etc.). Do not drop the already-fetched findings page:
		// return the findings with a `readiness_unavailable` envelope so
		// callers cannot misread zero findings as safe and can retry the
		// readiness lookup separately.
		readiness = packet.BuildReadinessUnavailable(scope, results, truncated)
	} else {
		readiness = packet.BuildReadiness(scope, results, truncated, snapshot)
	}
	const suggestedRollupTool = "count_supply_chain_impact_findings"
	hasCursor := filter.AfterFindingID != ""
	var nextArgs map[string]any
	body := map[string]any{
		"findings":          projectedFindings,
		"count":             len(results),
		"detail":            detailMode,
		"limit":             limit,
		"truncated":         truncated,
		"detection_profile": profile,
		"readiness":         readiness,
	}
	if detailMode != detail.ModeFull && len(detailOmissions) > 0 {
		body["detail_drilldown"] = detail.Drilldown()
	}
	if truncated && len(results) > 0 {
		lastID := results[len(results)-1].FindingID
		body["next_cursor"] = map[string]string{
			"after_finding_id": lastID,
		}
		nextArgs = map[string]any{
			"after_finding_id": lastID,
		}
	}
	body["pagination"] = h.buildImpactFindingsPagination(r.Context(), filter, len(results), limit, hasCursor, truncated, nextArgs, suggestedRollupTool)
	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		ImpactFindingsCapability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from reducer-owned impact facts; CVSS, EPSS, KEV, reachability, missing evidence, and readiness coverage remain separate",
	)
	if len(detailOmissions) > 0 || len(hydrationOmissions) > 0 {
		truth.Omissions = append(append([]querycontract.TruthOmission(nil), detailOmissions...), hydrationOmissions...)
	}
	// When the list is served from the maintained winners read model (#3389
	// Phase 2 gate), report its freshness from the maintainer watermark so a
	// resweep cadence lag, an unpopulated table, or a probe failure is never
	// served as fresh truth. The legacy live read is always current and leaves
	// the envelope fresh; the probe costs nothing there.
	if watermark, freshnessErr, ok := h.impactFindingsFreshness(r.Context(), filter); ok {
		applyWinnersFreshness(truth, watermark, freshnessErr, time.Now())
		if freshnessErr != nil {
			// The findings page already succeeded; only the freshness probe
			// failed. Record it for triage but still serve the page (with an
			// unavailable freshness state rather than a false fresh).
			span.RecordError(freshnessErr)
		}
	}
	span.SetAttributes(attribute.String("eshu.query.freshness_state", string(truth.Freshness.State)))
	querycontract.WriteSuccess(w, r, http.StatusOK, body, truth)
}

// supplyChainImpactRoutedFreshnessReader is the optional capability a store
// exposes when it answers some calls from a read model that is always current
// (the supports table, #10880 PR-B2a): it reports the freshness of the model that
// answered the filter, so a supports-served call is not downgraded by the winners
// watermark. A store without it keeps the unconditional winners probe below.
type supplyChainImpactRoutedFreshnessReader interface {
	SupplyChainImpactFreshness(context.Context, impact.FindingFilter) (impact.WinnersFreshness, error)
}

// impactFindingsFreshness reports the freshness of the read model that answered
// filter. ok is false when the store reports no freshness at all.
func (h *Handler) impactFindingsFreshness(ctx context.Context, filter impact.FindingFilter) (fr impact.WinnersFreshness, err error, ok bool) {
	if routed, has := h.ImpactFindings.(supplyChainImpactRoutedFreshnessReader); has {
		fr, err = routed.SupplyChainImpactFreshness(ctx, filter)
		return fr, err, true
	}
	if reader, has := h.ImpactFindings.(supplyChainImpactWinnersFreshnessReader); has {
		fr, err = reader.SupplyChainImpactWinnersWatermark(ctx)
		return fr, err, true
	}
	return impact.WinnersFreshness{}, nil, false
}

// supplyChainImpactWinnersFreshnessReader is the optional capability the
// impact-findings store implements when it can report the maintained winners
// read-model watermark. The handler type-asserts it so the legacy store (or a
// test double) that does not implement it simply keeps the fresh envelope.
type supplyChainImpactWinnersFreshnessReader interface {
	SupplyChainImpactWinnersWatermark(context.Context) (impact.WinnersFreshness, error)
}

// supplyChainImpactWinnersFreshnessWindow bounds how long after the last winners
// resweep the read model is still considered fresh. The reducer maintainer
// waits ~30s between resweeps and each one stamps the singleton watermark, whether
// or not it changed a row; the winner rows' own materialized_at only tracks their
// last content change. A healthy watermark's age is therefore the wait plus the
// resweep time, and the window leaves headroom for a slow resweep or a transient
// lease handoff. A watermark older than this means the maintainer is not keeping
// the read model current, so the read is reported stale (reducer_backlog) instead
// of served as fresh truth.
const supplyChainImpactWinnersFreshnessWindow = impact.WinnersFreshnessWindow

// applyWinnersFreshness downgrades the truth envelope when the impact-findings
// list is served from the maintained winners read model and that model is behind,
// unpopulated, or could not be probed. It is a no-op on the legacy live read
// (always current) and when the model is fresh. now is injected for deterministic
// tests.
func applyWinnersFreshness(truth *querycontract.TruthEnvelope, fr impact.WinnersFreshness, probeErr error, now time.Time) {
	if truth == nil || !fr.ServingFromWinners {
		return
	}
	if probeErr != nil {
		truth.Freshness = querycontract.TruthFreshness{
			State:  querycontract.FreshnessUnavailable,
			Detail: "could not determine supply-chain impact winners read-model freshness",
		}
		return
	}
	if !fr.Present {
		// No maintainer watermark at all: the reducer has never reswept the read
		// model. A resweep that produced zero winners still stamps the watermark,
		// so this is the genuine never-populated case, not a zero-findings corpus.
		truth.Freshness = querycontract.TruthFreshness{
			State:  querycontract.FreshnessBuilding,
			Detail: "supply-chain impact winners read model has not been materialized by the reducer maintainer yet",
		}
		querycontract.WithFreshnessCause(truth, querycontract.FreshnessCauseReducerBacklog)
		return
	}
	materializedAt := fr.MaterializedAt.UTC()
	observedAt := materializedAt.Format(time.RFC3339)
	if now.UTC().Sub(materializedAt) <= supplyChainImpactWinnersFreshnessWindow {
		// Fresh, but surface the watermark so consumers see when the read model
		// was last resweep'd.
		truth.Freshness.ObservedAt = observedAt
		return
	}
	truth.Freshness = querycontract.TruthFreshness{
		State:      querycontract.FreshnessStale,
		ObservedAt: observedAt,
		Detail:     "supply-chain impact winners read model is behind its maintainer resweep cadence",
	}
	querycontract.WithFreshnessCause(truth, querycontract.FreshnessCauseReducerBacklog)
}

func (h *Handler) readSupplyChainImpactReadinessSnapshot(
	r *http.Request,
	scope packet.TargetScope,
) (packet.ReadinessSnapshot, error) {
	if h.Readiness == nil {
		return packet.ReadinessSnapshot{}, nil
	}
	return h.Readiness.ReadSupplyChainImpactReadiness(r.Context(), impact.ReadinessQuery(scope))
}

func (h *Handler) buildImpactFindingsPagination(
	ctx context.Context,
	filter impact.FindingFilter,
	returned int,
	limit int,
	hasCursor bool,
	truncated bool,
	nextArgs map[string]any,
	suggestedRollupTool string,
) pagination.Metadata {
	if !truncated && !hasCursor {
		return pagination.CursorExact(returned, limit, returned, false, false, nil, suggestedRollupTool)
	}
	if h != nil && h.ImpactAggregates != nil {
		aggFilter := impact.AggregateFilter{
			CVEID:                filter.CVEID,
			AdvisoryID:           filter.AdvisoryID,
			PackageID:            filter.PackageID,
			RepositoryID:         filter.RepositoryID,
			SubjectDigest:        filter.SubjectDigest,
			ImageRef:             filter.ImageRef,
			Status:               filter.Status,
			Ecosystem:            filter.Ecosystem,
			WorkloadID:           filter.WorkloadID,
			ServiceID:            filter.ServiceID,
			Environment:          filter.Environment,
			Severity:             filter.Severity,
			DetectionProfile:     filter.DetectionProfile,
			PriorityBucket:       filter.PriorityBucket,
			MinPriorityScore:     filter.MinPriorityScore,
			SuppressionState:     filter.SuppressionState,
			IncludeSuppressed:    filter.IncludeSuppressed,
			KEV:                  filter.KEV,
			Reachability:         filter.Reachability,
			AllowedRepositoryIDs: filter.AllowedRepositoryIDs,
			AllowedScopeIDs:      filter.AllowedScopeIDs,
		}
		countTimer := startSupplyChainQueryStage(ctx, h.Logger, supplyChainImpactFindingsOperation, filter.RepositoryID, "impact_findings_count")
		count, err := h.ImpactAggregates.CountSupplyChainImpactFindings(ctx, aggFilter)
		donePaginationCountStage(ctx, countTimer, err, count.TotalFindings)
		if err == nil {
			return pagination.CursorExact(returned, limit, count.TotalFindings, hasCursor, truncated, nextArgs, suggestedRollupTool)
		}
	}
	return pagination.CursorLowerBound(returned, limit, hasCursor, truncated, nextArgs, suggestedRollupTool)
}
