// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"crypto/sha1" // #nosec G505 -- non-cryptographic stable citation ID digest, not a security primitive
	"encoding/hex"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/evidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	evidenceCitationCapability      = "evidence_citation.packet"
	evidenceCitationDefaultLimit    = 10
	evidenceCitationMaxInputHandles = 500
	evidenceCitationMaxExcerptLines = 40
)

// Fixed bodies of the two failed content reads on POST
// /api/v0/evidence/citations (#7674). The content store error can quote SQL
// and hosts, so it goes on the request span, never into the body.
const (
	evidenceCitationFileReadFailedMessage   = "evidence citation file read failed"
	evidenceCitationEntityReadFailedMessage = "evidence citation entity read failed"
)

type evidenceCitationRequest struct {
	Subject  map[string]any                    `json:"subject,omitempty"`
	Question string                            `json:"question,omitempty"`
	Handles  []evidence.EvidenceCitationHandle `json:"handles"`
	Limit    int                               `json:"limit,omitempty"`
	Offset   int                               `json:"offset,omitempty"`
}

// EvidenceCitationFileLookup is one bounded file handle the citation
// packet hydrates in one content-store read.
type EvidenceCitationFileLookup struct {
	RepoID       string
	RelativePath string
}

// EvidenceCitationFileKey dedupes file lookups by repo and path. The fields
// stay exported so root's ContentReader batch implementation builds the same
// map keys the citation packet reads.
type EvidenceCitationFileKey struct {
	RepoID       string
	RelativePath string
}

// EvidenceCitationFileStore is the narrow batch port the citation packet
// asserts its content store through. Root's ContentReader satisfies it; any
// other store falls back to per-file reads. See the build-time assertion
// block in root's content_reader.go.
type EvidenceCitationFileStore interface {
	EvidenceCitationFiles(context.Context, []EvidenceCitationFileLookup) (map[EvidenceCitationFileKey]querycontract.FileContent, error)
}

func (h *Handler) buildEvidenceCitations(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryEvidenceCitationPacket,
		"POST /api/v0/evidence/citations",
		evidenceCitationCapability,
	)
	defer span.End()

	if h.Content == nil {
		querycontract.WriteError(w, http.StatusNotImplemented, "evidence citation packet requires the Postgres content store")
		return
	}

	var req evidenceCitationRequest
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	handles, limit, offset, truncated, err := normalizeEvidenceCitationRequest(req)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	files, err := h.evidenceCitationFileContents(r.Context(), handles)
	if err != nil {
		writeReadFailure(w, r, err, evidenceCitationCapability, evidenceCitationFileReadFailedMessage)
		return
	}
	entities, err := h.evidenceCitationEntityContents(r.Context(), handles)
	if err != nil {
		writeReadFailure(w, r, err, evidenceCitationCapability, evidenceCitationEntityReadFailedMessage)
		return
	}

	citations := make([]evidence.EvidenceCitation, 0, len(handles))
	missing := make([]evidence.EvidenceCitationHandle, 0)
	for _, handle := range handles {
		switch handle.Kind {
		case "file":
			file, ok := files[EvidenceCitationFileKey{RepoID: handle.RepoID, RelativePath: handle.RelativePath}]
			if !ok {
				missing = append(missing, handle)
				continue
			}
			citations = append(citations, citationFromFile(len(citations)+1, handle, file))
		case "entity":
			entity, ok := entities[handle.EntityID]
			if !ok || entity == nil {
				missing = append(missing, handle)
				continue
			}
			citations = append(citations, citationFromEntity(len(citations)+1, handle, *entity))
		}
	}

	pg := pagination.OffsetLowerBound(len(handles), limit, offset, truncated, "")
	response := evidence.EvidenceCitationResponse{
		Subject:        req.Subject,
		Question:       strings.TrimSpace(req.Question),
		Citations:      citations,
		MissingHandles: missing,
		Coverage: evidence.EvidenceCitationCoverage{
			QueryShape:       "bounded_evidence_citation_packet",
			InputHandleCount: len(req.Handles),
			ResolvedCount:    len(citations),
			MissingCount:     len(missing),
			Limit:            limit,
			Truncated:        truncated,
			SourceBackend:    "postgres_content_store",
		},
		Offset:               offset,
		NextOffset:           evidenceNextOffset(offset, len(handles), truncated),
		Pagination:           &pg,
		RecommendedNextCalls: evidenceCitationNextCalls(missing, truncated),
	}

	querycontract.WriteSuccess(w, r, http.StatusOK, response, querycontract.BuildTruthEnvelope(
		h.profile(),
		evidenceCitationCapability,
		querycontract.TruthBasisContentIndex,
		"resolved from bounded Postgres content handles without graph traversal",
	))
}

