// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// ListCapability identifies the bounded work-items list route over
	// work_items_current.
	ListCapability = "work_items.list"
	// DetailCapability identifies the single work-item detail route over
	// work_items_current.
	DetailCapability = "work_items.detail"

	workItemsListRoute        = "GET /api/v0/work-items"
	workItemDetailRoute       = "GET /api/v0/work-items/{work_item_key}"
	workItemsDefaultLimit     = 50
	workItemsMaxLimit         = 200
	workItemsCursorVersion    = 1
	workItemsCursorMaxBytes   = 4096
	workItemNotFoundMessage   = "work item not found"
	workItemsListFailedMsg    = "list work items failed"
	workItemDetailFailedMsg   = "get work item detail failed"
	workItemsUnavailableMsg   = "work items require the Postgres reducer read model"
	workItemTruthBasisDetails = "resolved via the indexed work-items current-state read model; assignee and reporter identity are never stored or returned"
)

var errBadWorkItemsCursor = errors.New("cursor is invalid or does not match query filters; restart paging without it")

// ReadModelStore reads bounded pages and detail records from work_items_current.
type ReadModelStore interface {
	ListWorkItems(context.Context, ListFilter) ([]Item, error)
	GetWorkItemDetail(context.Context, DetailFilter) (*Item, error)
}

// ListKeyset identifies the last returned work_items_current row for
// deterministic keyset pagination.
type ListKeyset struct {
	UpdatedAt          *time.Time
	WorkItemKey        string
	ScopeID            string
	Provider           string
	ProviderWorkItemID string
}

// ListFilter bounds reads over work_items_current by project, status, issue
// type, priority, epic, sprint, label, component, linked repository, or
// full-text query.
type ListFilter struct {
	ScopeID              string
	Provider             string
	ProjectKey           string
	Status               string
	IssueType            string
	Priority             string
	EpicKey              string
	SprintName           string
	SprintState          string
	Label                string
	Component            string
	LinkedRepositoryID   string
	Query                string
	AllowedRepositoryIDs []string
	After                *ListKeyset
	Limit                int
}

// DetailFilter selects one work item by its key under an optional scope or
// provider qualifier and scoped repository grants.
type DetailFilter struct {
	WorkItemKey          string
	ScopeID              string
	Provider             string
	AllowedRepositoryIDs []string
}

// Item is one closed work_items_current row returned by GET /api/v0/work-items
// and GET /api/v0/work-items/{work_item_key}. Assignee and reporter identity
// are never stored or returned.
type Item struct {
	ScopeID             string                    `json:"scope_id"`
	Provider            string                    `json:"provider"`
	ProviderWorkItemID  string                    `json:"provider_work_item_id"`
	WorkItemKey         string                    `json:"work_item_key"`
	GenerationID        string                    `json:"generation_id,omitempty"`
	FactID              string                    `json:"fact_id,omitempty"`
	ProjectKey          string                    `json:"project_key,omitempty"`
	ProjectName         string                    `json:"project_name,omitempty"`
	IssueType           string                    `json:"issue_type,omitempty"`
	Status              string                    `json:"status,omitempty"`
	Priority            string                    `json:"priority,omitempty"`
	Resolution          string                    `json:"resolution,omitempty"`
	Summary             string                    `json:"summary,omitempty"`
	SourceURL           string                    `json:"source_url,omitempty"`
	ParentKey           string                    `json:"parent_key,omitempty"`
	EpicKey             string                    `json:"epic_key,omitempty"`
	SprintName          string                    `json:"sprint_name,omitempty"`
	SprintState         string                    `json:"sprint_state,omitempty"`
	Labels              []string                  `json:"labels,omitempty"`
	Components          []string                  `json:"components,omitempty"`
	FixVersions         []string                  `json:"fix_versions,omitempty"`
	SubtaskKeys         []string                  `json:"subtask_keys,omitempty"`
	IssueLinks          []pgworkitem.IssueLink    `json:"issue_links,omitempty"`
	LinkedRepositoryIDs []string                  `json:"linked_repository_ids,omitempty"`
	ExternalLinks       []pgworkitem.ExternalLink `json:"external_links,omitempty"`
	CreatedAt           *time.Time                `json:"created_at,omitempty"`
	UpdatedAt           *time.Time                `json:"updated_at,omitempty"`
	ResolvedAt          *time.Time                `json:"resolved_at,omitempty"`
	ObservedAt          time.Time                 `json:"observed_at"`
}

type workItemsCursor struct {
	Version            int    `json:"v"`
	FilterDigest       string `json:"f"`
	UpdatedAt          string `json:"u,omitempty"`
	HasUpdatedAt       bool   `json:"hu,omitempty"`
	WorkItemKey        string `json:"k"`
	ScopeID            string `json:"s"`
	Provider           string `json:"p"`
	ProviderWorkItemID string `json:"i"`
}

