// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	coordvuln "github.com/eshu-hq/eshu/go/internal/coordinator/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// NVDBaselineControlRow is the admin-layer view of one per-run NVD baseline
// operator pause/resume controls row (eshu-hq/eshu#10829).
type NVDBaselineControlRow struct {
	BaselineRunID string
	Paused        bool
	PausedAt      *time.Time
	ResumedAt     *time.Time
	Reason        string
	Actor         string
	Revision      int64
	UpdatedAt     time.Time
}

// NVDBaselineControlStore persists and reads the single-writer per-run NVD
// baseline controls row. Written exclusively by the admin pause/resume routes.
type NVDBaselineControlStore interface {
	ReadNVDBaselineControl(ctx context.Context, baselineRunID string) (NVDBaselineControlRow, bool, error)
	PauseNVDBaseline(ctx context.Context, baselineRunID, reason, actor string) (NVDBaselineControlRow, bool, error)
	ResumeNVDBaseline(ctx context.Context, baselineRunID, reason, actor string) (NVDBaselineControlRow, bool, error)
}

// NVDBaselineControlProvider exposes the durable NVD baseline controls store
// from an admin Store implementation so POST /api/v0/admin/nvd-baseline/pause,
// POST /api/v0/admin/nvd-baseline/resume, and GET /api/v0/admin/nvd-baseline/status
// operate on vulnerability_nvd_baseline_controls without widening Store.
type NVDBaselineControlProvider interface {
	NVDBaselineControlStore() NVDBaselineControlStore
}

// maxNVDBaselineControlFieldLength matches the 512-character bound on sibling
// admin mutation reason fields so unbounded operator text never lands durably
// or in structured logs (eshu-hq/eshu#10829).
const maxNVDBaselineControlFieldLength = 512

type nvdBaselineControlMutationRequest struct {
	BaselineRunID string `json:"baseline_run_id"`
	Reason        string `json:"reason"`
	Actor         string `json:"actor"`
}

func (r *nvdBaselineControlMutationRequest) normalize() {
	r.BaselineRunID = strings.TrimSpace(r.BaselineRunID)
	r.Reason = strings.TrimSpace(r.Reason)
	r.Actor = strings.TrimSpace(r.Actor)
}

func (h *Handler) resolveNVDBaselineControlStore(w http.ResponseWriter) (NVDBaselineControlStore, bool) {
	if h.Store == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin store not configured")
		return nil, false
	}
	provider, ok := h.Store.(NVDBaselineControlProvider)
	if !ok {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "nvd baseline control store not configured")
		return nil, false
	}
	controlStore := provider.NVDBaselineControlStore()
	if controlStore == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "nvd baseline control store not configured")
		return nil, false
	}
	return controlStore, true
}

// pauseNVDBaseline pauses an NVD baseline run at its current checkpoint
// position via vulnerability_nvd_baseline_controls (eshu-hq/eshu#10829).
// POST /api/v0/admin/nvd-baseline/pause
func (h *Handler) pauseNVDBaseline(w http.ResponseWriter, r *http.Request) {
	h.mutateNVDBaselineControl(w, r, true)
}

// resumeNVDBaseline resumes a paused NVD baseline run from its stored
// checkpoint position via vulnerability_nvd_baseline_controls (eshu-hq/eshu#10829).
// POST /api/v0/admin/nvd-baseline/resume
func (h *Handler) resumeNVDBaseline(w http.ResponseWriter, r *http.Request) {
	h.mutateNVDBaselineControl(w, r, false)
}