func normalizeEvidenceCitationRequest(
	req evidenceCitationRequest,
) ([]evidence.EvidenceCitationHandle, int, int, bool, error) {
	if req.Offset < 0 {
		return nil, 0, 0, false, fmt.Errorf("offset must be >= 0")
	}
	limit := req.Limit
	if limit <= 0 {
		limit = evidenceCitationDefaultLimit
	}
	if limit > evidence.EvidenceCitationMaxLimit {
		limit = evidence.EvidenceCitationMaxLimit
	}
	if len(req.Handles) > evidenceCitationMaxInputHandles {
		return nil, limit, req.Offset, false, fmt.Errorf("handles exceeds maximum of %d", evidenceCitationMaxInputHandles)
	}

	probeCap := req.Offset + limit + 1
	handles := make([]evidence.EvidenceCitationHandle, 0, min(len(req.Handles), probeCap))
	seen := make(map[evidence.EvidenceCitationHandleKey]struct{}, min(len(req.Handles), probeCap))
	for _, handle := range req.Handles {
		normalized, ok := normalizeEvidenceCitationHandle(handle)
		if !ok {
			return nil, limit, req.Offset, false, fmt.Errorf("each handle must include either repo_id plus relative_path or entity_id")
		}
		key := normalized.EvidenceCitationHandleKey()
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		handles = append(handles, normalized)
		if len(handles) >= probeCap {
			return handles[req.Offset : req.Offset+limit], limit, req.Offset, true, nil
		}
	}
	if len(handles) == 0 {
		return nil, limit, req.Offset, false, fmt.Errorf("at least one evidence handle is required")
	}
	start := min(req.Offset, len(handles))
	end := min(start+limit, len(handles))
	return handles[start:end], limit, req.Offset, end < len(handles), nil
}

func normalizeEvidenceCitationHandle(handle evidence.EvidenceCitationHandle) (evidence.EvidenceCitationHandle, bool) {
	handle.Kind = strings.ToLower(strings.TrimSpace(handle.Kind))
	handle.RepoID = strings.TrimSpace(handle.RepoID)
	handle.RelativePath = strings.TrimSpace(filepath.ToSlash(handle.RelativePath))
	handle.EntityID = strings.TrimSpace(handle.EntityID)
	handle.EvidenceFamily = strings.ToLower(strings.TrimSpace(handle.EvidenceFamily))
	handle.Reason = strings.TrimSpace(handle.Reason)
	if handle.Kind == "" {
		if handle.EntityID != "" {
			handle.Kind = "entity"
		} else if handle.RepoID != "" && handle.RelativePath != "" {
			handle.Kind = "file"
		}
	}
	switch handle.Kind {
	case "file":
		return handle, handle.RepoID != "" && handle.RelativePath != ""
	case "entity":
		return handle, handle.EntityID != ""
	default:
		return evidence.EvidenceCitationHandle{}, false
	}
}