func workItemsFilterDigest(f ListFilter) string {
	raw, _ := json.Marshal([]string{
		f.ScopeID, f.Provider, f.ProjectKey, f.Status, f.IssueType, f.Priority,
		f.EpicKey, f.SprintName, f.SprintState, f.Label, f.Component,
		f.LinkedRepositoryID, f.Query,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func encodeWorkItemsCursor(f ListFilter, key ListKeyset) (string, error) {
	c := workItemsCursor{
		Version:            workItemsCursorVersion,
		FilterDigest:       workItemsFilterDigest(f),
		WorkItemKey:        key.WorkItemKey,
		ScopeID:            key.ScopeID,
		Provider:           key.Provider,
		ProviderWorkItemID: key.ProviderWorkItemID,
	}
	if key.UpdatedAt != nil {
		c.HasUpdatedAt = true
		c.UpdatedAt = key.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(payload), nil
}

func decodeWorkItemsCursor(raw string, f ListFilter) (*ListKeyset, error) {
	if len(raw) == 0 || len(raw) > workItemsCursorMaxBytes {
		return nil, errBadWorkItemsCursor
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, errBadWorkItemsCursor
	}
	dec := json.NewDecoder(bytes.NewReader(decoded))
	dec.DisallowUnknownFields()
	var c workItemsCursor
	if err := dec.Decode(&c); err != nil {
		return nil, errBadWorkItemsCursor
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errBadWorkItemsCursor
	}
	if c.Version != workItemsCursorVersion ||
		c.FilterDigest != workItemsFilterDigest(f) ||
		c.WorkItemKey == "" || c.ScopeID == "" || c.Provider == "" || c.ProviderWorkItemID == "" {
		return nil, errBadWorkItemsCursor
	}
	ks := &ListKeyset{
		WorkItemKey:        c.WorkItemKey,
		ScopeID:            c.ScopeID,
		Provider:           c.Provider,
		ProviderWorkItemID: c.ProviderWorkItemID,
	}
	if c.HasUpdatedAt {
		t, err := time.Parse(time.RFC3339Nano, c.UpdatedAt)
		if err != nil {
			return nil, errBadWorkItemsCursor
		}
		utc := t.UTC()
		ks.UpdatedAt = &utc
	}
	return ks, nil
}

func parseWorkItemsLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		return workItemsDefaultLimit, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > workItemsMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", workItemsMaxLimit))
		return 0, false
	}
	return limit, true
}

func (h *Handler) listWorkItems(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryWorkItemsList,
		workItemsListRoute,
		ListCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), ListCapability) {
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			workItemsUnavailableMsg,
			querycontract.ErrorCodeUnsupportedCapability,
			ListCapability,
			h.profile(),
			querycontract.RequiredProfile(ListCapability),
		)
		return
	}
	limit, ok := parseWorkItemsLimit(w, r)
	if !ok {
		return
	}
	filter := ListFilter{
		ScopeID:            strings.TrimSpace(querycontract.QueryParam(r, "scope_id")),
		Provider:           strings.TrimSpace(querycontract.QueryParam(r, "provider")),
		ProjectKey:         strings.TrimSpace(querycontract.QueryParam(r, "project_key")),
		Status:             strings.TrimSpace(querycontract.QueryParam(r, "status")),
		IssueType:          strings.TrimSpace(querycontract.QueryParam(r, "issue_type")),
		Priority:           strings.TrimSpace(querycontract.QueryParam(r, "priority")),
		EpicKey:            strings.TrimSpace(querycontract.QueryParam(r, "epic_key")),
		SprintName:         strings.TrimSpace(querycontract.QueryParam(r, "sprint_name")),
		SprintState:        strings.TrimSpace(querycontract.QueryParam(r, "sprint_state")),
		Label:              strings.TrimSpace(querycontract.QueryParam(r, "label")),
		Component:          strings.TrimSpace(querycontract.QueryParam(r, "component")),
		LinkedRepositoryID: strings.TrimSpace(querycontract.QueryParam(r, "linked_repository_id")),
		Query:              strings.TrimSpace(querycontract.QueryParam(r, "q")),
		Limit:              limit + 1,
	}
	rawCursor := strings.TrimSpace(querycontract.QueryParam(r, "cursor"))
	if rawCursor != "" {
		after, err := decodeWorkItemsCursor(rawCursor, filter)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		filter.After = after
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() || (access.Scoped() && filter.LinkedRepositoryID != "" && !access.AllowsRepositoryID(filter.LinkedRepositoryID)) {
		writeEmptyWorkItemsPage(w, r, h.profile(), limit, rawCursor != "")
		return
	}
	if access.Scoped() {
		filter.AllowedRepositoryIDs = access.RepositorySearchIDs()
	}
	if h.ReadModel == nil {
		querycontract.WriteContractError(
			w, r, http.StatusServiceUnavailable,
			workItemsUnavailableMsg,
			querycontract.ErrorCodeBackendUnavailable,
			ListCapability,
			h.profile(),
			querycontract.RequiredProfile(ListCapability),
		)
		return
	}

	rows, err := h.ReadModel.ListWorkItems(r.Context(), filter)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, ListCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, workItemsListFailedMsg)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	if rows == nil {
		rows = []Item{}
	}
	if access.Scoped() {
		for i := range rows {
			rows[i] = filterItemLinksForAccess(rows[i], access)
		}
	}
	var nextArgs map[string]any
	body := map[string]any{
		"items":     rows,
		"count":     len(rows),
		"limit":     limit,
		"truncated": truncated,
	}
	if truncated && len(rows) > 0 {
		last := rows[len(rows)-1]
		if token, err := encodeWorkItemsCursor(filter, ListKeyset{
			UpdatedAt:          last.UpdatedAt,
			WorkItemKey:        last.WorkItemKey,
			ScopeID:            last.ScopeID,
			Provider:           last.Provider,
			ProviderWorkItemID: last.ProviderWorkItemID,
		}); err == nil {
			body["next_cursor"] = token
			nextArgs = map[string]any{"cursor": token}
		}
	}
	body["pagination"] = pagination.CursorLowerBound(len(rows), limit, rawCursor != "", truncated, nextArgs, "")
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		ListCapability,
		querycontract.TruthBasisSemanticFacts,
		workItemTruthBasisDetails,
	))
}

