// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	changedSincePoisonedLinkSchemaVersion = "eshu.admin.changed_since_poisoned_links.v1"
	changedSincePoisonedLinkMaxLimit      = 500
	changedSincePoisonedLinkMaxTimeout    = 30 * time.Second

	// changedSinceLinkStatusPoisoned and changedSinceLinkStatusRetrying are
	// the two derived statuses this read exposes, and the two values the
	// request's optional status filter accepts (#7290, #7127 ruling 8.10).
	changedSinceLinkStatusPoisoned = "poisoned"
	changedSinceLinkStatusRetrying = "retrying"
)

// ChangedSincePoisonedLink is a bounded operator-facing view of one durable
// changed_since_scope_cursor row that is either poisoned or retrying. Its
// home is the apilib proof-read extraction; this alias keeps the core store
// and callers compiling against one row type.
type ChangedSincePoisonedLink = apilibadmin.ChangedSincePoisonedLink

// ChangedSincePoisonedLinkFilter constrains the bounded, deterministic
// changed-since poisoned/retrying link read (#7290). Its home is the apilib
// proof-read extraction; this alias keeps the core store and callers
// compiling against one filter type.
type ChangedSincePoisonedLinkFilter = apilibadmin.ChangedSincePoisonedLinkFilter

// ChangedSincePoisonedLinksHandler mounts only the bounded changed-since
// poisoned/retrying link read surface, mirroring DeadLetterListHandler and
// InputInvalidFactListHandler's read-only mounts for the MCP satellite (which
// has no full Handler exposing mutations).
type ChangedSincePoisonedLinksHandler struct {
	Store       ReadStore
	Instruments *telemetry.Instruments
}

// Mount registers the changed-since poisoned-links list read without
// exposing admin mutations.
func (h *ChangedSincePoisonedLinksHandler) Mount(mux *http.ServeMux) {
	admin := &Handler{ReadStore: h.Store, Instruments: h.Instruments}
	mux.HandleFunc("POST /api/v0/admin/changed-since/poisoned-links/query", admin.listChangedSincePoisonedLinks)
}

// listChangedSincePoisonedLinks returns a bounded, scoped page of durable
// changed_since_scope_cursor rows that are poisoned or retrying (#7290).
// POST /api/v0/admin/changed-since/poisoned-links/query
func (h *Handler) listChangedSincePoisonedLinks(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	if h.readStore() == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin store not configured")
		return
	}

	var req struct {
		Status    string `json:"status"`
		ScopeID   string `json:"scope_id"`
		Cursor    string `json:"cursor"`
		Limit     int    `json:"limit"`
		TimeoutMS int    `json:"timeout_ms"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Limit <= 0 {
		querycontract.WriteError(w, http.StatusBadRequest, "limit is required and must be between 1 and 500")
		return
	}
	if req.Limit > changedSincePoisonedLinkMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, "limit must be <= 500")
		return
	}
	if req.TimeoutMS <= 0 {
		querycontract.WriteError(w, http.StatusBadRequest, "timeout_ms is required and must be between 1 and 30000")
		return
	}
	timeout := time.Duration(req.TimeoutMS) * time.Millisecond
	if timeout > changedSincePoisonedLinkMaxTimeout {
		querycontract.WriteError(w, http.StatusBadRequest, "timeout_ms must be <= 30000")
		return
	}
	status := strings.TrimSpace(req.Status)
	if status != "" && status != changedSinceLinkStatusPoisoned && status != changedSinceLinkStatusRetrying {
		querycontract.WriteError(w, http.StatusBadRequest, "status must be poisoned or retrying")
		return
	}

	hasCursor := strings.TrimSpace(req.Cursor) != ""
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		writeChangedSincePoisonedLinkList(w, req.Limit, hasCursor, false, nil)
		return
	}

	filter := ChangedSincePoisonedLinkFilter{
		Status:               status,
		ScopeID:              strings.TrimSpace(req.ScopeID),
		Cursor:               strings.TrimSpace(req.Cursor),
		AllowedRepositoryIDs: access.GrantedRepositoryIDs(),
		AllowedScopeIDs:      access.GrantedScopeIDs(),
		Limit:                req.Limit + 1,
		Timeout:              timeout,
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	ctx, span := otel.Tracer(telemetry.DefaultSignalName).Start(ctx, "query.changed_since_poisoned_links",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.sql.table", "changed_since_scope_cursor"),
			attribute.String("changed_since.poisoned_links.status_filter", status),
		),
	)
	defer span.End()

	items, err := h.readStore().ListChangedSincePoisonedLinks(ctx, filter)
	h.recordChangedSincePoisonedLinksQuery(ctx, start, err)
	if err != nil {
		// A client cancel is not a fault of this read: keep the child span
		// free of the exception the same way the request span is.
		if !tracing.ClientCanceled(r.Context(), err) {
			span.RecordError(err)
		}
		writeBoundedReadFailure(w, r, ctx, err, poisonedLinkListCapability, poisonedLinkListTimeoutMessage, poisonedLinkListFailedMessage)
		return
	}
	truncated := len(items) > req.Limit
	if truncated {
		items = items[:req.Limit]
	}
	span.SetAttributes(attribute.Int("changed_since.poisoned_links.count", len(items)))
	writeChangedSincePoisonedLinkList(w, req.Limit, hasCursor, truncated, items)
}

// recordChangedSincePoisonedLinksQuery records the query-duration histogram
// and, on failure, the reason-labeled error counter for the bounded
// changed-since poisoned-links read (#7290). A nil h.Instruments (the default
// for callers that have not wired telemetry) makes this a no-op.
func (h *Handler) recordChangedSincePoisonedLinksQuery(ctx context.Context, start time.Time, err error) {
	if h.Instruments == nil {
		return
	}
	if h.Instruments.QueryChangedSincePoisonedLinksDuration != nil {
		h.Instruments.QueryChangedSincePoisonedLinksDuration.Record(ctx, time.Since(start).Seconds())
	}
	if err == nil || h.Instruments.QueryChangedSincePoisonedLinksErrors == nil {
		return
	}
	reason := "store_error"
	if errors.Is(err, context.DeadlineExceeded) {
		reason = "timeout"
	}
	h.Instruments.QueryChangedSincePoisonedLinksErrors.Add(ctx, 1, metric.WithAttributes(telemetry.AttrReason(reason)))
}

func writeChangedSincePoisonedLinkList(w http.ResponseWriter, limit int, hasCursor, truncated bool, items []ChangedSincePoisonedLink) {
	response := map[string]any{
		"schema_version": changedSincePoisonedLinkSchemaVersion,
		"limit":          limit,
		"count":          len(items),
		"truncated":      truncated,
		"items":          nonNilChangedSincePoisonedLinks(items),
	}
	var nextArgs map[string]any
	if truncated && len(items) > 0 {
		nextCursor := items[len(items)-1].ScopeID
		response["next_cursor"] = nextCursor
		nextArgs = map[string]any{"cursor": nextCursor}
	}
	response["pagination"] = pagination.CursorLowerBound(len(items), limit, hasCursor, truncated, nextArgs, "")
	querycontract.WriteJSON(w, http.StatusOK, response)
}

func nonNilChangedSincePoisonedLinks(items []ChangedSincePoisonedLink) []ChangedSincePoisonedLink {
	if items == nil {
		return []ChangedSincePoisonedLink{}
	}
	return items
}
