// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/taxonomy"

	"github.com/eshu-hq/eshu/go/internal/query/entitysemantics"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	structuralInventoryCapability   = "code_inventory.structural"
	StructuralInventoryDefaultLimit = 25
	structuralInventoryMaxLimit     = 200
	structuralInventoryMaxOffset    = 10000
)

var errStructuralInventoryUnavailable = errors.New("structural inventory content index is unavailable")

type StructuralInventoryRequest struct {
	RepoID        string `json:"repo_id"`
	Language      string `json:"language"`
	InventoryKind string `json:"inventory_kind"`
	EntityKind    string `json:"entity_kind"`
	FilePath      string `json:"file_path"`
	Symbol        string `json:"symbol"`
	Decorator     string `json:"decorator"`
	MethodName    string `json:"method_name"`
	ClassName     string `json:"class_name"`
	Limit         int    `json:"limit"`
	Offset        int    `json:"offset"`
	// AllowedRepositoryIDs, when set, restricts a corpus-wide (RepoID == "")
	// read to the caller's granted repositories at the SQL WHERE, before the
	// LIMIT/OFFSET page boundary (#5167 filter-before-limit). It is never
	// populated from the request body: the handler fills it from the caller's
	// AuthContext grant through codeContentGrantScope. Empty leaves the read
	// unrestricted, which is what an unscoped caller wants.
	AllowedRepositoryIDs []string `json:"-"`
}

type structuralInventoryContentStore interface {
	InspectStructuralInventory(context.Context, StructuralInventoryRequest) ([]EntityContent, error)
	CountStructuralInventoryByFile(context.Context, StructuralInventoryRequest) ([]StructuralInventoryFileCount, error)
}

// StructuralInventoryFileCount is an aggregated structural inventory row for
// one repo-relative file.
type StructuralInventoryFileCount struct {
	RepoID        string `json:"repo_id"`
	RelativePath  string `json:"relative_path"`
	Language      string `json:"language,omitempty"`
	FunctionCount int    `json:"function_count"`
	SourceBackend string `json:"source_backend"`
	SourceHandle  any    `json:"source_handle"`
	MatchedKind   string `json:"match_kind"`
}

func (h *CodeHandler) handleStructuralInventory(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryCodeStructuralInventory,
		"POST /api/v0/code/structure/inventory",
		structuralInventoryCapability,
	)
	defer span.End()

	var req StructuralInventoryRequest
	if err := querycontract.ReadJSONPositiveLimit(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if querycontract.CapabilityUnsupported(h.profile(), structuralInventoryCapability) {
		WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"structural code inventory requires a supported query profile",
			ErrorCodeUnsupportedCapability,
			structuralInventoryCapability,
			h.profile(),
			querycontract.RequiredProfile(structuralInventoryCapability),
		)
		return
	}
	if err := req.validate(); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !h.applyRepositorySelectorForCapability(w, r, &req.RepoID, structuralInventoryCapability) {
		return
	}

	data, err := h.structuralInventoryData(r.Context(), req)
	if err != nil {
		if writeCodeUnavailable(w, r, err, errStructuralInventoryUnavailable, structuralInventoryCapability) ||
			writeCodeUnavailable(w, r, err, ErrContentSubstringIndexesNotReady, structuralInventoryCapability) {
			return
		}
		writeCodeReadFailure(w, r, err, structuralInventoryCapability, structuralInventoryFailedMessage)
		return
	}

	limit := req.NormalizedLimit()
	results := data.results
	clippedRows := querycontract.ClipRowsSourceCache(results)
	clippedDocstrings := querycontract.ClipRowsDocstring(results, entitysemantics.ReattachSemanticSummary)
	nextOffset := nextStructuralInventoryOffset(req.Offset, len(results), data.truncated)
	pageMeta := pagination.OffsetLowerBound(len(results), limit, req.Offset, data.truncated, "")
	if nextOffset == nil {
		pageMeta.NextArgs = nil
	}
	response := map[string]any{
		"repo_id":        req.RepoID,
		"language":       strings.TrimSpace(req.Language),
		"inventory_kind": req.Kind(),
		"entity_kind":    req.EntityType(),
		"file_path":      strings.TrimSpace(req.FilePath),
		"symbol":         strings.TrimSpace(req.Symbol),
		"decorator":      strings.TrimSpace(req.Decorator),
		"method_name":    strings.TrimSpace(req.MethodName),
		"class_name":     strings.TrimSpace(req.ClassName),
		"limit":          limit,
		"offset":         req.Offset,
		"results":        results,
		"count":          len(results),
		"truncated":      data.truncated,
		"next_offset":    nextOffset,
		"pagination":     pageMeta,
		"source_backend": "postgres_content_store",
	}
	querycontract.AddSourceCacheClipMarkers(response, clippedRows)
	querycontract.AddDocstringClipMarkers(response, clippedDocstrings)
	WriteSuccess(
		w,
		r,
		http.StatusOK,
		response,
		BuildTruthEnvelope(h.profile(), structuralInventoryCapability, TruthBasisContentIndex, "resolved from bounded content-index structural inventory"),
	)
}

