// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/buildinfo"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

const (
	statusListDefaultLimit = 100
	statusListMaxLimit     = 500
)

// Fixed client-facing messages for status snapshot read failures (#7674).
// Each route has its own constant, so the body alone says which read failed.
// A status reader error can quote SQL, relation names, hosts, and connection
// settings, so it goes on the request span, never into the body. The status
// snapshot reads through the guarded PostgreSQL reader, so each failure site
// first answers a stale or timed-out reader with the retryable 503 under the
// route's capability-matrix key (#8227), which the error envelope names.
const (
	pipelineStatusReadFailedMessage  = "pipeline status read failed"
	collectorStatusReadFailedMessage = "collector status read failed"
	ingesterStatusReadFailedMessage  = "ingester status read failed"
	indexStatusReadFailedMessage     = "index status read failed"
	// indexStatusRepositoryCountFailedMessage is the fixed body of a failed
	// unscoped index-status graph repository count (#8395). A failed count
	// must surface instead of reading as an empty index, the same mapping
	// the scoped path of this route uses.
	indexStatusRepositoryCountFailedMessage = "index status repository count failed"
)

// Capability-matrix keys for the root status read routes (#8227). Each names
// the key a reader-fence 503 carries in error.capability, the operator signal
// for which route a stale or timed-out reader fenced. The index key covers
// the unscoped snapshot read and both the scoped and unscoped graph counts.
const (
	pipelineStatusCapability  = "operations.pipeline_status"
	collectorStatusCapability = "operations.collector_status"
	ingesterStatusCapability  = "operations.ingester_status"
	indexStatusCapability     = "operations.index_status"
)

// errIndexStatusRepositoryCountNoRow is the server fault recorded on the
// request span when the unscoped repository count answers no row. A count
// query always returns exactly one row, so there is no backend error of its
// own and this sentinel stands in for one.
var errIndexStatusRepositoryCountNoRow = errors.New("index status repository count query returned no row")

// StatusHandler provides HTTP endpoints for pipeline status queries.
type StatusHandler struct {
	Neo4j GraphQuery
	// GraphBackend names the configured graph backend. The hosted-readiness
	// legacy workload check runs only on GraphBackendNeo4j, the backend it was
	// tested on; on any other value (including the zero value) it reports
	// unknown.
	GraphBackend GraphBackend
	DB           *sql.DB
	StatusReader status.Reader
	// Retirements reads the tombstone aggregate behind the index-status
	// repository_retirements block (#7766). Nil omits both retirement
	// blocks and skips the by-state graph read, keeping the historical
	// payload exactly.
	Retirements status.IndexRetirementReader
	// GovernanceAudit serves the governance-route audit-summary leg
	// through the versioned #9669 D6 admission contract, never a
	// direct audit-summary handle. The pin re-declares exactly the
	// Summary read, so every GovernanceAuditSummaryReader satisfier
	// (including the Postgres audit reader behind the cmd wiring)
	// wires unchanged while the dest side cites the pin. The
	// satellite W8a lane terminates this leg through this pin (not
	// the eshu-api#71/G4 residual relay): the core tree serves the
	// Summary port, and the residual path covers nothing this leg
	// admits through.
	GovernanceAudit StatusGovernanceReadAdmission
	Profile         QueryProfile
	Governance      GovernanceStatusConfig
	// LiveActivity reads the bounded in-flight work-item read model for GET
	// /api/v0/status/operations (#5137). Nil is treated as not-configured
	// (503), matching the StatusReader-nil check on every other status route.
	LiveActivity LiveActivityReader
	// NarrationPosture is an optional func that returns the current governed
	// answer-narration posture. When non-nil it overrides the DB-derived
	// AnswerNarration field from the status report, so that GET
	// /api/v0/status/answer-narration reflects the real governed posture
	// rather than a static default. When nil, the handler falls back to
	// status.DefaultAnswerNarrationStatus (Unavailable/disabled).
	NarrationPosture func() status.AnswerNarrationStatus
}