func (h *Handler) evidenceCitationFileContents(
	ctx context.Context,
	handles []evidence.EvidenceCitationHandle,
) (map[EvidenceCitationFileKey]querycontract.FileContent, error) {
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() {
		return map[EvidenceCitationFileKey]querycontract.FileContent{}, nil
	}
	lookups := make([]EvidenceCitationFileLookup, 0)
	seen := make(map[EvidenceCitationFileKey]struct{}, len(handles))
	for _, handle := range handles {
		if handle.Kind != "file" {
			continue
		}
		if !access.AllowsRepositoryID(handle.RepoID) {
			continue
		}
		key := EvidenceCitationFileKey{RepoID: handle.RepoID, RelativePath: handle.RelativePath}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		lookups = append(lookups, EvidenceCitationFileLookup{RepoID: handle.RepoID, RelativePath: handle.RelativePath})
	}
	if len(lookups) == 0 {
		return map[EvidenceCitationFileKey]querycontract.FileContent{}, nil
	}
	if store, ok := h.Content.(EvidenceCitationFileStore); ok {
		return store.EvidenceCitationFiles(ctx, lookups)
	}

	results := make(map[EvidenceCitationFileKey]querycontract.FileContent, len(lookups))
	for _, lookup := range lookups {
		file, err := h.Content.GetFileContent(ctx, lookup.RepoID, lookup.RelativePath)
		if err != nil {
			return nil, err
		}
		if file == nil {
			continue
		}
		results[EvidenceCitationFileKey(lookup)] = *file
	}
	return results, nil
}

func (h *Handler) evidenceCitationEntityContents(
	ctx context.Context,
	handles []evidence.EvidenceCitationHandle,
) (map[string]*querycontract.EntityContent, error) {
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() {
		return map[string]*querycontract.EntityContent{}, nil
	}
	entityIDs := make([]string, 0)
	seen := make(map[string]struct{}, len(handles))
	for _, handle := range handles {
		if handle.Kind != "entity" {
			continue
		}
		if _, exists := seen[handle.EntityID]; exists {
			continue
		}
		seen[handle.EntityID] = struct{}{}
		entityIDs = append(entityIDs, handle.EntityID)
	}
	if len(entityIDs) == 0 {
		return map[string]*querycontract.EntityContent{}, nil
	}
	return getEntityContentsForRepositoryAccess(ctx, h.Content, entityIDs, access)
}

func filterEvidenceCitationEntitiesForAccess(
	entities map[string]*querycontract.EntityContent,
	access querycontract.RepositoryAccessFilter,
) map[string]*querycontract.EntityContent {
	if !access.Scoped() {
		return entities
	}
	filtered := make(map[string]*querycontract.EntityContent, len(entities))
	for entityID, entity := range entities {
		if entity == nil || !access.AllowsRepositoryID(entity.RepoID) {
			continue
		}
		filtered[entityID] = entity
	}
	return filtered
}

func citationFromFile(rank int, handle evidence.EvidenceCitationHandle, file querycontract.FileContent) evidence.EvidenceCitation {
	excerpt, startLine, endLine := boundedLineExcerpt(file.Content, handle.StartLine, handle.EndLine)
	byteOffset, byteLength := excerptByteWindow(file.Content, startLine, excerpt)
	return evidence.EvidenceCitation{
		CitationID:     evidenceCitationID("file", file.RepoID, file.RelativePath, startLine, endLine),
		Rank:           rank,
		Kind:           "file",
		EvidenceFamily: evidenceFamily(handle.EvidenceFamily, file.RelativePath, file.ArtifactType, "file"),
		Reason:         handle.Reason,
		Confidence:     normalizeCitationConfidence(handle.Confidence),
		RepoID:         file.RepoID,
		RelativePath:   file.RelativePath,
		StartLine:      startLine,
		EndLine:        endLine,
		ByteOffset:     byteOffset,
		ByteLength:     byteLength,
		Language:       file.Language,
		ArtifactType:   file.ArtifactType,
		ContentHash:    file.ContentHash,
		CommitSHA:      file.CommitSHA,
		Provenance:     citationProvenance(handle.Reason),
		Excerpt:        excerpt,
	}
}

