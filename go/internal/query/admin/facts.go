// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"errors"
	"net/http"
	"strings"
	"time"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"
	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

const (
	adminQueryDefaultLimit         = 100
	adminQueryMaxLimit             = 500
	decisionEvidenceMaxPerDecision = 50
)

// listWorkItems queries fact work items with optional filters.
// POST /api/v0/admin/work-items/query
func (h *Handler) listWorkItems(w http.ResponseWriter, r *http.Request) {
	// The work-items query lives in the apilib proof-read extraction; the
	// fence hook keeps the guarded-reader verdicts (retryable 503s under
	// workItemListCapability) ahead of the fixed 500/499, and records the
	// span exactly as writeInspectionFailure did (Error plus exception, or
	// the client-cancel event). The extraction writes only the body.
	apilibadmin.ServeWorkItemsQuery(w, r, h.readStore(), func(w http.ResponseWriter, r *http.Request, err error) bool {
		if querycontract.WriteGraphReadError(w, r, err, workItemListCapability) {
			return true
		}
		tracing.ServerFailureEnvelope(r.Context(), err, workItemQueryFailedMessage, workItemListCapability)
		return false
	})
}

// listDecisions queries projection decisions for a repository/run pair.
// POST /api/v0/admin/decisions/query
func (h *Handler) listDecisions(w http.ResponseWriter, r *http.Request) {
	if h.readStore() == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin store not configured")
		return
	}

	var req struct {
		RepositoryID    string  `json:"repository_id"`
		SourceRunID     string  `json:"source_run_id"`
		DecisionType    *string `json:"decision_type"`
		IncludeEvidence bool    `json:"include_evidence"`
		Limit           int     `json:"limit"`
		Offset          int     `json:"offset"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	if strings.TrimSpace(req.RepositoryID) == "" || strings.TrimSpace(req.SourceRunID) == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "repository_id and source_run_id are required")
		return
	}

	limit, offset, errMsg := validateAdminQueryLimitOffset(req.Limit, req.Offset)
	if errMsg != "" {
		querycontract.WriteError(w, http.StatusBadRequest, errMsg)
		return
	}

	decisions, err := h.readStore().ListDecisions(r.Context(), DecisionQueryFilter{
		RepositoryID:    strings.TrimSpace(req.RepositoryID),
		SourceRunID:     strings.TrimSpace(req.SourceRunID),
		DecisionType:    req.DecisionType,
		IncludeEvidence: req.IncludeEvidence,
		Limit:           limit + 1,
		Offset:          offset,
	})
	if err != nil {
		writeInspectionFailure(w, r, err, decisionListCapability, decisionQueryFailedMessage)
		return
	}

	truncated := len(decisions) > limit
	if truncated {
		decisions = decisions[:limit]
	}

	// Build bounded evidence lookup if requested.
	evidenceByDecision := map[string][]map[string]any{}
	evidenceTruncatedByDecision := map[string]bool{}
	anyEvidenceTruncated := false
	if req.IncludeEvidence {
		for _, d := range decisions {
			rows, evErr := h.readStore().ListEvidence(r.Context(), d.DecisionID)
			if evErr != nil {
				writeInspectionFailure(w, r, evErr, decisionEvidenceListCapability, evidenceQueryFailedMessage)
				return
			}
			evTruncated := len(rows) > decisionEvidenceMaxPerDecision
			if evTruncated {
				rows = rows[:decisionEvidenceMaxPerDecision]
				anyEvidenceTruncated = true
			}
			evidenceByDecision[d.DecisionID] = apilibadmin.EvidenceRowsToSlice(rows)
			evidenceTruncatedByDecision[d.DecisionID] = evTruncated
		}
	}

	decisionSlice := make([]map[string]any, 0, len(decisions))
	for _, d := range decisions {
		entry := apilibadmin.DecisionRowToMap(d)
		if evidence, ok := evidenceByDecision[d.DecisionID]; ok {
			entry["evidence"] = evidence
			entry["evidence_truncated"] = evidenceTruncatedByDecision[d.DecisionID]
		}
		decisionSlice = append(decisionSlice, entry)
	}

	body := map[string]any{
		"count":       len(decisions),
		"limit":       limit,
		"offset":      offset,
		"truncated":   truncated,
		"next_offset": adminNextOffset(offset, len(decisions), truncated),
		"pagination":  pagination.OffsetLowerBound(len(decisions), limit, offset, truncated, ""),
		"decisions":   decisionSlice,
	}
	if req.IncludeEvidence {
		body["evidence_truncated"] = anyEvidenceTruncated
	}
	querycontract.WriteJSON(w, http.StatusOK, body)
}

// deadLetter moves selected work items into durable dead-letter state. An
// optional Idempotency-Key header dedupes the request on the shared
// admin_replay_requests ledger (#11759); without it the request runs as it
// always has. Either way the accepted audit event follows the mutation.
// POST /api/v0/admin/dead-letter
func (h *Handler) deadLetter(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin store not configured")
		return
	}

	var req struct {
		WorkItemIDs  []string `json:"work_item_ids"`
		ScopeID      string   `json:"scope_id"`
		Stage        string   `json:"stage"`
		FailureClass string   `json:"failure_class"`
		OperatorNote string   `json:"operator_note"`
		Limit        int      `json:"limit"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	if len(req.WorkItemIDs) == 0 &&
		strings.TrimSpace(req.ScopeID) == "" &&
		strings.TrimSpace(req.Stage) == "" {
		querycontract.WriteError(w, http.StatusBadRequest,
			"at least one selector is required: work_item_ids, scope_id, or stage")
		return
	}

	limit := req.Limit
	if limit <= 0 {
		limit = 100
	}
	filter := DeadLetterFilter{
		WorkItemIDs:  req.WorkItemIDs,
		ScopeID:      strings.TrimSpace(req.ScopeID),
		Stage:        strings.TrimSpace(req.Stage),
		FailureClass: strings.TrimSpace(req.FailureClass),
		OperatorNote: strings.TrimSpace(req.OperatorNote),
		Limit:        limit,
	}

	ma := newMutationAudit(r)
	key, keyed, ok := h.readIdempotencyKey(w, r, deadLetterOperation, ma)
	if !ok {
		return
	}
	var claimedAt time.Time
	if keyed {
		var prior *ReplayIdempotencyClaim
		var proceed bool
		prior, claimedAt, proceed = h.claimIdempotencyKey(w, r, deadLetterOperation, key, deadLetterFingerprint(filter), ma)
		if !proceed {
			return
		}
		if prior != nil {
			h.answerIdempotentReplay(w, r, deadLetterOperation, http.StatusOK, workItemReplayBody(*prior, key), ma)
			return
		}
	}

	items, err := h.Store.DeadLetterWorkItems(r.Context(), filter)
	if err != nil {
		// One autocommit UPDATE ... RETURNING: a cancel observed while the
		// returned rows are read can follow a committed update, so a 499 here
		// does not mean nothing was dead-lettered. Re-running the request is
		// safe: it sets the same dead_letter state again. With a key, the
		// claim committed before this step and stays in_progress until expiry.
		writeMutationFailure(w, r, err, deadLetterMutationFailedMessage)
		return
	}
	if !h.finishMutation(w, r, deadLetterOperation, key, claimedAt, len(items), workItemIDList(items), "dead_letter_accepted", ma) {
		return
	}

	querycontract.WriteJSON(w, http.StatusOK, withKey(map[string]any{
		"count": len(items),
		"items": workItemsToSlice(items),
	}, key))
}