// Mount registers status query routes on the given mux.
func (h *StatusHandler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/status/pipeline", h.getPipelineStatus)
	mux.HandleFunc("GET /api/v0/status/operator-control-plane", h.getOperatorControlPlane)
	mux.HandleFunc("GET /api/v0/status/operations", h.getOperations)
	mux.HandleFunc("GET /api/v0/status/freshness-causality", h.getFreshnessCausality)
	mux.HandleFunc("GET /api/v0/status/collectors", h.listCollectors)
	mux.HandleFunc("GET /api/v0/status/ingesters", h.listIngesters)
	mux.HandleFunc("GET /api/v0/status/ingesters/{ingester}", h.getIngesterStatus)
	mux.HandleFunc("GET /api/v0/collectors", h.listCollectors)
	mux.HandleFunc("GET /api/v0/ingesters", h.listIngesters)
	mux.HandleFunc("GET /api/v0/ingesters/{ingester}", h.getIngesterStatus)
	mux.HandleFunc("GET /api/v0/status/index", h.serveIndexStatus)
	mux.HandleFunc("GET /api/v0/index-status", h.serveIndexStatus)
	mux.HandleFunc("GET /api/v0/status/hosted-readiness", h.getHostedReadiness)
	mux.HandleFunc("GET /api/v0/status/collector-readiness", h.getCollectorReadiness)
	mux.HandleFunc("GET /api/v0/collector-readiness", h.getCollectorReadiness)
	mux.HandleFunc("GET /api/v0/status/governance", h.getGovernanceStatus)
	mux.HandleFunc("GET /api/v0/status/semantic-extraction", h.getSemanticExtractionStatus)
	mux.HandleFunc("GET /api/v0/status/answer-narration", h.getAnswerNarrationStatus)
}

// getPipelineStatus returns the full pipeline status report from Postgres.
func (h *StatusHandler) getPipelineStatus(w http.ResponseWriter, r *http.Request) {
	if h.StatusReader == nil {
		WriteError(w, http.StatusServiceUnavailable, "status reader not configured")
		return
	}

	opts := status.DefaultOptions()
	raw, report, err := loadStatusReportFiltered(r.Context(), h.StatusReader, time.Now(), opts, pipelineStatusSelection())
	if err != nil {
		if WriteGraphReadError(w, r, err, pipelineStatusCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, pipelineStatusReadFailedMessage)
		return
	}

	WriteJSON(w, http.StatusOK, statusReportToMapWithRaw(report, raw))
}

// listCollectors returns registered collectors plus direct runtime status evidence.
func (h *StatusHandler) listCollectors(w http.ResponseWriter, r *http.Request) {
	if h.StatusReader == nil {
		WriteError(w, http.StatusServiceUnavailable, "status reader not configured")
		return
	}
	limit, offset, errMsg := parseStatusListPageParams(r, statusListDefaultLimit, statusListMaxLimit)
	if errMsg != "" {
		WriteError(w, http.StatusBadRequest, errMsg)
		return
	}

	_, report, err := loadStatusReportFiltered(r.Context(), h.StatusReader, time.Now(), status.DefaultOptions(), operatorStatusSelection())
	if err != nil {
		if WriteGraphReadError(w, r, err, collectorStatusCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, collectorStatusReadFailedMessage)
		return
	}

	runtimes := collector.RuntimeStatuses(report.CollectorEvidence())
	collectors := collectorRuntimeStatusesToSlice(runtimes)
	if scopedAuthContext(r.Context()) {
		collectors = scopedCollectorRuntimeStatusesToSlice(runtimes)
	}
	total := len(collectors)
	start := min(offset, total)
	end := min(start+limit, total)
	page := collectors[start:end]
	truncated := end < total

	WriteJSON(w, http.StatusOK, map[string]any{
		"version":              buildinfo.AppVersion(),
		"collectors":           page,
		"count":                len(page),
		"limit":                limit,
		"offset":               offset,
		"truncated":            truncated,
		"next_offset":          statusListNextOffset(offset, len(page), truncated),
		"pagination":           pagination.OffsetExact(len(page), limit, offset, total, truncated, ""),
		"classification_basis": "workflow coordinator registration plus direct status and persisted fact evidence",
		"updated_at":           collectorRuntimeUpdatedAt(runtimes),
	})
}

