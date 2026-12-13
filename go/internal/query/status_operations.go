// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/buildinfo"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/status"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// LiveActivityReader reads the bounded in-flight work-item read model backing
// GET /api/v0/status/operations (issue #5137). It is a narrow port, separate
// from status.Reader, because the query is bounded by an operator-supplied
// limit rather than the fixed RawSnapshot shape the rest of the status
// surface composes.
//
// Access scoping (#5137 cold-review P1-1): allScopes selects the
// admin/all-scopes path (no row filtering). When allScopes is false, rows
// must be restricted to allowedRepositoryIDs/allowedScopeIDs; an
// implementation MUST return zero rows without querying when both are empty
// -- see postgres.LiveActivityStore.ReadLiveActivity for the reference
// implementation and getOperations below for the caller-side short-circuit
// that avoids invoking this method at all in that case.
type LiveActivityReader interface {
	ReadLiveActivity(
		ctx context.Context,
		limit int,
		allScopes bool,
		allowedRepositoryIDs []string,
		allowedScopeIDs []string,
	) ([]status.LiveActivityRow, bool, error)
}

// PagedLiveActivityReader is an optional extension supporting SQL OFFSET
// pagination without modifying the frozen v0 StatusExtraReadAdmission method set.
type PagedLiveActivityReader interface {
	ReadLiveActivityPage(
		ctx context.Context,
		limit int,
		offset int,
		allScopes bool,
		allowedRepositoryIDs []string,
		allowedScopeIDs []string,
	) ([]status.LiveActivityRow, bool, error)
}

// operationsDefaultLimit and operationsMaxLimit bound the `limit` query
// parameter on GET /api/v0/status/operations. They mirror
// pgstatus.LiveActivityDefaultLimit/LiveActivityMaxLimit so the HTTP contract
// and the storage bound stay in lockstep without duplicating the numbers.
const (
	operationsDefaultLimit = pgstatus.LiveActivityDefaultLimit
	operationsMaxLimit     = pgstatus.LiveActivityMaxLimit
)

const operationsStatusCapability = "operations.status"

// Fixed bodies of the two failed reads on GET /api/v0/status/operations
// (#7674): the status snapshot and the bounded live-activity read.
const (
	operationsStatusReadFailedMessage       = "operations status read failed"
	operationsLiveActivityReadFailedMessage = "operations live activity read failed"
)

// getOperations returns the live operations board read model: health,
// collector runtimes (with heartbeat), stage summaries, domain backlogs, and
// queue pressure -- all projected from the same status snapshot the rest of
// the status surface uses -- composed with live_activity, a bounded,
// separately-queried list of in-flight work items joined to their
// originating repo and worker.
//
// Access scoping (#5137 cold-review P1-1): live_activity rows are restricted
// to the caller's granted repositories/ingestion scopes
// (querycontract.RepositoryAccessFilterFromContext, the same access.grantedRepositoryIDs/
// grantedScopeIDs port admin_dead_letters.go uses over the same two tables).
// A scoped caller with NO grants (access.empty()) never reaches the reader
// at all -- live_activity renders as an empty array without a query, so a
// misbehaving or nil-checked-only reader implementation can never leak
// another tenant's in-flight work by accident. Admin/shared tokens are
// unaffected (access.empty() is always false for them) and see every
// in-flight row, matching the pre-fix behavior.
//
// Scoped callers receive only their grant-filtered live_activity rows. The
// status.Reader snapshot is process-global, so its health, collector, stage,
// domain, and queue aggregates cannot be attributed to the caller's grants and
// are withheld rather than presented as tenant-local truth.
func (h *StatusHandler) getOperations(w http.ResponseWriter, r *http.Request) {
	if h.StatusReader == nil {
		WriteError(w, http.StatusServiceUnavailable, "status reader not configured")
		return
	}
	// The live-activity leg admits through the D6 StatusExtraReadAdmission
	// pin: the composed admission carries the handler's narrow reader and
	// the leg calls the pin's embedded LiveActivityReader port. A nil
	// embed keeps the standing 503 — the leg never invents activity.
	extra := h.extraAdmission()
	if extra == nil || extra.LiveActivityReader == nil {
		WriteError(w, http.StatusServiceUnavailable, "live activity reader not configured")
		return
	}

	limit, ok := operationsLimit(w, r)
	if !ok {
		return
	}
	offset, ok := operationsOffset(w, r)
	if !ok {
		return
	}

	_, report, err := loadStatusReportFiltered(r.Context(), h.StatusReader, time.Now(), status.DefaultOptions(), operatorStatusSelection())
	if err != nil {
		writeReadFailure(w, r, err, operationsStatusCapability, operationsStatusReadFailedMessage)
		return
	}

	// A scoped caller with no granted repository or ingestion scope must
	// never reach the reader: even with identity redacted below, one row per
	// in-flight work item across every tenant would leak existence, volume,
	// domain, and timing. Skip the call entirely rather than pass empty
	// grants through (mirrors admin_dead_letters.go's access.empty() guard).
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	var (
		activity  []status.LiveActivityRow
		truncated bool
	)
	if !access.Empty() {
		if paged, ok := extra.LiveActivityReader.(PagedLiveActivityReader); ok {
			activity, truncated, err = paged.ReadLiveActivityPage(
				r.Context(), limit, offset, !access.Scoped(), access.GrantedRepositoryIDs(), access.GrantedScopeIDs(),
			)
		} else if offset == 0 {
			activity, truncated, err = extra.ReadLiveActivity(
				r.Context(), limit, !access.Scoped(), access.GrantedRepositoryIDs(), access.GrantedScopeIDs(),
			)
		} else {
			activity, truncated, err = extra.ReadLiveActivity(
				r.Context(), limit+offset, !access.Scoped(), access.GrantedRepositoryIDs(), access.GrantedScopeIDs(),
			)
			if err == nil {
				if offset >= len(activity) {
					activity = nil
				} else {
					activity = activity[offset:]
				}
			}
		}
		if err != nil {
			writeReadFailure(w, r, err, operationsStatusCapability, operationsLiveActivityReadFailedMessage)
			return
		}
	}

	scoped := access.Scoped()
	ops := status.Operations(report, activity, truncated, limit)
	WriteSuccess(
		w,
		r,
		http.StatusOK,
		operationsToMapWithOffset(ops, offset, scoped),
		operationsStatusTruth(h.profile(), report.AsOf, scoped),
	)
}