func (h *Handler) getWorkItemDetail(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryWorkItemDetail,
		workItemDetailRoute,
		DetailCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), DetailCapability) {
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			workItemsUnavailableMsg,
			querycontract.ErrorCodeUnsupportedCapability,
			DetailCapability,
			h.profile(),
			querycontract.RequiredProfile(DetailCapability),
		)
		return
	}
	key := strings.TrimSpace(querycontract.PathParam(r, "work_item_key"))
	if key == "" || strings.EqualFold(key, "evidence") {
		querycontract.WriteError(w, http.StatusBadRequest, "work_item_key is required and cannot be reserved route \"evidence\"")
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		writeWorkItemNotFound(w, r)
		return
	}
	if h.ReadModel == nil {
		querycontract.WriteContractError(
			w, r, http.StatusServiceUnavailable,
			workItemsUnavailableMsg,
			querycontract.ErrorCodeBackendUnavailable,
			DetailCapability,
			h.profile(),
			querycontract.RequiredProfile(DetailCapability),
		)
		return
	}
	filter := DetailFilter{
		WorkItemKey: key,
		ScopeID:     strings.TrimSpace(querycontract.QueryParam(r, "scope_id")),
		Provider:    strings.TrimSpace(querycontract.QueryParam(r, "provider")),
	}
	if access.Scoped() {
		filter.AllowedRepositoryIDs = access.RepositorySearchIDs()
	}
	item, err := h.ReadModel.GetWorkItemDetail(r.Context(), filter)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, DetailCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, workItemDetailFailedMsg)
		return
	}
	if item == nil {
		writeWorkItemNotFound(w, r)
		return
	}
	out := *item
	if access.Scoped() {
		out = filterItemLinksForAccess(out, access)
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, map[string]any{"work_item": out}, querycontract.BuildTruthEnvelope(
		h.profile(),
		DetailCapability,
		querycontract.TruthBasisSemanticFacts,
		workItemTruthBasisDetails,
	))
}

func writeEmptyWorkItemsPage(w http.ResponseWriter, r *http.Request, profile querycontract.QueryProfile, limit int, hasCursor bool) {
	body := map[string]any{
		"items":      []Item{},
		"count":      0,
		"limit":      limit,
		"truncated":  false,
		"pagination": pagination.CursorExact(0, limit, 0, hasCursor, false, nil, ""),
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		profile,
		ListCapability,
		querycontract.TruthBasisSemanticFacts,
		workItemTruthBasisDetails,
	))
}

func writeWorkItemNotFound(w http.ResponseWriter, r *http.Request) {
	querycontract.WriteErrorEnvelope(w, r, http.StatusNotFound, &querycontract.ErrorEnvelope{
		Code:       querycontract.ErrorCodeNotFound,
		Message:    workItemNotFoundMessage,
		Capability: DetailCapability,
	})
}

func filterItemLinksForAccess(item Item, access querycontract.RepositoryAccessFilter) Item {
	if !access.Scoped() {
		return item
	}
	// Strip IssueLinks for scoped callers: repository grants on target work
	// items cannot be proven from this row, so returning them would leak
	// ungranted target keys and summaries.
	item.IssueLinks = nil
	if len(item.LinkedRepositoryIDs) > 0 {
		kept := make([]string, 0, len(item.LinkedRepositoryIDs))
		for _, repoID := range item.LinkedRepositoryIDs {
			if access.AllowsRepositoryID(repoID) {
				kept = append(kept, repoID)
			}
		}
		item.LinkedRepositoryIDs = nonEmptyStrings(kept)
	}
	if len(item.ExternalLinks) > 0 {
		keptLinks := make([]pgworkitem.ExternalLink, 0, len(item.ExternalLinks))
		for _, link := range item.ExternalLinks {
			if !access.AllowsRepositoryID(link.LinkedRepositoryID) {
				continue
			}
			keptLinks = append(keptLinks, link)
		}
		if len(keptLinks) == 0 {
			item.ExternalLinks = nil
		} else {
			item.ExternalLinks = keptLinks
		}
	}
	return item
}

func nonEmptyStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return in
}