// listIngesters returns the known ingesters with basic health info.
func (h *StatusHandler) listIngesters(w http.ResponseWriter, r *http.Request) {
	limit, offset, errMsg := parseStatusListPageParams(r, statusListDefaultLimit, statusListMaxLimit)
	if errMsg != "" {
		WriteError(w, http.StatusBadRequest, errMsg)
		return
	}
	ingesters := []map[string]any{
		{
			"name":           "repository",
			"runtime_family": "ingester",
			"aliases":        []string{"repository", "bootstrap-index", "repo-sync", "workspace-index"},
		},
	}

	// Enrich with live status if available. The ingester surface renders only
	// health, queue, and coordinator-instance counts, so it loads a filtered
	// snapshot that skips the fact_records aggregates (see issue #3368) and the
	// Terraform-state reads (#7009).
	var activeWorkSource, coordinatorSource status.ActiveWorkSource
	if h.StatusReader != nil {
		_, report, err := loadStatusReportFiltered(
			r.Context(),
			h.StatusReader,
			time.Now(),
			status.DefaultOptions(),
			ingesterStatusSelection(),
		)
		if err == nil {
			activeWorkSource = report.ActiveWorkSource
			coordinatorSource = report.CoordinatorSource
			ingesters[0]["health"] = report.Health.State
			ingesters[0]["queue_outstanding"] = report.Queue.Outstanding
			if report.Coordinator != nil {
				ingesters[0]["collector_instances"] = len(report.Coordinator.CollectorInstances)
			}
		}
	}

	total := len(ingesters)
	start := min(offset, total)
	end := min(start+limit, total)
	page := ingesters[start:end]
	truncated := end < total

	WriteJSON(w, http.StatusOK, withCoordinatorSource(withActiveWorkSource(map[string]any{
		"version":     buildinfo.AppVersion(),
		"ingesters":   page,
		"count":       len(page),
		"limit":       limit,
		"offset":      offset,
		"truncated":   truncated,
		"next_offset": statusListNextOffset(offset, len(page), truncated),
		"pagination":  pagination.OffsetExact(len(page), limit, offset, total, truncated, ""),
	}, activeWorkSource), coordinatorSource))
}

func parseStatusListPageParams(r *http.Request, defaultLimit, maxLimit int) (int, int, string) {
	limit := defaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 || v > maxLimit {
			return 0, 0, fmt.Sprintf("limit must be an integer between 1 and %d", maxLimit)
		}
		limit = v
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return 0, 0, "offset must be a non-negative integer"
		}
		offset = v
	}
	return limit, offset, ""
}

func statusListNextOffset(offset, returned int, hasMore bool) *int {
	if !hasMore || returned <= 0 {
		return nil
	}
	next := offset + returned
	return &next
}

// getIngesterStatus returns detailed status for a specific ingester.
func (h *StatusHandler) getIngesterStatus(w http.ResponseWriter, r *http.Request) {
	ingester := PathParam(r, "ingester")
	if ingester == "" {
		WriteError(w, http.StatusBadRequest, "ingester name is required")
		return
	}

	// Validate known ingester
	knownIngesters := map[string]bool{"repository": true}
	if !knownIngesters[ingester] {
		WriteError(w, http.StatusNotFound, fmt.Sprintf("unknown ingester: %s", ingester))
		return
	}

	if h.StatusReader == nil {
		WriteError(w, http.StatusServiceUnavailable, "status reader not configured")
		return
	}

	_, report, err := loadStatusReportFiltered(
		r.Context(),
		h.StatusReader,
		time.Now(),
		status.DefaultOptions(),
		ingesterStatusSelection(),
	)
	if err != nil {
		if WriteGraphReadError(w, r, err, ingesterStatusCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, ingesterStatusReadFailedMessage)
		return
	}

	coordinator := coordinatorToMap(report.Coordinator)
	if scopedAuthContext(r.Context()) {
		coordinator = scopedCoordinatorToMap(report.Coordinator)
	}

	WriteJSON(w, http.StatusOK, withCoordinatorSource(withActiveWorkSource(map[string]any{
		"version":         buildinfo.AppVersion(),
		"ingester":        ingester,
		"runtime_family":  "ingester",
		"health":          healthToMap(report.Health),
		"queue":           queueToMap(report.Queue),
		"coordinator":     coordinator,
		"scope_activity":  scopeActivityToMap(report.ScopeActivity),
		"stage_summaries": stageSummariesToSlice(report.StageSummaries),
		"domain_backlogs": domainBacklogsToSlice(report.DomainBacklogs, report.QueueBlockages),
	}, report.ActiveWorkSource), report.CoordinatorSource))
}

