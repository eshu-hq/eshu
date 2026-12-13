// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// Fixed client-facing text of the terminal-failure reads. A store error quotes
// SQL, hosts, and connection settings, so err.Error() never reaches a body.
const (
	terminalFailureNotConfiguredMessage = "collector terminal failure acknowledgement is not configured"
	collectorFailuresQueryFailedMessage = "collector terminal failure query failed"
	acknowledgementsQueryFailedMessage  = "collector terminal failure acknowledgement query failed"
	collectorFailuresForbiddenMessage   = "listing collector terminal failures requires an admin (all-scopes) token"
	acknowledgementsForbiddenMessage    = "reading collector terminal failure acknowledgements requires an admin (all-scopes) token"
)

// TerminalFailureListFilter names the one collector instance whose unresolved
// terminal failures ListTerminalFailures returns, one page at a time. Limit
// counts scopes (default 100, at most 500, applied by the store); a scope can
// list two items, one unacknowledged and one acknowledged. Cursor is the last
// scope id of the previous page.
type TerminalFailureListFilter struct {
	CollectorKind string
	InstanceID    string
	Limit         int
	Cursor        string
}

// TerminalFailureListItem is one unresolved terminal failure of a scope. Class
// and operation are bounded tokens, never a failure message. AcknowledgedAt is
// zero unless Acknowledged.
type TerminalFailureListItem struct {
	ScopeID          string
	FailureClass     string
	FailureOperation string
	FailedAt         time.Time
	WorkItemID       string
	Acknowledged     bool
	AcknowledgedAt   time.Time
}

// TerminalFailureListPage is one page of ListTerminalFailures, ordered by scope
// id then unacknowledged before acknowledged. NextCursor is set exactly when
// Truncated is.
type TerminalFailureListPage struct {
	Items      []TerminalFailureListItem
	Truncated  bool
	NextCursor string
}

// TerminalFailureAckRecord is a stored acknowledgement as an admin reads it.
// Unlike every status surface, it carries the operator's reason.
type TerminalFailureAckRecord struct {
	CollectorKind  string
	InstanceID     string
	ScopeID        string
	FailureClass   string
	FailureAt      time.Time
	WorkItemID     string
	Reason         string
	ActorClass     string
	CorrelationID  string
	AcknowledgedAt time.Time
}

// TerminalFailureAckListFilter narrows ListTerminalFailureAcks. Empty fields
// match everything. Limit defaults to 100 and is capped at 500 by the store.
type TerminalFailureAckListFilter struct {
	CollectorKind string
	InstanceID    string
	ScopeID       string
	Limit         int
	Offset        int
}

// CollectorFailureStore is the minimal port the collector-failures discovery
// read goes through. The page it returns already carries bounded failure
// classes and operations; the store owns the instance window, the resolved and
// acknowledgement-cover predicates, and the extension-hosted class bounding.
type CollectorFailureStore interface {
	ListTerminalFailures(ctx context.Context, filter TerminalFailureListFilter) (TerminalFailureListPage, error)
}

// TerminalFailureAckReader is the minimal port the acknowledgement read goes
// through: one bounded list of stored acknowledgements with bounded classes.
type TerminalFailureAckReader interface {
	ListTerminalFailureAcks(ctx context.Context, filter TerminalFailureAckListFilter) ([]TerminalFailureAckRecord, error)
}

// TerminalFailureReadStore is the read-only terminal-failure port: both reads
// and no writer method. It deliberately has no ResolveTarget or Acknowledge,
// so a holder can serve the reads but cannot mark a failure known and
// expected. A core acknowledgement store satisfies it.
type TerminalFailureReadStore interface {
	CollectorFailureStore
	TerminalFailureAckReader
}

// AdminGate reports whether the caller may use an admin-only terminal-failure
// read. A nil gate means the caller's own auth chain already decided. Core
// passes its all-scopes rule here (a scoped principal is denied; unauthenticated
// dev mode is open) because the rule must run after the body decodes and
// before field validation, exactly where core answers it.
type AdminGate func(r *http.Request) bool

// ServeCollectorFailuresQuery answers the per-instance terminal-failure
// discovery read (POST /api/v0/admin/collector-failures/query) with no gate:
// the caller MUST wrap it in its own admin auth chain. See
// ServeCollectorFailuresQueryGated for the contract.
func ServeCollectorFailuresQuery(w http.ResponseWriter, r *http.Request, store CollectorFailureStore, onStoreError StoreErrorHandler) {
	ServeCollectorFailuresQueryGated(w, r, store, onStoreError, nil)
}