func citationFromEntity(rank int, handle evidence.EvidenceCitationHandle, entity querycontract.EntityContent) evidence.EvidenceCitation {
	excerpt, offsetStart, offsetEnd := boundedLineExcerpt(entity.SourceCache, 1, 0)
	byteOffset, byteLength := excerptByteWindow(entity.SourceCache, offsetStart, excerpt)
	startLine := entity.StartLine
	endLine := entity.EndLine
	if excerpt != "" && startLine > 0 {
		endLine = startLine + offsetEnd - offsetStart
	}
	return evidence.EvidenceCitation{
		CitationID:     evidenceCitationID("entity", entity.EntityID, entity.RepoID, entity.RelativePath),
		Rank:           rank,
		Kind:           "entity",
		EvidenceFamily: evidenceFamily(handle.EvidenceFamily, entity.RelativePath, "", "entity"),
		Reason:         handle.Reason,
		Confidence:     normalizeCitationConfidence(handle.Confidence),
		RepoID:         entity.RepoID,
		RelativePath:   entity.RelativePath,
		EntityID:       entity.EntityID,
		EntityType:     entity.EntityType,
		EntityName:     entity.EntityName,
		StartLine:      startLine,
		EndLine:        endLine,
		ByteOffset:     byteOffset,
		ByteLength:     byteLength,
		Language:       entity.Language,
		Provenance:     citationProvenance(handle.Reason),
		Excerpt:        excerpt,
	}
}

func boundedLineExcerpt(content string, startLine, endLine int) (string, int, int) {
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return "", 0, 0
	}
	if startLine < 1 {
		startLine = 1
	}
	if startLine > len(lines) {
		return "", 0, 0
	}
	if endLine < startLine || endLine > len(lines) {
		endLine = len(lines)
	}
	if endLine-startLine+1 > evidenceCitationMaxExcerptLines {
		endLine = startLine + evidenceCitationMaxExcerptLines - 1
	}
	return strings.Join(lines[startLine-1:endLine], "\n"), startLine, endLine
}

func evidenceFamily(explicit, relativePath, artifactType, kind string) string {
	if explicit != "" {
		return explicit
	}
	path := strings.ToLower(relativePath)
	artifact := strings.ToLower(artifactType)
	switch {
	case strings.Contains(artifact, "doc") || strings.HasSuffix(path, ".md") || strings.Contains(path, "readme"):
		return "documentation"
	case strings.Contains(artifact, "manifest") || strings.HasSuffix(path, ".yaml") ||
		strings.HasSuffix(path, ".yml") || strings.HasSuffix(path, ".tf") ||
		strings.Contains(path, "chart") || strings.Contains(path, "kustomization"):
		return "deployment"
	case kind == "entity":
		return "source"
	default:
		return "source"
	}
}

func evidenceCitationID(parts ...any) string {
	hash := sha1.New() // #nosec G401 -- non-cryptographic stable citation ID digest, not a security primitive
	for _, part := range parts {
		_, _ = fmt.Fprintf(hash, "%v\x00", part)
	}
	return "citation:" + hex.EncodeToString(hash.Sum(nil))[:16]
}

func evidenceCitationNextCalls(missing []evidence.EvidenceCitationHandle, truncated bool) []map[string]any {
	calls := make([]map[string]any, 0, 2)
	if truncated {
		calls = append(calls, map[string]any{
			"tool":   "build_evidence_citation_packet",
			"reason": "increase limit or send the next handle batch to continue citation hydration",
		})
	}
	if len(missing) > 0 {
		calls = append(calls, map[string]any{
			"tool":   "search_file_content",
			"reason": "refresh or rediscover missing file/entity handles before citation hydration",
		})
	}
	return calls
}
