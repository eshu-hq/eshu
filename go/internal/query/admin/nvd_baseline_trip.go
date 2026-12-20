// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	coordvuln "github.com/eshu-hq/eshu/go/internal/coordinator/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// NVDBaselineTripLatchProvider exposes the durable NVD baseline trip latch
// store from an admin Store implementation so POST
// /api/v0/admin/nvd-baseline-trip/close can invoke
// coordinator/vulnerability.CloseNVDBaselineTrip without adding a separate
// Handler port.
type NVDBaselineTripLatchProvider interface {
	NVDBaselineTripLatchStore() coordvuln.NVDBaselineTripLatchStore
}

type closeNVDBaselineTripRequest struct {
	BaselineRunID string `json:"baseline_run_id"`
	Reason        string `json:"reason"`
	Actor         string `json:"actor"`
}

func (r *closeNVDBaselineTripRequest) normalize() {
	r.BaselineRunID = strings.TrimSpace(r.BaselineRunID)
	r.Reason = strings.TrimSpace(r.Reason)
	r.Actor = strings.TrimSpace(r.Actor)
}

// closeNVDBaselineTrip closes an eligible open NVD baseline trip latch through
// coordinator/vulnerability.CloseNVDBaselineTrip (eshu-hq/eshu#11135). It
// enforces the six-quiet-hour re-enable gate, records governance audit and
// structured logs attributing who closed the trip, emits the closed/refused
// trip-transition counter, and surfaces CAS races as 409 Conflict.
// POST /api/v0/admin/nvd-baseline-trip/close
func (h *Handler) closeNVDBaselineTrip(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin store not configured")
		return
	}
	provider, ok := h.Store.(NVDBaselineTripLatchProvider)
	if !ok {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "nvd baseline trip latch store not configured")
		return
	}
	latchStore := provider.NVDBaselineTripLatchStore()
	if latchStore == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "nvd baseline trip latch store not configured")
		return
	}

	var req closeNVDBaselineTripRequest
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.normalize()

	authCtx, _ := auth.AuthContextFromContext(r.Context())
	correlationID := audit.SafeCorrelationID(audit.CorrelationID(r))

	if req.BaselineRunID == "" {
		h.recordNVDBaselineTripCloseAudit(r.Context(), governanceaudit.DecisionDenied,
			"nvd_baseline_trip_close_refused_missing_run_id", authCtx, correlationID, req.BaselineRunID, req.Actor)
		querycontract.WriteError(w, http.StatusBadRequest, "baseline_run_id is required and must not be empty")
		return
	}
	if req.Reason == "" {
		h.recordNVDBaselineTripCloseAudit(r.Context(), governanceaudit.DecisionDenied,
			"nvd_baseline_trip_close_refused_missing_reason", authCtx, correlationID, req.BaselineRunID, req.Actor)
		querycontract.WriteError(w, http.StatusBadRequest, "reason is required and must explain why re-enabling the baseline run is safe")
		return
	}
	if req.Actor == "" {
		h.recordNVDBaselineTripCloseAudit(r.Context(), governanceaudit.DecisionDenied,
			"nvd_baseline_trip_close_refused_missing_actor", authCtx, correlationID, req.BaselineRunID, req.Actor)
		querycontract.WriteError(w, http.StatusBadRequest, "actor is required and must identify the operator closing the trip")
		return
	}
	if authCtx.Mode != "" && !authCtx.AllScopes {
		h.recordNVDBaselineTripCloseAudit(r.Context(), governanceaudit.DecisionDenied,
			"nvd_baseline_trip_close_refused_unauthorized", authCtx, correlationID, req.BaselineRunID, req.Actor)
		querycontract.WriteError(w, http.StatusForbidden, "closing an NVD baseline trip requires an admin (all-scopes) token")
		return
	}

	result, err := coordvuln.CloseNVDBaselineTrip(r.Context(), latchStore, req.BaselineRunID)
	if err != nil {
		if errors.Is(err, coordvuln.ErrNVDBaselineTripLatchConflict) {
			h.recordNVDBaselineTripCloseAudit(r.Context(), governanceaudit.DecisionDenied,
				"nvd_baseline_trip_close_refused_conflict", authCtx, correlationID, req.BaselineRunID, req.Actor)
			logNVDBaselineTripClose(r.Context(), slog.LevelWarn, "conflict", req, authCtx, correlationID)
			querycontract.WriteError(w, http.StatusConflict, "nvd baseline trip latch changed since it was read; retry")
			return
		}
		writeMutationFailure(w, r, err, closeNVDBaselineTripFailedMessage)
		return
	}

	switch result {
	case coordvuln.NVDBaselineTripCloseCleared:
		h.Instruments.RecordNVDBaselineTripTransition(r.Context(), telemetry.NVDBaselineTripClosed)
		h.recordNVDBaselineTripCloseAudit(r.Context(), governanceaudit.DecisionAllowed,
			"nvd_baseline_trip_close_cleared", authCtx, correlationID, req.BaselineRunID, req.Actor)
		logNVDBaselineTripClose(r.Context(), slog.LevelInfo, "cleared", req, authCtx, correlationID)
		querycontract.WriteJSON(w, http.StatusOK, map[string]any{
			"status":          "closed",
			"outcome":         result.String(),
			"baseline_run_id": req.BaselineRunID,
			"actor":           req.Actor,
			"detail":          "nvd baseline trip closed; lane re-enabled with zeroed pace streak",
		})
	case coordvuln.NVDBaselineTripCloseRefused:
		h.Instruments.RecordNVDBaselineTripTransition(r.Context(), telemetry.NVDBaselineTripCloseRefused)
		h.recordNVDBaselineTripCloseAudit(r.Context(), governanceaudit.DecisionDenied,
			"nvd_baseline_trip_close_refused_not_eligible", authCtx, correlationID, req.BaselineRunID, req.Actor)
		logNVDBaselineTripClose(r.Context(), slog.LevelWarn, "refused", req, authCtx, correlationID)
		querycontract.WriteJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"status":          "refused",
			"outcome":         result.String(),
			"baseline_run_id": req.BaselineRunID,
			"actor":           req.Actor,
			"detail":          "nvd baseline trip is not yet eligible to close; six consecutive quiet hourly samples under 48h oldest-dirty age are required",
		})
	case coordvuln.NVDBaselineTripCloseNothing:
		h.recordNVDBaselineTripCloseAudit(r.Context(), governanceaudit.DecisionAllowed,
			"nvd_baseline_trip_close_nothing", authCtx, correlationID, req.BaselineRunID, req.Actor)
		logNVDBaselineTripClose(r.Context(), slog.LevelInfo, "nothing", req, authCtx, correlationID)
		querycontract.WriteJSON(w, http.StatusOK, map[string]any{
			"status":          "nothing_to_close",
			"outcome":         result.String(),
			"baseline_run_id": req.BaselineRunID,
			"actor":           req.Actor,
			"detail":          "nvd baseline trip is not open; nothing changed",
		})
	default:
		writeMutationFailure(w, r, fmt.Errorf("unexpected nvd baseline trip close result: %v", result), closeNVDBaselineTripFailedMessage)
	}
}

