// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// replayRequest is the admin replay request body. reason and idempotency_key
// are mandatory; force opts past the unsafe-class guard.
type replayRequest struct {
	WorkItemIDs    []string `json:"work_item_ids"`
	ScopeID        string   `json:"scope_id"`
	Stage          string   `json:"stage"`
	FailureClass   string   `json:"failure_class"`
	OperatorNote   string   `json:"operator_note"`
	Reason         string   `json:"reason"`
	IdempotencyKey string   `json:"idempotency_key"`
	Force          bool     `json:"force"`
	Limit          int      `json:"limit"`
}

// replay safely replays terminally failed fact-projection work items. It
// requires an explicit reason and idempotency key, gates on admin authorization,
// refuses unsafe failure classes, records a governance audit event, and dedupes
// concurrent or duplicate delivery through the admin_replay_requests ledger.
// POST /api/v0/admin/replay
func (h *Handler) replay(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin store not configured")
		return
	}

	var req replayRequest
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.normalize()

	authCtx, _ := auth.AuthContextFromContext(r.Context())
	correlationID := audit.SafeCorrelationID(audit.CorrelationID(r))

	if !req.hasSelector() {
		querycontract.WriteError(w, http.StatusBadRequest,
			"at least one selector is required: work_item_ids, scope_id, stage, or failure_class")
		return
	}
	if req.Reason == "" {
		h.recordRecoveryAction(r.Context(), governanceaudit.DecisionDenied, "replay_refused_missing_reason", authCtx, correlationID)
		querycontract.WriteError(w, http.StatusBadRequest, "reason is required and must explain why the replay is safe")
		return
	}
	if req.IdempotencyKey == "" {
		h.recordRecoveryAction(r.Context(), governanceaudit.DecisionDenied, "replay_refused_missing_idempotency_key", authCtx, correlationID)
		querycontract.WriteError(w, http.StatusBadRequest, "idempotency_key is required to make replay safe under retries")
		return
	}
	// Authorization gate (explicit allow-list): an admin/all-scopes principal may
	// replay. A request with no auth context (auth.Mode == "") is unauthenticated
	// dev mode, where every admin route is intentionally open, consistent with
	// dead-letter/skip/refinalize. A scoped or otherwise limited token is denied.
	if authCtx.Mode != "" && !authCtx.AllScopes {
		h.recordRecoveryAction(r.Context(), governanceaudit.DecisionDenied, "replay_refused_unauthorized", authCtx, correlationID)
		querycontract.WriteError(w, http.StatusForbidden, "replay requires an admin (all-scopes) token")
		return
	}
	// Refuse an explicit unsafe failure-class target unless forced.
	if guidance, unsafe := unsafeReplayRefusal(req.FailureClass); unsafe && !req.Force {
		h.recordRecoveryAction(r.Context(), governanceaudit.DecisionDenied, "replay_refused_unsafe_class", authCtx, correlationID)
		querycontract.WriteJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"status":        "refused",
			"failure_class": req.FailureClass,
			"reason":        guidance,
			"detail":        "set force=true to replay this class after addressing the cause",
		})
		return
	}

	// Refuse explicit work_item_ids on superseded generations (#7130). force
	// does not apply, so this runs before the force-gated #7120 explicit-id
	// unsafe-class check. The selector-level failure_class check above runs
	// first, so an unforced unsafe failure_class is refused by that check.
	if h.refuseSupersededExplicitReplay(w, r, req, authCtx, correlationID) {
		return
	}

	// Refuse explicit work_item_ids that resolve to unsafe or manual-review rows
	// (#7120): the store-side exclusion would otherwise skip them and answer
	// 200 with replayed_count 0.
	if h.refuseUnsafeExplicitReplay(w, r, req, authCtx, correlationID) {
		return
	}

	fingerprint := replayRequestFingerprint(req.WorkItemIDs, req.ScopeID, req.Stage, req.FailureClass, req.limit(), req.Force)
	claim, err := h.Store.ClaimReplayIdempotency(r.Context(), req.IdempotencyKey, fingerprint, h.now(), h.inProgressExpiry())
	if err != nil {
		// One INSERT ... ON CONFLICT DO NOTHING (and, for a stale same-fingerprint
		// loser, one CAS reclaim UPDATE): a cancel observed after the claim
		// committed leaves the key in_progress until expiry.
		writeMutationFailure(w, r, err, replayClaimFailedMessage)
		return
	}
	if !claim.Claimed {
		h.respondDuplicateReplay(w, r.Context(), req, claim, fingerprint, authCtx, correlationID)
		return
	}
	h.recordClaimedLedgerOutcome(r, telemetry.AdminReplayLedgerOperationReplay, "replay", claim, authCtx, correlationID)

	exclude := []string(nil)
	if !req.Force {
		exclude = unsafeReplayFailureClassList()
	}
	items, err := h.Store.ReplayFailedWorkItems(r.Context(), ReplayWorkItemFilter{
		WorkItemIDs:           req.WorkItemIDs,
		ScopeID:               req.ScopeID,
		Stage:                 req.Stage,
		FailureClass:          req.FailureClass,
		OperatorNote:          req.noteForReplay(),
		Limit:                 req.limit(),
		ExcludeFailureClasses: exclude,
	})
	if err != nil {
		// The replay UPDATE and its replay-event insert are not a single atomic
		// unit, so an error here may have already moved work items to pending.
		// Leave the ledger row in_progress rather than abandoning it: deleting it
		// would let a retry with the same key claim a fresh row, observe zero
		// terminal items, and lose the prior outcome. A retry instead gets a
		// 409 so an operator inspects what was replayed. A client cancel
		// answers 499 under the same rule: work items may already be pending.
		writeMutationFailure(w, r, err, replayFailedMessage)
		return
	}

	ids := workItemIDList(items)
	// The replay committed: record it on a context a client cancel cannot
	// abort, so the key never strands in_progress (finalizeContext).
	finalizeCtx, cancelFinalize := h.finalizeContext(r)
	defer cancelFinalize()
	if err := h.Store.CompleteReplayIdempotency(finalizeCtx, req.IdempotencyKey, claim.ClaimedAt, len(items), ids, h.now()); err != nil {
		// Only the ledger finalize failed. Leave the row in_progress (retry
		// returns 409) so the durable outcome is never erased by a reclaim.
		// This is always a server fault, client cancel or not.
		writeFinalizeFailure(w, r, finalizeCtx, err, replayRecordFailedMessage)
		return
	}
	logFinalizeAfterClientCancel(r, finalizeCtx, "replay", correlationID)

	h.recordRecoveryAction(finalizeCtx, governanceaudit.DecisionAllowed, "replay_accepted", authCtx, correlationID)
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"status":          "replayed",
		"replayed_count":  len(items),
		"work_item_ids":   ids,
		"replayed":        workItemsToSlice(items),
		"idempotency_key": req.IdempotencyKey,
		"duplicate":       false,
	})
}

