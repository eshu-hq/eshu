// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scoperetirement

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

const (
	// ScopeRetirementAdmissionContractVersion versions the #12770 standalone
	// scope retirement admission port.
	ScopeRetirementAdmissionContractVersion = "v0"

	maxScopeSelectors = pgstorage.ScopeRetirementMaxScopes

	scopeRetirementNotConfiguredMessage = "scope retirement handler not configured"
	scopeRetirementFailedMessage        = "scope retirement request failed"
	scopeRetirementLookupFailedMessage  = "scope retirement status lookup failed"
)

// Store is the narrow Postgres contract required by Handler.
type Store interface {
	PreviewScopes(ctx context.Context, scopeIDs []string) ([]pgstorage.ScopeRetirementPreview, error)
	FenceScopes(ctx context.Context, req pgstorage.ScopeRetirementFenceRequest) (pgstorage.ScopeRetirementFenceResult, error)
	GetByID(ctx context.Context, retirementID string) (*pgstorage.ScopeRetirementRecord, error)
}

// ScopeRetirementAdmission aliases Store for versioned core admission wiring.
type ScopeRetirementAdmission = Store

var _ ScopeRetirementAdmission = pgstorage.ScopeRetirementStore{}

// Handler serves POST /api/v0/admin/scope-retirements and
// GET /api/v0/admin/scope-retirements/{id}.
type Handler struct {
	// Store owns Postgres preview, fencing, and status lookup; nil returns 503.
	Store Store
	// Graph is the optional read-only Neo4j query port for dry-run preview counts.
	// Nil returns Postgres-only counts with graph_preview_available=false.
	Graph querycontract.GraphQuery
	// Audit records governance audit events; nil disables audit recording.
	Audit audit.Appender
	// Clock supplies timestamps for audit events; nil uses time.Now().UTC().
	Clock func() time.Time
}

func (h *Handler) now() time.Time {
	if h.Clock != nil {
		return h.Clock()
	}
	return time.Now().UTC()
}

// Mount registers the scope retirement routes unguarded for core's auth-wrapped mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/scope-retirements", h.retireScopes)
	mux.HandleFunc("GET /api/v0/admin/scope-retirements/{id}", h.getRetirementStatus)
}

// MountScopeRetirements registers the scope retirement routes wrapped in
// admin.RequireSharedPrincipal for standalone mutation hosts. Never call Mount
// and MountScopeRetirements on the same mux.
func (h *Handler) MountScopeRetirements(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/scope-retirements", admin.RequireSharedPrincipal(h.retireScopes))
	mux.HandleFunc("GET /api/v0/admin/scope-retirements/{id}", admin.RequireSharedPrincipal(h.getRetirementStatus))
}

type retireScopesRequest struct {
	ScopeIDs        []string `json:"scope_ids"`
	Reason          string   `json:"reason"`
	IdempotencyKey  string   `json:"idempotency_key"`
	DryRun          *bool    `json:"dry_run,omitempty"`
	ConfirmScopeIDs []string `json:"confirm_scope_ids,omitempty"`
}