func resolveTripCloseActor(authCtx auth.AuthContext, actor string) (governanceaudit.ActorClass, string) {
	actorClass, actorIDHash := audit.RecoveryActor(authCtx)
	if authCtx.SubjectIDHash == "" && actor != "" {
		actorIDHash = audit.IdentityHash("operator:" + actor)
	}
	return actorClass, actorIDHash
}

func (h *Handler) recordNVDBaselineTripCloseAudit(
	ctx context.Context,
	decision governanceaudit.Decision,
	reasonCode string,
	authCtx auth.AuthContext,
	correlationID string,
	baselineRunID string,
	actor string,
) {
	if h.Audit == nil {
		return
	}
	actorClass, actorIDHash := resolveTripCloseActor(authCtx, actor)
	var scopeIDHash string
	if baselineRunID != "" {
		scopeIDHash = audit.IdentityHash("nvd_baseline_trip:" + baselineRunID)
	}
	event := governanceaudit.Event{
		Type:               governanceaudit.EventTypeAdminRecoveryAction,
		ActorClass:         actorClass,
		ActorIDHash:        actorIDHash,
		ScopeClass:         governanceaudit.ScopeClassAdmin,
		ScopeIDHash:        scopeIDHash,
		Decision:           decision,
		ReasonCode:         reasonCode,
		CorrelationID:      correlationID,
		PolicyRevisionHash: authCtx.PolicyRevisionHash,
		TenantID:           authCtx.TenantID,
		WorkspaceID:        authCtx.WorkspaceID,
		OccurredAt:         h.now(),
	}
	appendCtx, cancel := context.WithTimeout(ctx, audit.AppendTimeout)
	defer cancel()
	_ = h.Audit.Append(appendCtx, []governanceaudit.Event{event})
}

func logNVDBaselineTripClose(
	ctx context.Context,
	level slog.Level,
	outcome string,
	req closeNVDBaselineTripRequest,
	authCtx auth.AuthContext,
	correlationID string,
) {
	actorClass, actorIDHash := resolveTripCloseActor(authCtx, req.Actor)
	slog.Default().LogAttrs(ctx, level, "nvd baseline trip close decision",
		telemetry.EventAttr("admin.nvd_baseline_trip.close"),
		slog.String("outcome", outcome),
		slog.String("baseline_run_id", req.BaselineRunID),
		slog.String("actor", req.Actor),
		slog.String("actor_class", string(actorClass)),
		slog.String("actor_id_hash", actorIDHash),
		slog.String("reason", req.Reason),
		slog.String("correlation_id", correlationID),
	)
}