func (h *Handler) mutateNVDBaselineControl(w http.ResponseWriter, r *http.Request, pause bool) {
	controlStore, ok := h.resolveNVDBaselineControlStore(w)
	if !ok {
		return
	}

	var req nvdBaselineControlMutationRequest
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.normalize()

	action := "resume"
	if pause {
		action = "pause"
	}
	authCtx, _ := auth.AuthContextFromContext(r.Context())
	correlationID := audit.SafeCorrelationID(audit.CorrelationID(r))

	if req.BaselineRunID == "" {
		h.recordNVDBaselineControlAudit(r.Context(), governanceaudit.DecisionDenied,
			"nvd_baseline_"+action+"_refused_missing_run_id", authCtx, correlationID, req.BaselineRunID, req.Actor)
		querycontract.WriteError(w, http.StatusBadRequest, "baseline_run_id is required and must not be empty")
		return
	}
	if utf8.RuneCountInString(req.BaselineRunID) > maxNVDBaselineControlFieldLength {
		h.recordNVDBaselineControlAudit(r.Context(), governanceaudit.DecisionDenied,
			"nvd_baseline_"+action+"_refused_invalid_request", authCtx, correlationID, req.BaselineRunID, req.Actor)
		querycontract.WriteError(w, http.StatusBadRequest, "baseline_run_id must be at most 512 characters")
		return
	}
	if req.Reason == "" {
		h.recordNVDBaselineControlAudit(r.Context(), governanceaudit.DecisionDenied,
			"nvd_baseline_"+action+"_refused_missing_reason", authCtx, correlationID, req.BaselineRunID, req.Actor)
		querycontract.WriteError(w, http.StatusBadRequest, "reason is required and must explain why the baseline run is being "+action+"d")
		return
	}
	if utf8.RuneCountInString(req.Reason) > maxNVDBaselineControlFieldLength {
		h.recordNVDBaselineControlAudit(r.Context(), governanceaudit.DecisionDenied,
			"nvd_baseline_"+action+"_refused_invalid_request", authCtx, correlationID, req.BaselineRunID, req.Actor)
		querycontract.WriteError(w, http.StatusBadRequest, "reason must be at most 512 characters")
		return
	}
	if req.Actor == "" {
		h.recordNVDBaselineControlAudit(r.Context(), governanceaudit.DecisionDenied,
			"nvd_baseline_"+action+"_refused_missing_actor", authCtx, correlationID, req.BaselineRunID, req.Actor)
		querycontract.WriteError(w, http.StatusBadRequest, "actor is required and must identify the operator")
		return
	}
	if utf8.RuneCountInString(req.Actor) > maxNVDBaselineControlFieldLength {
		h.recordNVDBaselineControlAudit(r.Context(), governanceaudit.DecisionDenied,
			"nvd_baseline_"+action+"_refused_invalid_request", authCtx, correlationID, req.BaselineRunID, req.Actor)
		querycontract.WriteError(w, http.StatusBadRequest, "actor must be at most 512 characters")
		return
	}
	if authCtx.Mode != "" && !authCtx.AllScopes {
		h.recordNVDBaselineControlAudit(r.Context(), governanceaudit.DecisionDenied,
			"nvd_baseline_"+action+"_refused_unauthorized", authCtx, correlationID, req.BaselineRunID, req.Actor)
		querycontract.WriteError(w, http.StatusForbidden, "managing NVD baseline pause controls requires an admin (all-scopes) token")
		return
	}

	var (
		row     NVDBaselineControlRow
		changed bool
		err     error
	)
	if pause {
		row, changed, err = controlStore.PauseNVDBaseline(r.Context(), req.BaselineRunID, req.Reason, req.Actor)
		if err != nil {
			writeMutationFailure(w, r, err, pauseNVDBaselineFailedMessage)
			return
		}
		h.Instruments.RecordNVDBaselinePaused(r.Context(), true)
		status := "already_paused"
		auditCode := "nvd_baseline_pause_already_paused"
		detail := "nvd baseline is already paused; existing pause state preserved"
		if changed {
			status = "paused"
			auditCode = "nvd_baseline_pause_applied"
			detail = "nvd baseline paused; planner will hold at current checkpoint position (baseline_paused)"
			h.Instruments.RecordNVDBaselineControlTransition(r.Context(), telemetry.NVDBaselineControlActionPaused)
		}
		h.recordNVDBaselineControlAudit(r.Context(), governanceaudit.DecisionAllowed, auditCode, authCtx, correlationID, req.BaselineRunID, req.Actor)
		logNVDBaselineControl(r.Context(), action, status, req, row, authCtx, correlationID)
		querycontract.WriteJSON(w, http.StatusOK, buildNVDBaselineControlMutationResponse(status, changed, detail, row))
		return
	}

	row, changed, err = controlStore.ResumeNVDBaseline(r.Context(), req.BaselineRunID, req.Reason, req.Actor)
	if err != nil {
		writeMutationFailure(w, r, err, resumeNVDBaselineFailedMessage)
		return
	}
	h.Instruments.RecordNVDBaselinePaused(r.Context(), false)
	status := "not_paused"
	auditCode := "nvd_baseline_resume_not_paused"
	detail := "nvd baseline is not paused; nothing changed"
	if changed {
		status = "resumed"
		auditCode = "nvd_baseline_resume_applied"
		detail = "nvd baseline resumed; planner will continue from its current checkpoint position"
		h.Instruments.RecordNVDBaselineControlTransition(r.Context(), telemetry.NVDBaselineControlActionResumed)
	}
	h.recordNVDBaselineControlAudit(r.Context(), governanceaudit.DecisionAllowed, auditCode, authCtx, correlationID, req.BaselineRunID, req.Actor)
	logNVDBaselineControl(r.Context(), action, status, req, row, authCtx, correlationID)
	querycontract.WriteJSON(w, http.StatusOK, buildNVDBaselineControlMutationResponse(status, changed, detail, row))
}