// skip dead-letters one repository's pending, retrying, or failed work items.
// Claimed, running, succeeded, superseded, and already dead-lettered work is
// left alone. An optional Idempotency-Key header dedupes the request on the
// shared ledger (#11759); a keyed skip first resolves the selector so an
// ambiguous one leaves the key unconsumed.
// POST /api/v0/admin/skip
func (h *Handler) skip(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin store not configured")
		return
	}

	var req struct {
		RepositoryID string `json:"repository_id"`
		OperatorNote string `json:"operator_note"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	repoID := strings.TrimSpace(req.RepositoryID)
	if repoID == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "repository_id is required and must not be empty")
		return
	}
	note := strings.TrimSpace(req.OperatorNote)

	ma := newMutationAudit(r)
	key, keyed, ok := h.readIdempotencyKey(w, r, skipOperation, ma)
	if !ok {
		return
	}
	var claimedAt time.Time
	if keyed {
		if !h.resolveSkipScope(w, r, repoID, ma) {
			return
		}
		var prior *ReplayIdempotencyClaim
		var proceed bool
		prior, claimedAt, proceed = h.claimIdempotencyKey(w, r, skipOperation, key, skipFingerprint(repoID, note), ma)
		if !proceed {
			return
		}
		if prior != nil {
			h.answerIdempotentReplay(w, r, skipOperation, http.StatusOK, workItemReplayBody(*prior, key), ma)
			return
		}
	}

	items, err := h.Store.SkipRepositoryWorkItems(r.Context(), repoID, note)
	if err != nil {
		var ambiguous ScopeSelectorAmbiguousError
		if errors.As(err, &ambiguous) {
			// Keyed, this arm fires only on a resolve race after the
			// pre-claim probe; the key then stays in_progress.
			h.recordRecoveryAction(r.Context(), governanceaudit.DecisionDenied, "skip_refused_ambiguous_scope", ma.authCtx, ma.correlationID)
			querycontract.WriteError(w, http.StatusConflict, ambiguous.Error())
			return
		}
		// Same shape as dead-letter: a cancel can follow the committed
		// UPDATE, and a re-run touches only rows still pending, retrying,
		// or failed. With a key, the claim stays in_progress until expiry.
		writeMutationFailure(w, r, err, skipFailedMessage)
		return
	}
	if !h.finishMutation(w, r, skipOperation, key, claimedAt, len(items), workItemIDList(items), "skip_accepted", ma) {
		return
	}

	querycontract.WriteJSON(w, http.StatusOK, withKey(map[string]any{
		"count": len(items),
		"items": workItemsToSlice(items),
	}, key))
}

// resolveSkipScope refuses an ambiguous skip selector before the claim,
// leaving the key unconsumed (the reopen contract). An unknown or
// generation-less scope proceeds: the keyless skip answers those with 200
// and count 0, and the keyed one must answer the same. It reports whether
// the caller may continue.
func (h *Handler) resolveSkipScope(w http.ResponseWriter, r *http.Request, repoID string, ma mutationAudit) bool {
	_, _, err := h.Store.ResolveReopenTarget(r.Context(), repoID)
	if err == nil || errors.Is(err, ErrScopeSelectorNotFound) || errors.Is(err, ErrReopenNoActiveGeneration) {
		return true
	}
	var ambiguous ScopeSelectorAmbiguousError
	if errors.As(err, &ambiguous) {
		h.recordRecoveryAction(r.Context(), governanceaudit.DecisionDenied, "skip_refused_ambiguous_scope", ma.authCtx, ma.correlationID)
		querycontract.WriteError(w, http.StatusConflict, ambiguous.Error())
		return false
	}
	// A read before the claim: nothing was skipped and the key is not
	// consumed, so a 499 on a client cancel is exact.
	writeMutationFailure(w, r, err, skipResolveFailedMessage)
	return false
}

// backfill creates one durable operator backfill request. Without a key a
// re-run records a second request row, by decision (#11759); an optional
// Idempotency-Key header records one row per key and answers a same-key
// retry with that row.
// POST /api/v0/admin/backfill
func (h *Handler) backfill(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin store not configured")
		return
	}

	var req struct {
		ScopeID      string `json:"scope_id"`
		GenerationID string `json:"generation_id"`
		OperatorNote string `json:"operator_note"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	if strings.TrimSpace(req.ScopeID) == "" && strings.TrimSpace(req.GenerationID) == "" {
		querycontract.WriteError(w, http.StatusBadRequest,
			"at least one selector is required: scope_id or generation_id")
		return
	}
	input := BackfillInput{
		ScopeID:      strings.TrimSpace(req.ScopeID),
		GenerationID: strings.TrimSpace(req.GenerationID),
		OperatorNote: strings.TrimSpace(req.OperatorNote),
	}

	ma := newMutationAudit(r)
	key, keyed, ok := h.readIdempotencyKey(w, r, backfillOperation, ma)
	if !ok {
		return
	}
	var (
		row       *BackfillRequest
		prior     *ReplayIdempotencyClaim
		claimedAt time.Time
	)
	if keyed {
		var proceed bool
		row, prior, claimedAt, proceed = h.claimOrRunBackfill(w, r, key, input, ma)
		if !proceed {
			return
		}
		if prior != nil {
			body, err := backfillReplayBody(*prior, input, key)
			if err != nil {
				// A read of the completed row only: nothing is recorded.
				writeMutationFailure(w, r, err, idempotencyOutcomeUnreadableMessage)
				return
			}
			h.answerIdempotentReplay(w, r, backfillOperation, http.StatusOK, body, ma)
			return
		}
	}

	if row == nil {
		var err error
		row, err = h.Store.RequestBackfill(r.Context(), input)
		if err != nil {
			h.writeBackfillFailure(w, r, err, ma)
			return
		}
	}
	if !h.finishMutation(w, r, backfillOperation, key, claimedAt, 1, backfillOutcome(row), "backfill_accepted", ma) {
		return
	}

	querycontract.WriteJSON(w, http.StatusOK, withKey(backfillBody(row), key))
}