// ServeCollectorFailuresQueryGated is ServeCollectorFailuresQuery with an
// admin gate. The answer order is core's: nil store 503, bad JSON 400, gate
// 403, missing collector_kind or instance_id 400, then the store. A store
// failure first offers onStoreError the reader verdicts (nil skips); then a
// client cancel answers 499, anything else the fixed 500. Success answers
// {count, truncated, items} plus next_cursor exactly when truncated.
func ServeCollectorFailuresQueryGated(w http.ResponseWriter, r *http.Request, store CollectorFailureStore, onStoreError StoreErrorHandler, allow AdminGate) {
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, terminalFailureNotConfiguredMessage)
		return
	}
	var req struct {
		CollectorKind string `json:"collector_kind"`
		InstanceID    string `json:"instance_id"`
		Limit         int    `json:"limit"`
		Cursor        string `json:"cursor"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.CollectorKind = strings.TrimSpace(req.CollectorKind)
	req.InstanceID = strings.TrimSpace(req.InstanceID)
	if allow != nil && !allow(r) {
		writeError(w, http.StatusForbidden, collectorFailuresForbiddenMessage)
		return
	}
	if req.CollectorKind == "" || req.InstanceID == "" {
		writeError(w, http.StatusBadRequest, "collector_kind and instance_id are required")
		return
	}
	effectiveLimit, _, errMsg := validateBodyLimitOffset(req.Limit, 0, adminQueryDefaultLimit, adminQueryMaxLimit)
	if errMsg != "" {
		writeError(w, http.StatusBadRequest, errMsg)
		return
	}
	page, err := store.ListTerminalFailures(r.Context(), TerminalFailureListFilter{
		CollectorKind: req.CollectorKind, InstanceID: req.InstanceID, Limit: req.Limit, Cursor: req.Cursor,
	})
	if err != nil {
		answerTerminalFailureStoreError(w, r, err, onStoreError, collectorFailuresQueryFailedMessage)
		return
	}
	items := make([]map[string]any, 0, len(page.Items))
	for _, item := range page.Items {
		entry := map[string]any{
			"scope_id":          item.ScopeID,
			"failure_class":     item.FailureClass,
			"failure_operation": item.FailureOperation,
			"failed_at":         item.FailedAt.UTC().Format(time.RFC3339),
			"work_item_id":      item.WorkItemID,
			"acknowledged":      item.Acknowledged,
		}
		if item.Acknowledged {
			entry["acknowledged_at"] = item.AcknowledgedAt.UTC().Format(time.RFC3339)
		}
		items = append(items, entry)
	}
	body := map[string]any{"count": len(items), "truncated": page.Truncated, "items": items}
	var nextArgs map[string]any
	if page.Truncated {
		body["next_cursor"] = page.NextCursor
		if page.NextCursor != "" {
			nextArgs = map[string]any{"cursor": page.NextCursor}
		}
	}
	body["pagination"] = paginationCursorLowerBound(len(items), effectiveLimit, strings.TrimSpace(req.Cursor) != "", page.Truncated, nextArgs)
	writeJSON(w, http.StatusOK, body)
}

// ServeAcknowledgementsQuery answers the admin-only acknowledgement read
// (POST /api/v0/admin/collector-failures/acknowledgements/query) with no gate:
// the caller MUST wrap it in its own admin auth chain, because the answer
// carries the operator's reason. See ServeAcknowledgementsQueryGated.
func ServeAcknowledgementsQuery(w http.ResponseWriter, r *http.Request, store TerminalFailureAckReader, onStoreError StoreErrorHandler) {
	ServeAcknowledgementsQueryGated(w, r, store, onStoreError, nil)
}

// ServeAcknowledgementsQueryGated is ServeAcknowledgementsQuery with an admin
// gate. The answer order is core's: nil store 503, bad JSON 400, gate 403, then
// the store. All selectors are optional and pass to the store untrimmed (the
// store trims and bounds the limit). Success answers {count, acknowledgements}.
func ServeAcknowledgementsQueryGated(w http.ResponseWriter, r *http.Request, store TerminalFailureAckReader, onStoreError StoreErrorHandler, allow AdminGate) {
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, terminalFailureNotConfiguredMessage)
		return
	}
	var req struct {
		CollectorKind string `json:"collector_kind"`
		InstanceID    string `json:"instance_id"`
		ScopeID       string `json:"scope_id"`
		Limit         int    `json:"limit"`
		Offset        int    `json:"offset"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if allow != nil && !allow(r) {
		writeError(w, http.StatusForbidden, acknowledgementsForbiddenMessage)
		return
	}
	limit, offset, errMsg := validateBodyLimitOffset(req.Limit, req.Offset, adminQueryDefaultLimit, adminQueryMaxLimit)
	if errMsg != "" {
		writeError(w, http.StatusBadRequest, errMsg)
		return
	}
	records, err := store.ListTerminalFailureAcks(r.Context(), TerminalFailureAckListFilter{
		CollectorKind: req.CollectorKind, InstanceID: req.InstanceID, ScopeID: req.ScopeID, Limit: limit + 1, Offset: offset,
	})
	if err != nil {
		answerTerminalFailureStoreError(w, r, err, onStoreError, acknowledgementsQueryFailedMessage)
		return
	}
	truncated := len(records) > limit
	if truncated {
		records = records[:limit]
	}
	items := make([]map[string]any, 0, len(records))
	for _, record := range records {
		items = append(items, map[string]any{
			"collector_kind":  record.CollectorKind,
			"instance_id":     record.InstanceID,
			"scope_id":        record.ScopeID,
			"failure_class":   record.FailureClass,
			"failed_at":       record.FailureAt.UTC().Format(time.RFC3339),
			"work_item_id":    record.WorkItemID,
			"reason":          record.Reason,
			"actor_class":     record.ActorClass,
			"correlation_id":  record.CorrelationID,
			"acknowledged_at": record.AcknowledgedAt.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count":            len(items),
		"limit":            limit,
		"offset":           offset,
		"truncated":        truncated,
		"next_offset":      nextOffsetPtr(offset, len(items), truncated),
		"pagination":       paginationOffsetLowerBound(len(items), limit, offset, truncated),
		"acknowledgements": items,
	})
}

// answerTerminalFailureStoreError answers a failed read: the reader-verdict
// hook first (nil skips), then 499 for a client cancel, else the fixed 500.
func answerTerminalFailureStoreError(w http.ResponseWriter, r *http.Request, err error, onStoreError StoreErrorHandler, message string) {
	if onStoreError != nil && onStoreError(w, r, err) {
		return
	}
	if clientCanceled(r.Context(), err) {
		writeError(w, clientClosedStatus, message)
		return
	}
	writeError(w, http.StatusInternalServerError, message)
}