func (h *Handler) retireScopes(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, scopeRetirementNotConfiguredMessage)
		return
	}
	var req retireScopesRequest
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	authCtx, _ := auth.AuthContextFromContext(r.Context())
	if authCtx.Mode != "" && !authCtx.AllScopes {
		h.recordAudit(r.Context(), authCtx, "", "", governanceaudit.DecisionDenied, "scope_retire_refused_unauthorized")
		querycontract.WriteError(w, http.StatusForbidden, "scope retirement requires an admin (all-scopes) token")
		return
	}

	scopeIDs, err := normalizeScopeIDs(req.ScopeIDs)
	if err != nil {
		h.recordAudit(r.Context(), authCtx, "", "", governanceaudit.DecisionDenied, "scope_retire_refused_invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	dryRun := req.DryRun == nil || *req.DryRun
	if dryRun {
		h.handleDryRun(w, r, authCtx, scopeIDs)
		return
	}

	req.Reason = strings.TrimSpace(req.Reason)
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	if req.Reason == "" {
		h.recordAudit(r.Context(), authCtx, scopeIDs[0], "", governanceaudit.DecisionDenied, "scope_retire_refused_missing_reason")
		querycontract.WriteError(w, http.StatusBadRequest, "reason is required when dry_run is false")
		return
	}
	if req.IdempotencyKey == "" {
		h.recordAudit(r.Context(), authCtx, scopeIDs[0], "", governanceaudit.DecisionDenied, "scope_retire_refused_missing_idempotency_key")
		querycontract.WriteError(w, http.StatusBadRequest, "idempotency_key is required when dry_run is false")
		return
	}
	if !scopeSetsEqual(scopeIDs, req.ConfirmScopeIDs) {
		h.recordAudit(r.Context(), authCtx, scopeIDs[0], req.IdempotencyKey, governanceaudit.DecisionDenied, "scope_retire_refused_confirm_mismatch")
		querycontract.WriteError(w, http.StatusBadRequest, "confirm_scope_ids must match scope_ids exactly when dry_run is false")
		return
	}

	actorClass, actorIDHash := audit.RecoveryActor(authCtx)
	items := make([]pgstorage.ScopeRetirementMarkItem, 0, len(scopeIDs))
	for _, scopeID := range scopeIDs {
		id, err := newScopeRetirementID()
		if err != nil {
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, scopeRetirementFailedMessage)
			return
		}
		items = append(items, pgstorage.ScopeRetirementMarkItem{
			RetirementID: id,
			ScopeID:      scopeID,
			ScopeIDHash:  audit.IdentityHash(scopeID),
		})
	}
	fenceReq := pgstorage.ScopeRetirementFenceRequest{
		Items:              items,
		ReasonCode:         pgstorage.RetirementReasonOperatorRetired,
		ReasonHash:         audit.IdentityHash(req.Reason),
		ActorClass:         string(actorClass),
		ActorIDHash:        actorIDHash,
		IdempotencyKeyHash: audit.IdentityHash(req.IdempotencyKey),
	}
	result, err := h.Store.FenceScopes(r.Context(), fenceReq)
	if err != nil {
		if writeScopeRetirementRefusal(w, err) {
			h.recordAudit(r.Context(), authCtx, refusalScopeID(err, scopeIDs[0]), req.IdempotencyKey, governanceaudit.DecisionDenied, refusalReasonCode(err))
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, scopeRetirementFailedMessage)
		return
	}
	for _, rec := range result.Retirements {
		h.recordAudit(r.Context(), authCtx, rec.ScopeID, req.IdempotencyKey, governanceaudit.DecisionAllowed, "scope_retire_accepted")
	}
	entries := make([]map[string]any, 0, len(result.Retirements))
	for _, rec := range result.Retirements {
		entries = append(entries, map[string]any{
			"retirement_id":  rec.RetirementID,
			"scope_id":       rec.ScopeID,
			"collector_kind": rec.CollectorKind,
			"state":          rec.State,
			"phase":          rec.Phase,
			"requested_at":   rec.RequestedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	querycontract.WriteJSON(w, http.StatusAccepted, map[string]any{
		"status":          "accepted",
		"retirements":     entries,
		"idempotency_key": req.IdempotencyKey,
		"duplicate":       result.Duplicate,
	})
}

func (h *Handler) handleDryRun(w http.ResponseWriter, r *http.Request, authCtx auth.AuthContext, scopeIDs []string) {
	previews, err := h.Store.PreviewScopes(r.Context(), scopeIDs)
	if err != nil {
		if writeScopeRetirementRefusal(w, err) {
			h.recordAudit(r.Context(), authCtx, refusalScopeID(err, scopeIDs[0]), "", governanceaudit.DecisionDenied, refusalReasonCode(err))
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, scopeRetirementFailedMessage)
		return
	}
	graphAvailable := h.Graph != nil
	scopes := make([]map[string]any, 0, len(previews))
	for _, p := range previews {
		entry := map[string]any{
			"scope_id":       p.ScopeID,
			"collector_kind": p.CollectorKind,
			"postgres_rows": map[string]int64{
				"scope_generations":                    p.Generations,
				"fact_records":                         p.FactRecords,
				"fact_work_items":                      p.FactWorkItems,
				"workflow_work_items":                  p.WorkflowWorkItems,
				"shared_projection_intents":            p.SharedIntents,
				"shared_projection_unroutable_intents": p.UnroutableIntents,
				"collector_generation_dead_letters":    p.DeadLetters,
			},
		}
		if graphAvailable {
			graphCounts, err := sourcecypher.PreviewStandaloneScopeGraph(r.Context(), h.Graph, p.ScopeID)
			if err != nil {
				tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, scopeRetirementFailedMessage)
				return
			}
			entry["graph_nodes"] = graphCounts.Nodes
			entry["graph_relationships"] = graphCounts.Relationships
		}
		scopes = append(scopes, entry)
	}
	for _, scopeID := range scopeIDs {
		h.recordAudit(r.Context(), authCtx, scopeID, "", governanceaudit.DecisionAllowed, "scope_retire_dry_run")
	}
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"status":                  "dry_run",
		"dry_run":                 true,
		"graph_preview_available": graphAvailable,
		"scopes":                  scopes,
	})
}