// respondDuplicateReplay handles a replay request whose idempotency key already
// exists: a completed key returns the prior outcome, an in-progress key is told
// to wait, and a key reused with different selectors is rejected.
func (h *Handler) respondDuplicateReplay(
	w http.ResponseWriter,
	ctx context.Context,
	req replayRequest,
	claim ReplayIdempotencyClaim,
	fingerprint string,
	authCtx auth.AuthContext,
	correlationID string,
) {
	if claim.Fingerprint != "" && claim.Fingerprint != fingerprint {
		h.recordReplayLedgerOutcome(ctx, telemetry.AdminReplayLedgerOperationReplay, telemetry.AdminReplayLedgerOutcomeKeyReuse)
		h.recordRecoveryAction(ctx, governanceaudit.DecisionDenied, "replay_idempotency_key_reused", authCtx, correlationID)
		querycontract.WriteError(w, http.StatusConflict, "idempotency_key was already used with different replay parameters")
		return
	}
	// An empty status means the ledger row vanished between the conflicting
	// claim and the read (e.g. a concurrent prune). Fail closed and ask the
	// caller to retry rather than report a false duplicate success.
	if claim.Status != ReplayRequestStatusCompleted {
		h.recordReplayLedgerOutcome(ctx, telemetry.AdminReplayLedgerOperationReplay, telemetry.AdminReplayLedgerOutcomeInProgress)
		querycontract.WriteError(w, http.StatusConflict, "a replay for this idempotency_key is already in progress")
		return
	}
	h.recordReplayLedgerOutcome(ctx, telemetry.AdminReplayLedgerOperationReplay, telemetry.AdminReplayLedgerOutcomeDuplicate)
	h.recordRecoveryAction(ctx, governanceaudit.DecisionAllowed, "replay_idempotent_replay", authCtx, correlationID)
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"status":          "replayed",
		"replayed_count":  claim.ReplayedCount,
		"work_item_ids":   claim.WorkItemIDs,
		"idempotency_key": req.IdempotencyKey,
		"duplicate":       true,
	})
}

// recordRecoveryAction appends one governance audit event for a replay decision.
// It never blocks the action and never carries raw identifiers or secrets.
func (h *Handler) recordRecoveryAction(
	ctx context.Context,
	decision governanceaudit.Decision,
	reasonCode string,
	authCtx auth.AuthContext,
	correlationID string,
) {
	if h.Audit == nil {
		return
	}
	actorClass, actorIDHash := audit.RecoveryActor(authCtx)
	event := governanceaudit.Event{
		Type:               governanceaudit.EventTypeAdminRecoveryAction,
		ActorClass:         actorClass,
		ActorIDHash:        actorIDHash,
		ScopeClass:         governanceaudit.ScopeClassAdmin,
		Decision:           decision,
		ReasonCode:         reasonCode,
		CorrelationID:      correlationID,
		PolicyRevisionHash: authCtx.PolicyRevisionHash,
		OccurredAt:         h.now(),
	}
	appendCtx, cancel := context.WithTimeout(ctx, audit.AppendTimeout)
	defer cancel()
	_ = h.Audit.Append(appendCtx, []governanceaudit.Event{event})
}

func (r *replayRequest) normalize() {
	r.ScopeID = strings.TrimSpace(r.ScopeID)
	r.Stage = strings.TrimSpace(r.Stage)
	r.FailureClass = strings.TrimSpace(r.FailureClass)
	r.OperatorNote = strings.TrimSpace(r.OperatorNote)
	r.Reason = strings.TrimSpace(r.Reason)
	r.IdempotencyKey = strings.TrimSpace(r.IdempotencyKey)
}

func (r replayRequest) hasSelector() bool {
	return len(r.WorkItemIDs) > 0 || r.ScopeID != "" || r.Stage != "" || r.FailureClass != ""
}

// noteForReplay persists the operator-facing why on each replay event. The
// explicit reason is used when no separate operator note is supplied.
func (r replayRequest) noteForReplay() string {
	if r.OperatorNote != "" {
		return r.OperatorNote
	}
	return r.Reason
}

func (r replayRequest) limit() int {
	if r.Limit <= 0 {
		return 100
	}
	return r.Limit
}

func workItemIDList(items []WorkItem) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.WorkItemID)
	}
	return ids
}