func (h *Handler) writeBackfillFailure(w http.ResponseWriter, r *http.Request, err error, ma mutationAudit) {
	switch {
	case errors.Is(err, ErrScopeSelectorNotFound):
		h.recordRecoveryAction(r.Context(), governanceaudit.DecisionDenied, "backfill_refused_unknown_scope", ma.authCtx, ma.correlationID)
		querycontract.WriteError(w, http.StatusNotFound, "no ingestion scope matches scope_id")
	case errors.Is(err, ErrBackfillGenerationNotFound):
		h.recordRecoveryAction(r.Context(), governanceaudit.DecisionDenied, "backfill_refused_unknown_generation", ma.authCtx, ma.correlationID)
		querycontract.WriteError(w, http.StatusNotFound, "no scope generation matches generation_id")
	default:
		writeMutationFailure(w, r, err, backfillFailedMessage)
	}
}

// listReplayEvents queries the durable replay-event audit log.
// POST /api/v0/admin/replay-events/query
func (h *Handler) listReplayEvents(w http.ResponseWriter, r *http.Request) {
	if h.readStore() == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin store not configured")
		return
	}

	var req struct {
		ScopeID      string `json:"scope_id"`
		WorkItemID   string `json:"work_item_id"`
		FailureClass string `json:"failure_class"`
		Limit        int    `json:"limit"`
		Offset       int    `json:"offset"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	limit, offset, errMsg := validateAdminQueryLimitOffset(req.Limit, req.Offset)
	if errMsg != "" {
		querycontract.WriteError(w, http.StatusBadRequest, errMsg)
		return
	}

	events, err := h.readStore().ListReplayEvents(r.Context(), ReplayEventFilter{
		ScopeID:      strings.TrimSpace(req.ScopeID),
		WorkItemID:   strings.TrimSpace(req.WorkItemID),
		FailureClass: strings.TrimSpace(req.FailureClass),
		Limit:        limit + 1,
		Offset:       offset,
	})
	if err != nil {
		writeInspectionFailure(w, r, err, replayEventListCapability, replayEventQueryFailedMessage)
		return
	}

	truncated := len(events) > limit
	if truncated {
		events = events[:limit]
	}

	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"count":       len(events),
		"limit":       limit,
		"offset":      offset,
		"truncated":   truncated,
		"next_offset": adminNextOffset(offset, len(events), truncated),
		"pagination":  pagination.OffsetLowerBound(len(events), limit, offset, truncated, ""),
		"events":      apilibadmin.ReplayEventsToSlice(events),
	})
}

func validateAdminQueryLimitOffset(limit, offset int) (int, int, string) {
	if limit < 0 {
		return 0, 0, "limit must be between 1 and 500"
	}
	if limit == 0 {
		limit = adminQueryDefaultLimit
	}
	if limit > adminQueryMaxLimit {
		return 0, 0, "limit must be <= 500"
	}
	if offset < 0 {
		return 0, 0, "offset must be >= 0"
	}
	return limit, offset, ""
}

func adminNextOffset(offset, returned int, hasMore bool) *int {
	if !hasMore || returned <= 0 {
		return nil
	}
	next := offset + returned
	return &next
}

// workItemsToSlice converts a slice of WorkItem to JSON-friendly maps. It
// delegates to the apilib proof-read extraction so the satellite and core
// serialize rows identically.
func workItemsToSlice(items []WorkItem) []map[string]any {
	return apilibadmin.WorkItemsToSlice(items)
}