type structuralInventoryData struct {
	results   []map[string]any
	truncated bool
}

func (h *CodeHandler) structuralInventoryData(
	ctx context.Context,
	req StructuralInventoryRequest,
) (structuralInventoryData, error) {
	if h == nil || h.Content == nil {
		return structuralInventoryData{}, errStructuralInventoryUnavailable
	}
	reader, ok := h.Content.(structuralInventoryContentStore)
	if !ok {
		return structuralInventoryData{}, errStructuralInventoryUnavailable
	}
	// #5167 code family: structuralInventoryWhere only anchored an explicit
	// repo_id, so a scoped caller who omitted one inventoried every tenant's
	// entities.
	//
	// The empty page is built, not zero-valued: the handler writes this slice
	// straight into `results`, declared as an array in the OpenAPI response,
	// and a nil slice encodes as `null`. Every other branch
	// here returns an allocated slice, so a grantless token was the one caller
	// whose body a generated client could fail to decode.
	allowedRepositoryIDs, blocked := codeContentGrantScope(ctx, req.RepoID)
	if blocked {
		return structuralInventoryData{results: []map[string]any{}}, nil
	}
	displayLimit := req.NormalizedLimit()
	queryReq := req
	queryReq.Limit = displayLimit + 1
	queryReq.AllowedRepositoryIDs = allowedRepositoryIDs
	if req.Kind() == "function_count_by_file" {
		rows, err := reader.CountStructuralInventoryByFile(ctx, queryReq)
		if err != nil {
			return structuralInventoryData{}, err
		}
		truncated := len(rows) > displayLimit
		if truncated {
			rows = rows[:displayLimit]
		}
		return structuralInventoryData{results: structuralInventoryFileCountResults(rows), truncated: truncated}, nil
	}
	rows, err := reader.InspectStructuralInventory(ctx, queryReq)
	if err != nil {
		return structuralInventoryData{}, err
	}
	truncated := len(rows) > displayLimit
	if truncated {
		rows = rows[:displayLimit]
	}
	return structuralInventoryData{results: structuralInventoryResults(rows, req.Kind()), truncated: truncated}, nil
}

func (r StructuralInventoryRequest) validate() error {
	if r.Limit < 0 {
		return fmt.Errorf("limit must be >= 1")
	}
	if r.Limit > structuralInventoryMaxLimit {
		return fmt.Errorf("limit must be <= 200")
	}
	if r.Offset < 0 {
		return fmt.Errorf("offset must be >= 0")
	}
	if r.Offset > structuralInventoryMaxOffset {
		return fmt.Errorf("offset must be <= 10000")
	}
	if _, ok := structuralInventoryKinds()[r.Kind()]; !ok {
		return fmt.Errorf("inventory_kind must be one of: %s", strings.Join(structuralInventoryKindNames(), ", "))
	}
	if r.Kind() == "class_with_method" && strings.TrimSpace(r.MethodName) == "" {
		return fmt.Errorf("method_name is required for class_with_method inventory")
	}
	if r.Kind() == "function_count_by_file" &&
		strings.TrimSpace(r.EntityKind) != "" &&
		taxonomy.ContentEntityTypeForResolve(strings.ToLower(strings.TrimSpace(r.EntityKind))) != "Function" {
		return fmt.Errorf("entity_kind must be function for function_count_by_file inventory")
	}
	if !r.hasScopeFilter() {
		return fmt.Errorf("one of repo_id, file_path, language, entity_kind, or symbol is required")
	}
	return nil
}

func (r StructuralInventoryRequest) NormalizedLimit() int {
	switch {
	case r.Limit <= 0:
		return StructuralInventoryDefaultLimit
	case r.Limit > structuralInventoryMaxLimit:
		return structuralInventoryMaxLimit
	default:
		return r.Limit
	}
}