// nvdBaselineStatus returns the current operator pause/resume control status
// for one NVD baseline run (eshu-hq/eshu#10829).
// GET /api/v0/admin/nvd-baseline/status?baseline_run_id=<id>
func (h *Handler) nvdBaselineStatus(w http.ResponseWriter, r *http.Request) {
	controlStore, ok := h.resolveNVDBaselineControlStore(w)
	if !ok {
		return
	}
	authCtx, _ := auth.AuthContextFromContext(r.Context())
	if authCtx.Mode != "" && !authCtx.AllScopes {
		querycontract.WriteError(w, http.StatusForbidden, "reading NVD baseline pause status requires an admin (all-scopes) token")
		return
	}
	runID := strings.TrimSpace(r.URL.Query().Get("baseline_run_id"))
	if runID == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "baseline_run_id query parameter is required")
		return
	}
	if utf8.RuneCountInString(runID) > maxNVDBaselineControlFieldLength {
		querycontract.WriteError(w, http.StatusBadRequest, "baseline_run_id query parameter must be at most 512 characters")
		return
	}
	row, found, err := controlStore.ReadNVDBaselineControl(r.Context(), runID)
	if err != nil {
		writeMutationFailure(w, r, err, statusNVDBaselineFailedMessage)
		return
	}
	if !found {
		row = NVDBaselineControlRow{BaselineRunID: runID}
	}
	state := "running"
	holdReason := ""
	if row.Paused {
		state = "paused"
		holdReason = coordvuln.NVDBaselineHoldPaused
	}
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"baseline_run_id": row.BaselineRunID,
		"paused":          row.Paused,
		"state":           state,
		"hold_reason":     holdReason,
		"paused_at":       formatOptionalTimestamp(row.PausedAt),
		"resumed_at":      formatOptionalTimestamp(row.ResumedAt),
		"reason":          row.Reason,
		"actor":           row.Actor,
		"revision":        row.Revision,
		"updated_at":      formatOptionalZeroTime(row.UpdatedAt),
	})
}

func buildNVDBaselineControlMutationResponse(status string, changed bool, detail string, row NVDBaselineControlRow) map[string]any {
	holdReason := ""
	if row.Paused {
		holdReason = coordvuln.NVDBaselineHoldPaused
	}
	return map[string]any{
		"status":          status,
		"changed":         changed,
		"baseline_run_id": row.BaselineRunID,
		"paused":          row.Paused,
		"hold_reason":     holdReason,
		"paused_at":       formatOptionalTimestamp(row.PausedAt),
		"resumed_at":      formatOptionalTimestamp(row.ResumedAt),
		"reason":          row.Reason,
		"actor":           row.Actor,
		"revision":        row.Revision,
		"updated_at":      formatOptionalZeroTime(row.UpdatedAt),
		"detail":          detail,
	}
}

func formatOptionalTimestamp(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func formatOptionalZeroTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func (h *Handler) recordNVDBaselineControlAudit(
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
		scopeIDHash = audit.IdentityHash("nvd_baseline_control:" + baselineRunID)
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

func logNVDBaselineControl(
	ctx context.Context,
	action string,
	outcome string,
	req nvdBaselineControlMutationRequest,
	row NVDBaselineControlRow,
	authCtx auth.AuthContext,
	correlationID string,
) {
	actorClass, actorIDHash := resolveTripCloseActor(authCtx, req.Actor)
	slog.Default().LogAttrs(ctx, slog.LevelInfo, "nvd baseline control decision",
		telemetry.EventAttr("admin.nvd_baseline."+action),
		slog.String("action", action),
		slog.String("outcome", outcome),
		slog.String("baseline_run_id", req.BaselineRunID),
		slog.Bool("paused", row.Paused),
		slog.Int64("revision", row.Revision),
		slog.String("actor", req.Actor),
		slog.String("actor_class", string(actorClass)),
		slog.String("actor_id_hash", actorIDHash),
		slog.String("reason", req.Reason),
		slog.String("correlation_id", correlationID),
	)
}