func (h *Handler) getRetirementStatus(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, scopeRetirementNotConfiguredMessage)
		return
	}
	authCtx, _ := auth.AuthContextFromContext(r.Context())
	if authCtx.Mode != "" && !authCtx.AllScopes {
		querycontract.WriteError(w, http.StatusForbidden, "scope retirement status requires an admin (all-scopes) token")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "retirement id is required")
		return
	}
	rec, err := h.Store.GetByID(r.Context(), id)
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, scopeRetirementLookupFailedMessage)
		return
	}
	if rec == nil {
		querycontract.WriteError(w, http.StatusNotFound, "scope retirement not found")
		return
	}
	rowsDeleted := rec.RowsDeleted
	if rowsDeleted == nil {
		rowsDeleted = map[string]int64{}
	}
	body := map[string]any{
		"retirement_id":               rec.RetirementID,
		"scope_id":                    rec.ScopeID,
		"collector_kind":              rec.CollectorKind,
		"state":                       rec.State,
		"phase":                       rec.Phase,
		"rows_deleted":                rowsDeleted,
		"graph_nodes_deleted":         rec.GraphNodesDeleted,
		"graph_relationships_deleted": rec.GraphRelationshipsDeleted,
		"attempt_count":               rec.AttemptCount,
		"last_error_class":            rec.LastErrorClass,
		"requested_at":                rec.RequestedAt.UTC().Format(time.RFC3339Nano),
		"retired_at":                  nil,
		"updated_at":                  rec.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
	if rec.RetiredAt != nil {
		body["retired_at"] = rec.RetiredAt.UTC().Format(time.RFC3339Nano)
	}
	querycontract.WriteJSON(w, http.StatusOK, body)
}

func normalizeScopeIDs(raw []string) ([]string, error) {
	if len(raw) == 0 || len(raw) > maxScopeSelectors {
		return nil, fmt.Errorf("want 1 to %d scope_ids, got %d", maxScopeSelectors, len(raw))
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return nil, fmt.Errorf("scope_ids entries must be non-empty")
		}
		if _, dup := seen[trimmed]; dup {
			return nil, fmt.Errorf("duplicate scope_id %q", trimmed)
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out, nil
}

func scopeSetsEqual(want, got []string) bool {
	if len(got) != len(want) {
		return false
	}
	a := make([]string, len(want))
	copy(a, want)
	b := make([]string, len(got))
	for i, s := range got {
		b[i] = strings.TrimSpace(s)
	}
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func writeScopeRetirementRefusal(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, pgstorage.ErrScopeRetirementNotFound),
		errors.Is(err, pgstorage.ErrScopeRetirementRepositoryScope),
		errors.Is(err, pgstorage.ErrScopeRetirementUnsupportedCollectorKind),
		errors.Is(err, pgstorage.ErrScopeRetirementHasChildren):
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return true
	case errors.Is(err, pgstorage.ErrScopeRetirementLiveWork),
		errors.Is(err, pgstorage.ErrScopeRetirementAlreadyOpen):
		querycontract.WriteError(w, http.StatusConflict, err.Error())
		return true
	default:
		return false
	}
}

func refusalScopeID(err error, fallback string) string {
	var ref *pgstorage.ScopeRetirementRefusalError
	if errors.As(err, &ref) && strings.TrimSpace(ref.ScopeID) != "" {
		return ref.ScopeID
	}
	return fallback
}

func refusalReasonCode(err error) string {
	switch {
	case errors.Is(err, pgstorage.ErrScopeRetirementNotFound):
		return "scope_retire_refused_not_found"
	case errors.Is(err, pgstorage.ErrScopeRetirementRepositoryScope):
		return "scope_retire_refused_repository_scope"
	case errors.Is(err, pgstorage.ErrScopeRetirementUnsupportedCollectorKind):
		return "scope_retire_refused_unsupported_collector_kind"
	case errors.Is(err, pgstorage.ErrScopeRetirementHasChildren):
		return "scope_retire_refused_has_children"
	case errors.Is(err, pgstorage.ErrScopeRetirementLiveWork):
		return "scope_retire_refused_live_work"
	case errors.Is(err, pgstorage.ErrScopeRetirementAlreadyOpen):
		return "scope_retire_refused_already_open"
	default:
		return "scope_retire_refused"
	}
}

func newScopeRetirementID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("scope retirement id: %w", err)
	}
	return "sr_" + hex.EncodeToString(raw[:]), nil
}

func (h *Handler) recordAudit(
	ctx context.Context,
	authCtx auth.AuthContext,
	scopeID string,
	idempotencyKey string,
	decision governanceaudit.Decision,
	reasonCode string,
) {
	if h.Audit == nil {
		return
	}
	actorClass, actorIDHash := audit.RecoveryActor(authCtx)
	event := governanceaudit.Event{
		Type:               governanceaudit.EventTypeAdminRetirementAction,
		ActorClass:         actorClass,
		ActorIDHash:        actorIDHash,
		ScopeClass:         governanceaudit.ScopeClassCollectorKind,
		Decision:           decision,
		ReasonCode:         reasonCode,
		PolicyRevisionHash: authCtx.PolicyRevisionHash,
		OccurredAt:         h.now(),
	}
	if scopeID != "" {
		event.ScopeIDHash = audit.IdentityHash(scopeID)
	}
	if idempotencyKey != "" {
		event.CorrelationID = audit.IdentityHash(idempotencyKey)
	}
	appendCtx, cancel := context.WithTimeout(ctx, audit.AppendTimeout)
	defer cancel()
	_ = h.Audit.Append(appendCtx, []governanceaudit.Event{event})
}