// getIndexStatus returns the index status using the pipeline report as a proxy.
func (h *StatusHandler) getIndexStatus(w http.ResponseWriter, r *http.Request) {
	if h.StatusReader == nil {
		WriteError(w, http.StatusServiceUnavailable, "status reader not configured")
		return
	}

	// The index surface never renders registry collectors or collector fact
	// evidence, so it loads a filtered snapshot that skips the fact_records
	// aggregates those sections require. See GitHub issue #3368.
	selection := status.SnapshotSelection{
		IncludeCollectorFactEvidence: false,
		IncludeRegistryCollectors:    false,
	}
	raw, report, err := loadStatusReportFiltered(
		r.Context(),
		h.StatusReader,
		time.Now(),
		status.DefaultOptions(),
		selection,
	)
	if err != nil {
		if WriteGraphReadError(w, r, err, indexStatusCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, indexStatusReadFailedMessage)
		return
	}

	// Query Neo4j for repository count if available. A failed count surfaces
	// instead of reading as an empty index (#8395): the shared retryable
	// graph verdict answers first (an outage 503, a deadline 504), any other
	// failure or a missing row answers the fixed 500, the same mapping the
	// scoped path of this route uses. A nil GraphQuery keeps the historical
	// 200 with repository_count 0: with no query wired there is no read to
	// fail. No production wiring does this: cmd/api and cmd/mcp-server
	// always wire a Neo4jReader, so a deployment without a graph driver
	// fails its count through the driverless reader and answers the fixed
	// 500, never a silent 0.
	var repoCount int
	if h.Neo4j != nil {
		row, qErr := h.Neo4j.RunSingle(r.Context(), "MATCH (r:Repository) RETURN count(r) as count", nil)
		if qErr != nil {
			if WriteGraphReadError(w, r, qErr, indexStatusCapability) {
				return
			}
			tracing.WriteServerFailure(w, r, qErr, http.StatusInternalServerError, indexStatusRepositoryCountFailedMessage)
			return
		}
		if row == nil {
			tracing.WriteServerFailure(w, r, errIndexStatusRepositoryCountNoRow, http.StatusInternalServerError, indexStatusRepositoryCountFailedMessage)
			return
		}
		repoCount = IntVal(row, "count")
	}

	payload := map[string]any{
		"version":             buildinfo.AppVersion(),
		"status":              report.Health.State,
		"reasons":             report.Health.Reasons,
		"repository_count":    repoCount,
		"queue":               queueToMap(report.Queue),
		"queue_blockages":     queueBlockagesToSlice(raw.QueueBlockages),
		"coordinator":         coordinatorToMap(report.Coordinator),
		"scope_activity":      scopeActivityToMap(report.ScopeActivity),
		"aws_materialization": awsMaterializationStatusToMap(raw.DomainBacklogs, raw.QueueBlockages),
		"semantic_extraction": semanticExtractionStatusToMap(report.SemanticExtraction),
	}

	// Retirement surfaces (#7766, Deliverable 1): the graph count split
	// by evidence source plus the tombstone aggregate. Counts only, no
	// ids. A failed by-state count surfaces like the repository count
	// (#8395): a partial state breakdown is worse than an error. A
	// failed tombstone aggregate likewise fails the read rather than
	// omitting retirements silently.
	// The retirements leg admits through the D6 StatusExtraReadAdmission
	// pin: the composed admission carries the handler's narrow reader and
	// the leg calls the pin's embedded IndexRetirementReader port. A nil
	// embed omits both retirement blocks, keeping the historical payload
	// exactly — the leg never invents a tombstone aggregate.
	extra := h.extraAdmission()
	if extra != nil && extra.IndexRetirementReader != nil {
		byState, err := indexStatusRepositoryCountByState(r.Context(), h.Neo4j)
		if err != nil {
			if WriteGraphReadError(w, r, err, indexStatusCapability) {
				return
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, indexStatusRepositoryCountFailedMessage)
			return
		}
		payload["repository_count_by_state"] = byState
		summary, err := extra.ReadRetirementSummary(r.Context())
		if err != nil {
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, indexStatusReadFailedMessage)
			return
		}
		payload["repository_retirements"] = indexRetirementSummaryToMap(summary)
	}
	payload["terraform_state"] = terraformStateStatusToMap(report.TerraformState)
	withActiveWorkSource(payload, report.ActiveWorkSource)
	withTerraformStateSource(payload, report.TerraformStateSource)
	withCoordinatorSource(payload, report.CoordinatorSource)
	WriteJSON(w, http.StatusOK, payload)
}