func operationsStatusTruth(profile QueryProfile, observedAt time.Time, scoped bool) *TruthEnvelope {
	truth := BuildTruthEnvelope(
		profile,
		operationsStatusCapability,
		TruthBasisRuntimeState,
		"resolved from the bounded live operations runtime read model",
	)
	truth.Freshness.ObservedAt = observedAt.UTC().Format(time.RFC3339)
	if scoped {
		truth.Level = TruthLevelDerived
		truth.Reason = "resolved from grant-filtered live activity; process-global aggregate sections are withheld"
	}
	return truth
}

// operationsLimit resolves and validates the `limit` query parameter,
// defaulting to operationsDefaultLimit when absent and rejecting values
// outside 1..operationsMaxLimit with a 400.
func operationsLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return operationsDefaultLimit, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > operationsMaxLimit {
		WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", operationsMaxLimit))
		return 0, false
	}
	return limit, true
}

func operationsOffset(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("offset"))
	if raw == "" {
		return 0, true
	}
	offset, err := strconv.Atoi(raw)
	if err != nil || offset < 0 {
		WriteError(w, http.StatusBadRequest, "offset must be a non-negative integer")
		return 0, false
	}
	return offset, true
}

// operationsToMap renders the operations-board read model to a JSON-friendly
// map. When scoped is true, live_activity rows withhold source_key,
// source_display, and lease_owner. Process-global aggregate sections are
// omitted because the status snapshot cannot attribute them to the caller's
// grants.
func operationsToMap(ops status.OperationsReport, scoped bool) map[string]any {
	return operationsToMapWithOffset(ops, 0, scoped)
}

func operationsToMapWithOffset(ops status.OperationsReport, offset int, scoped bool) map[string]any {
	rows := liveActivityRowsToSlice(ops.LiveActivity, ops.AsOf, scoped)
	result := map[string]any{
		"version":       buildinfo.AppVersion(),
		"as_of":         ops.AsOf.Format(time.RFC3339),
		"scoped":        scoped,
		"live_activity": rows,
		"truncated":     ops.Truncated,
		"limit":         ops.Limit,
		"offset":        offset,
		"next_offset":   statusListNextOffset(offset, len(rows), ops.Truncated),
		"pagination":    pagination.OffsetLowerBound(len(rows), ops.Limit, offset, ops.Truncated, ""),
	}
	if scoped {
		result["completeness_state"] = "scoped_live_activity_only"
		result["withheld_sections"] = []string{
			"health",
			"collectors",
			"stage_summaries",
			"domain_backlogs",
			"queue",
		}
		return result
	}

	result["health"] = healthToMap(ops.Health)
	result["collectors"] = collectorRuntimeStatusesToSlice(ops.Collectors)
	result["stage_summaries"] = stageSummariesToSlice(ops.StageSummaries)
	result["domain_backlogs"] = domainBacklogsToSlice(ops.DomainBacklogs, nil)
	result["queue"] = queueToMap(ops.Queue)
	return withActiveWorkSource(result, ops.ActiveWorkSource)
}

// liveActivityRowsToSlice converts []status.LiveActivityRow to the wire
// shape, adding an as-of-relative age. Scoped callers never see source_key
// or source_display (repo identity, raw and human-readable) or lease_owner
// (worker identity); every other field (stage, status, domain, attempt
// count, age, scope/collector kind, generation_state) stays visible since it
// carries no cross-tenant identity.
func liveActivityRowsToSlice(rows []status.LiveActivityRow, asOf time.Time, scoped bool) []map[string]any {
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		leaseOwner := row.LeaseOwner
		sourceKey := row.SourceKey
		sourceDisplay := row.SourceDisplay
		if scoped {
			leaseOwner = ""
			sourceKey = ""
			sourceDisplay = ""
		}
		result = append(result, map[string]any{
			"work_item_id":     row.WorkItemID,
			"stage":            row.Stage,
			"status":           row.Status,
			"domain":           row.Domain,
			"lease_owner":      leaseOwner,
			"claim_until":      nullableRFC3339(row.ClaimUntil),
			"attempt_count":    row.AttemptCount,
			"updated_at":       nullableRFC3339(row.UpdatedAt),
			"created_at":       nullableRFC3339(row.CreatedAt),
			"age_seconds":      row.Age(asOf).Seconds(),
			"scope_kind":       row.ScopeKind,
			"collector_kind":   row.CollectorKind,
			"source_system":    row.SourceSystem,
			"source_key":       sourceKey,
			"source_display":   sourceDisplay,
			"generation_state": generationStateOrActive(row.GenerationState),
		})
	}
	return result
}

// generationStateOrActive defaults an empty/unrecognized GenerationState to
// "active" (#5138): a row must never render as stale by omission -- an
// unset or unexpected value (for example a fake test double that does not
// populate the field) is treated the same as ordinary in-flight work rather
// than silently dimmed.
func generationStateOrActive(state string) string {
	if state == "stale" {
		return "stale"
	}
	return "active"
}