// QueryLimit returns the bounded SQL LIMIT, including the extra row needed
// to report whether the display page is truncated. Direct content-store calls
// are capped at one row above the display maximum so caller input cannot drive
// an unbounded result or allocation. Relocated from
// content_reader_structural_inventory.go (#6060) so StructuralInventoryRequest
// and its methods stay in the owning package.
func (req StructuralInventoryRequest) QueryLimit() int {
	if req.Limit <= 0 {
		return StructuralInventoryDefaultLimit
	}
	if req.Limit > structuralInventoryMaxLimit+1 {
		return structuralInventoryMaxLimit + 1
	}
	return req.Limit
}

func (r StructuralInventoryRequest) Kind() string {
	kind := strings.ToLower(strings.TrimSpace(r.InventoryKind))
	if kind == "" {
		return "entity"
	}
	return kind
}

func (r StructuralInventoryRequest) EntityType() string {
	entityKind := strings.TrimSpace(r.EntityKind)
	switch r.Kind() {
	case "dataclass":
		return "Class"
	case "documented_function", "class_with_method", "function_count_by_file":
		return "Function"
	}
	if entityKind == "" {
		return ""
	}
	return taxonomy.ContentEntityTypeForResolve(strings.ToLower(entityKind))
}

func (r StructuralInventoryRequest) hasScopeFilter() bool {
	for _, value := range []string{r.RepoID, r.FilePath, r.Language, r.EntityKind, r.Symbol} {
		if strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

func structuralInventoryKinds() map[string]struct{} {
	return map[string]struct{}{
		"entity":                 {},
		"top_level":              {},
		"dataclass":              {},
		"documented":             {},
		"documented_function":    {},
		"decorated":              {},
		"class_with_method":      {},
		"super_call":             {},
		"function_count_by_file": {},
	}
}

func structuralInventoryKindNames() []string {
	return []string{"entity", "top_level", "dataclass", "documented", "documented_function", "decorated", "class_with_method", "super_call", "function_count_by_file"}
}

func structuralInventoryResults(entities []EntityContent, matchKind string) []map[string]any {
	results := make([]map[string]any, 0, len(entities))
	for index, entity := range entities {
		result := map[string]any{
			"entity_id":      entity.EntityID,
			"name":           entity.EntityName,
			"entity_name":    entity.EntityName,
			"entity_type":    entity.EntityType,
			"file_path":      entity.RelativePath,
			"relative_path":  entity.RelativePath,
			"repo_id":        entity.RepoID,
			"language":       entity.Language,
			"start_line":     entity.StartLine,
			"end_line":       entity.EndLine,
			"source_cache":   entity.SourceCache,
			"metadata":       entity.Metadata,
			"match_kind":     matchKind,
			"rank":           index + 1,
			"source_backend": "postgres_content_store",
			"source_handle":  structuralInventorySourceHandle(entity),
		}
		if className := structuralInventoryClassName(entity.Metadata); className != "" {
			result["class_name"] = className
		}
		if decorators := querycontract.StringSliceFromAny(entity.Metadata["decorators"]); len(decorators) > 0 {
			result["decorators"] = decorators
		}
		if docstring := querycontract.MetadataString(entity.Metadata, "docstring"); docstring != "" {
			result["docstring_present"] = true
		}
		entitysemantics.AttachSemanticSummary(result)
		results = append(results, result)
	}
	return results
}

func structuralInventoryFileCountResults(rows []StructuralInventoryFileCount) []map[string]any {
	results := make([]map[string]any, 0, len(rows))
	for index, row := range rows {
		result := map[string]any{
			"repo_id":        row.RepoID,
			"file_path":      row.RelativePath,
			"relative_path":  row.RelativePath,
			"language":       row.Language,
			"function_count": row.FunctionCount,
			"match_kind":     "function_count_by_file",
			"rank":           index + 1,
			"source_backend": "postgres_content_store",
			"source_handle":  row.SourceHandle,
		}
		results = append(results, result)
	}
	return results
}

func structuralInventoryClassName(metadata map[string]any) string {
	for _, key := range []string{"class_context", "context", "impl_context"} {
		if value := querycontract.MetadataString(metadata, key); value != "" {
			return value
		}
	}
	return ""
}

func structuralInventorySourceHandle(entity EntityContent) map[string]any {
	return map[string]any{
		"repo_id":        entity.RepoID,
		"file_path":      entity.RelativePath,
		"relative_path":  entity.RelativePath,
		"start_line":     entity.StartLine,
		"end_line":       entity.EndLine,
		"entity_id":      entity.EntityID,
		"entity_type":    entity.EntityType,
		"entity_name":    entity.EntityName,
		"content_tool":   "get_file_lines",
		"drilldown_tool": "get_entity_context",
	}
}

func nextStructuralInventoryOffset(offset, count int, truncated bool) any {
	if !truncated {
		return nil
	}
	return offset + count
}
