// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	inputInvalidFactListSchemaVersion = "eshu.admin.input_invalid_facts.v1"
	inputInvalidFactListMaxLimit      = 500
	inputInvalidFactListMaxTimeout    = 30 * time.Second
)

// InputInvalidFactListHandler mounts only the bounded
// reducer_input_invalid_facts read surface (issue #4630), mirroring
// AdminDeadLetterListHandler's read-only mount for the MCP satellite (which has
// no full Handler exposing mutations).
type InputInvalidFactListHandler struct {
	Store       ReadStore
	Instruments *telemetry.Instruments
}

// Mount registers the input-invalid-facts list read without exposing admin
// mutations.
func (h *InputInvalidFactListHandler) Mount(mux *http.ServeMux) {
	admin := &Handler{ReadStore: h.Store, Instruments: h.Instruments}
	mux.HandleFunc("POST /api/v0/admin/input-invalid-facts/query", admin.listInputInvalidFacts)
}

// listInputInvalidFacts returns a bounded, scoped page of durable
// reducer_input_invalid_facts rows for one scope generation (issue #4630).
// POST /api/v0/admin/input-invalid-facts/query
func (h *Handler) listInputInvalidFacts(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	if h.readStore() == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin store not configured")
		return
	}

	var req struct {
		ScopeID      string `json:"scope_id"`
		GenerationID string `json:"generation_id"`
		Domain       string `json:"domain"`
		FactKind     string `json:"fact_kind"`
		Limit        int    `json:"limit"`
		Offset       int    `json:"offset"`
		TimeoutMS    int    `json:"timeout_ms"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.ScopeID) == "" || strings.TrimSpace(req.GenerationID) == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "scope_id and generation_id are required")
		return
	}
	if req.Limit <= 0 {
		querycontract.WriteError(w, http.StatusBadRequest, "limit is required and must be between 1 and 500")
		return
	}
	if req.Limit > inputInvalidFactListMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, "limit must be <= 500")
		return
	}
	if req.Offset < 0 {
		querycontract.WriteError(w, http.StatusBadRequest, "offset must be >= 0")
		return
	}
	if req.TimeoutMS <= 0 {
		querycontract.WriteError(w, http.StatusBadRequest, "timeout_ms is required and must be between 1 and 30000")
		return
	}
	timeout := time.Duration(req.TimeoutMS) * time.Millisecond
	if timeout > inputInvalidFactListMaxTimeout {
		querycontract.WriteError(w, http.StatusBadRequest, "timeout_ms must be <= 30000")
		return
	}

	scopeID := strings.TrimSpace(req.ScopeID)
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		writeInputInvalidFactList(w, req.Limit, req.Offset, false, nil)
		return
	}

	// Authorization for a scoped token is delegated to the store query,
	// which joins ingestion_scopes and authorizes ScopeID via either a
	// direct scope grant or a repository grant (mirrors
	// ListDeadLetterWorkItems). An in-memory pre-check comparing scopeID
	// against the combined allowed-IDs map is NOT sufficient here: a
	// repository-scoped token grants the repository identifier, not the
	// raw ingestion scope_id, so that comparison would falsely reject a
	// request for a scope_id that legitimately belongs to an allowed
	// repository (codex review on PR #5252, issue #4630).
	filter := InputInvalidFactListFilter{
		ScopeID:              scopeID,
		GenerationID:         strings.TrimSpace(req.GenerationID),
		Domain:               strings.TrimSpace(req.Domain),
		FactKind:             strings.TrimSpace(req.FactKind),
		AllowedRepositoryIDs: access.GrantedRepositoryIDs(),
		AllowedScopeIDs:      access.GrantedScopeIDs(),
		Limit:                req.Limit + 1,
		Offset:               req.Offset,
		Timeout:              timeout,
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	items, err := h.readStore().ListReducerInputInvalidFacts(ctx, filter)
	h.recordInputInvalidFactsQuery(ctx, start, err)
	if err != nil {
		writeBoundedReadFailure(w, r, ctx, err, inputInvalidFactListCapability, inputInvalidFactListTimeoutMessage, inputInvalidFactListFailedMessage)
		return
	}
	truncated := len(items) > req.Limit
	if truncated {
		items = items[:req.Limit]
	}
	writeInputInvalidFactList(w, req.Limit, req.Offset, truncated, items)
}

// recordInputInvalidFactsQuery records the query-duration histogram and, on
// failure, the reason-labeled error counter for the bounded
// reducer_input_invalid_facts read (issue #4630). A nil h.Instruments (the
// default for callers that have not wired telemetry) makes this a no-op.
func (h *Handler) recordInputInvalidFactsQuery(ctx context.Context, start time.Time, err error) {
	if h.Instruments == nil {
		return
	}
	if h.Instruments.QueryInputInvalidFactsDuration != nil {
		h.Instruments.QueryInputInvalidFactsDuration.Record(ctx, time.Since(start).Seconds())
	}
	if err == nil || h.Instruments.QueryInputInvalidFactsErrors == nil {
		return
	}
	reason := "store_error"
	if errors.Is(err, context.DeadlineExceeded) {
		reason = "timeout"
	}
	h.Instruments.QueryInputInvalidFactsErrors.Add(ctx, 1, metric.WithAttributes(telemetry.AttrReason(reason)))
}

func writeInputInvalidFactList(w http.ResponseWriter, limit, offset int, truncated bool, items []InputInvalidFact) {
	querycontract.WriteJSON(w, http.StatusOK, map[string]any{
		"schema_version": inputInvalidFactListSchemaVersion,
		"limit":          limit,
		"offset":         offset,
		"count":          len(items),
		"truncated":      truncated,
		"next_offset":    adminNextOffset(offset, len(items), truncated),
		"pagination":     pagination.OffsetLowerBound(len(items), limit, offset, truncated, ""),
		"items":          nonNilInputInvalidFacts(items),
	})
}

func nonNilInputInvalidFacts(items []InputInvalidFact) []InputInvalidFact {
	if items == nil {
		return []InputInvalidFact{}
	}
	return items
}
