// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/answer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	CodeTopicCapability   = "code_search.topic_investigation"
	codeTopicDefaultLimit = 25
	codeTopicMaxLimit     = 200
	codeTopicMaxOffset    = 10000
	codeTopicMaxTerms     = 16
)

var (
	ErrCodeTopicBackendUnavailable = errors.New("code topic investigation backend is unavailable")
	// ErrCodeTopicDeadlineTruncated marks a bounded deadline partial (#7008):
	// the read exceeded its context deadline after gathering scored rows, so
	// the caller answers those rows with deadline_truncated set instead of
	// failing the call. It never marks cancellations or backend faults, which
	// stay fail-closed. Match with errors.Is; the wrapped chain carries the
	// underlying context error.
	ErrCodeTopicDeadlineTruncated = errors.New("code topic investigation exceeded its deadline with a bounded partial")
)

type CodeTopicInvestigationRequest struct {
	Topic    string   `json:"topic"`
	Query    string   `json:"query"`
	Intent   string   `json:"intent"`
	RepoID   string   `json:"repo_id"`
	Language string   `json:"language"`
	Terms    []string `json:"terms"`
	Limit    int      `json:"limit"`
	Offset   int      `json:"offset"`
	// AllowedRepositoryIDs, when set, restricts a corpus-wide (RepoID == "")
	// topic search to the caller's granted repositories at the SQL WHERE, before
	// the LIMIT/OFFSET page boundary (#5167 W3 P1 filter-before-limit). It is
	// never populated from the request body: callers that fan a scoped token's
	// grant into the content query set it internally. Empty leaves the search
	// unrestricted (the code/topics/investigate route's own behavior is
	// unchanged).
	AllowedRepositoryIDs []string `json:"-"`
}

type CodeTopicEvidenceRow struct {
	SourceKind   string
	RepoID       string
	RelativePath string
	EntityID     string
	EntityName   string
	EntityType   string
	Language     string
	StartLine    int
	EndLine      int
	MatchedTerms []string
	Score        int
	// PoolTruncated reports whether the bounded per-term candidate pool
	// (#7008: CROSS JOIN LATERAL ... LIMIT in ContentReader.InvestigateCodeTopic)
	// reached its cap for at least one search term, so this repo/corpus may
	// have additional, lower-ranked matches that never entered scoring. The
	// SQL layer computes one value per query and repeats it on every row; a
	// backend that cannot detect this (search fakes, other stores) leaves it
	// false, which is correct for an unbounded read.
	PoolTruncated bool
}

type CodeTopicContentInvestigator interface {
	InvestigateCodeTopic(context.Context, CodeTopicInvestigationRequest) ([]CodeTopicEvidenceRow, error)
}

func (h *CodeHandler) handleTopicInvestigation(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(r, telemetry.SpanQueryCodeTopicInvestigation, "POST /api/v0/code/topics/investigate", CodeTopicCapability)
	defer span.End()

	var req CodeTopicInvestigationRequest
	if err := querycontract.ReadJSONPositiveLimit(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if querycontract.CapabilityUnsupported(h.profile(), CodeTopicCapability) {
		WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"code topic investigation requires a supported query profile",
			ErrorCodeUnsupportedCapability,
			CodeTopicCapability,
			h.profile(),
			querycontract.RequiredProfile(CodeTopicCapability),
		)
		return
	}
	req.Topic = strings.TrimSpace(req.topic())
	if req.Topic == "" {
		WriteError(w, http.StatusBadRequest, "topic is required")
		return
	}
	if req.Limit < 0 {
		WriteError(w, http.StatusBadRequest, "limit must be >= 1")
		return
	}
	if req.Offset < 0 {
		WriteError(w, http.StatusBadRequest, "offset must be >= 0")
		return
	}
	if req.Offset > codeTopicMaxOffset {
		WriteError(w, http.StatusBadRequest, "offset must be <= 10000")
		return
	}
	if !h.applyRepositorySelectorForCapability(w, r, &req.RepoID, CodeTopicCapability) {
		return
	}

	req.Limit = req.normalizedLimit()
	req.Terms = CodeTopicSearchTerms(req.Topic, req.Intent, req.Terms)
	results, err := h.codeTopicRows(r.Context(), req)
	// #7008: a deadline carries its bounded partial rows alongside the marker
	// error, so the handler answers what was gathered with deadline_truncated
	// set instead of failing the call. Every other error keeps the existing
	// fail-closed verdicts below.
	deadlineTruncated := false
	if err != nil {
		if errors.Is(err, ErrCodeTopicDeadlineTruncated) {
			deadlineTruncated = true
		} else {
			if writeCodeUnavailable(w, r, err, ErrCodeTopicBackendUnavailable, CodeTopicCapability) ||
				writeCodeUnavailable(w, r, err, ErrContentSubstringIndexesNotReady, CodeTopicCapability) {
				return
			}
			writeCodeReadFailure(w, r, err, CodeTopicCapability, codeTopicFailedMessage)
			return
		}
	}

	truncated := len(results) > req.Limit
	if truncated {
		results = results[:req.Limit]
	}
	data := CodeTopicResponse(req, results, truncated, deadlineTruncated)
	truth := BuildTruthEnvelope(h.profile(), CodeTopicCapability, TruthBasisContentIndex, "resolved from bounded content-index topic investigation")
	WriteSuccess(
		w,
		r,
		http.StatusOK,
		codeTopicAnswerData(req, data, truth),
		truth,
	)
}

func (h *CodeHandler) codeTopicRows(ctx context.Context, req CodeTopicInvestigationRequest) ([]CodeTopicEvidenceRow, error) {
	if h == nil || h.Content == nil {
		return nil, ErrCodeTopicBackendUnavailable
	}
	investigator, ok := h.Content.(CodeTopicContentInvestigator)
	if !ok {
		return nil, ErrCodeTopicBackendUnavailable
	}
	// #5167 code family: bind the caller's repository grant into the topic SQL.
	// The predicate already existed (codeTopicFilters' repo_id = ANY branch);
	// only POST /api/v0/impact/change-surface ever populated it, so a scoped
	// caller who omitted repo_id searched the whole content-entity corpus.
	allowedRepositoryIDs, blocked := codeContentGrantScope(ctx, req.RepoID)
	if blocked {
		return nil, nil
	}
	probeReq := req
	probeReq.Limit = req.Limit + 1
	probeReq.AllowedRepositoryIDs = allowedRepositoryIDs
	rows, err := investigator.InvestigateCodeTopic(ctx, probeReq)
	if err != nil {
		// #7008: a deadline carries its bounded partial rows alongside the
		// marker error, so the handler can answer what was gathered. Every
		// other failure drops the rows: a truncated result is never read as
		// complete.
		if !errors.Is(err, ErrCodeTopicDeadlineTruncated) {
			rows = nil
		}
		return rows, fmt.Errorf("investigate code topic: %w", err)
	}
	return rows, nil
}

func (r CodeTopicInvestigationRequest) topic() string {
	if topic := strings.TrimSpace(r.Topic); topic != "" {
		return topic
	}
	return strings.TrimSpace(r.Query)
}

func (r CodeTopicInvestigationRequest) normalizedLimit() int {
	switch {
	case r.Limit <= 0:
		return codeTopicDefaultLimit
	case r.Limit > codeTopicMaxLimit:
		return codeTopicMaxLimit
	default:
		return r.Limit
	}
}

// CodeTopicResponse renders the ranked topic evidence page. deadlineTruncated
// (#7008) marks a bounded deadline partial: the read exceeded its context
// deadline after gathering scored rows, so lower-ranked matches may be
// missing. It is distinct from candidate_pool_truncated, which reports a
// capped per-term candidate pool on a read that ran to completion.
func CodeTopicResponse(req CodeTopicInvestigationRequest, rows []CodeTopicEvidenceRow, truncated, deadlineTruncated bool) map[string]any {
	groups := make([]map[string]any, 0, len(rows))
	matchedFiles := make([]map[string]any, 0, len(rows))
	matchedSymbols := make([]map[string]any, 0, len(rows))
	callGraphHandles := make([]map[string]any, 0, len(rows))
	poolTruncated := codeTopicPoolTruncated(rows)
	for index, row := range rows {
		group := CodeTopicEvidenceGroup(row, index+1)
		groups = append(groups, group)
		matchedFiles = AppendMatchedFile(matchedFiles, row)
		if row.EntityID != "" {
			symbol := CodeTopicSymbol(row, index+1)
			matchedSymbols = append(matchedSymbols, symbol)
			callGraphHandles = append(callGraphHandles, codeTopicCallGraphHandle(row))
		}
	}
	pageMeta := pagination.OffsetLowerBound(len(rows), req.Limit, req.Offset, truncated, "")
	var nextOffset any
	if truncated && len(rows) > 0 && req.Offset+len(rows) <= codeTopicMaxOffset {
		nextOffset = req.Offset + len(rows)
	} else if req.Offset+len(rows) > codeTopicMaxOffset {
		pageMeta.NextArgs = nil
	}
	data := map[string]any{
		"topic":                    req.Topic,
		"intent":                   strings.TrimSpace(req.Intent),
		"scope":                    codeTopicScope(req),
		"searched_terms":           req.Terms,
		"matched_files":            matchedFiles,
		"matched_symbols":          matchedSymbols,
		"evidence_groups":          groups,
		"call_graph_handles":       callGraphHandles,
		"recommended_next_calls":   codeTopicRecommendedNextCalls(req, rows),
		"count":                    len(rows),
		"limit":                    req.Limit,
		"offset":                   req.Offset,
		"next_offset":              nextOffset,
		"pagination":               pageMeta,
		"truncated":                truncated,
		"candidate_pool_truncated": poolTruncated,
		"deadline_truncated":       deadlineTruncated,
		"source_backend":           "postgres_content_store",
		"coverage": map[string]any{
			"query_shape":              "content_topic_investigation",
			"searched_terms":           req.Terms,
			"searched_term_count":      len(req.Terms),
			"returned_count":           len(rows),
			"limit":                    req.Limit,
			"offset":                   req.Offset,
			"truncated":                truncated,
			"candidate_pool_truncated": poolTruncated,
			"deadline_truncated":       deadlineTruncated,
			"empty":                    len(rows) == 0,
		},
	}
	return answer.AttachAnswerMetadata(data)
}

// codeTopicPoolTruncated reports whether the bounded per-term candidate pool
// (#7008) was exhausted for at least one search term. ContentReader repeats
// the same computed value on every row, so the first row is authoritative;
// an empty result set (no backend signal at all) is correctly false.
func codeTopicPoolTruncated(rows []CodeTopicEvidenceRow) bool {
	for _, row := range rows {
		if row.PoolTruncated {
			return true
		}
	}
	return false
}

func CodeTopicEvidenceGroup(row CodeTopicEvidenceRow, rank int) map[string]any {
	group := map[string]any{
		"rank":                   rank,
		"source_kind":            row.SourceKind,
		"repo_id":                row.RepoID,
		"relative_path":          row.RelativePath,
		"language":               row.Language,
		"matched_terms":          row.MatchedTerms,
		"score":                  row.Score,
		"source_handle":          codeTopicSourceHandle(row),
		"recommended_next_calls": codeTopicRowNextCalls(row),
	}
	if row.EntityID != "" {
		group["entity_id"] = row.EntityID
		group["entity_name"] = row.EntityName
		group["entity_type"] = row.EntityType
		group["start_line"] = row.StartLine
		group["end_line"] = row.EndLine
	}
	return group
}

func AppendMatchedFile(files []map[string]any, row CodeTopicEvidenceRow) []map[string]any {
	for _, file := range files {
		if file["repo_id"] == row.RepoID && file["relative_path"] == row.RelativePath {
			return files
		}
	}
	return append(files, map[string]any{
		"repo_id":       row.RepoID,
		"relative_path": row.RelativePath,
		"language":      row.Language,
		"source_handle": codeTopicSourceHandle(row),
	})
}

func CodeTopicSymbol(row CodeTopicEvidenceRow, rank int) map[string]any {
	return map[string]any{
		"rank":          rank,
		"entity_id":     row.EntityID,
		"entity_name":   row.EntityName,
		"entity_type":   row.EntityType,
		"repo_id":       row.RepoID,
		"relative_path": row.RelativePath,
		"language":      row.Language,
		"start_line":    row.StartLine,
		"end_line":      row.EndLine,
		"source_handle": codeTopicSourceHandle(row),
	}
}

func codeTopicSourceHandle(row CodeTopicEvidenceRow) map[string]any {
	return map[string]any{
		"repo_id":       row.RepoID,
		"relative_path": row.RelativePath,
		"start_line":    row.StartLine,
		"end_line":      row.EndLine,
	}
}

func codeTopicCallGraphHandle(row CodeTopicEvidenceRow) map[string]any {
	return map[string]any{
		"tool": "get_code_relationship_story",
		"args": map[string]any{
			"entity_id": row.EntityID,
			"repo_id":   row.RepoID,
			"direction": "both",
			"limit":     25,
		},
	}
}

func codeTopicRowNextCalls(row CodeTopicEvidenceRow) []map[string]any {
	calls := []map[string]any{
		{
			"tool": "get_file_lines",
			"args": map[string]any{
				"repo_id":       row.RepoID,
				"relative_path": row.RelativePath,
				"start_line":    max(1, row.StartLine-5),
				"end_line":      max(row.EndLine+5, row.StartLine+20),
			},
		},
	}
	if row.EntityID != "" {
		calls = append(calls, codeTopicCallGraphHandle(row))
	}
	return calls
}

func codeTopicRecommendedNextCalls(req CodeTopicInvestigationRequest, rows []CodeTopicEvidenceRow) []map[string]any {
	if len(rows) == 0 {
		return []map[string]any{
			{
				"tool": "find_symbol",
				"args": map[string]any{
					"symbol":     firstCodeTopicTerm(req.Terms),
					"repo_id":    req.RepoID,
					"match_mode": "fuzzy",
					"limit":      25,
				},
			},
			{
				"tool": "search_file_content",
				"args": map[string]any{
					"query":   firstCodeTopicTerm(req.Terms),
					"repo_id": req.RepoID,
					"limit":   25,
				},
			},
		}
	}
	return codeTopicRowNextCalls(rows[0])
}

func codeTopicScope(req CodeTopicInvestigationRequest) map[string]any {
	return map[string]any{
		"repo_id":  req.RepoID,
		"language": strings.TrimSpace(req.Language),
		"limit":    req.Limit,
		"offset":   req.Offset,
	}
}

func firstCodeTopicTerm(terms []string) string {
	if len(terms) == 0 {
		return ""
	}
	return terms[0]
}

// codeTopicAnswerData attaches the answer_packet companion onto a code-topic
// investigation response. Moved from answer_packet_routes.go for #6060: it
// takes CodeTopicInvestigationRequest, a code-family type, so hoisting it to
// querycontract/answer (as its WithAnswerPacketCompanion,
// CodeTopicAnswerSummary, CodeTopicAnswerLimitations and
// CodeTopicEvidenceHandles callees were) would make that package import the
// code family -- the cycle in reverse. It
// moves here instead, once those callees are in place.
func codeTopicAnswerData(req CodeTopicInvestigationRequest, data map[string]any, truth *TruthEnvelope) map[string]any {
	// #7008: a deadline cut truncates the evidence set even when the gathered
	// rows fit the page, so the packet marks partial through its truncation
	// signal. data["truncated"] keeps its precise page-trim meaning for the
	// response contract; the packet's truncated abstracts "evidence cut
	// short", which a deadline partial satisfies.
	return answer.WithAnswerPacketCompanion(data, truth, answer.AnswerPacketCompanionInput{
		PromptFamily: "code.topic",
		Question:     req.Topic,
		PrimaryTool:  "investigate_code_topic",
		PrimaryRoute: "/api/v0/code/topics/investigate",
		Summary:      answer.CodeTopicAnswerSummary(data),
		ResultRef:    "eshu://api-result/code/topics/investigate",
		Limitations:  answer.CodeTopicAnswerLimitations(data),
		// A bounded per-term pool stop (#7008) truncates the answer even
		// when the returned page fits, so the packet marks partial from
		// the coverage pool marker as well as the page-trim flag.
		// A deadline cut (#7008) truncates the evidence set even when the
		// gathered rows fit the page, so the packet marks partial from
		// the deadline marker too. data["truncated"] keeps its precise
		// page-trim meaning for the response contract; the packet's
		// truncated abstracts "evidence cut short".
		Truncated: BoolVal(data, "truncated") ||
			BoolVal(data, "deadline_truncated") ||
			querycontract.BoolVal(querycontract.MapValue(data, "coverage"), "candidate_pool_truncated"),
		NoEvidence:           IntVal(data, "count") == 0,
		EvidenceHandles:      answer.CodeTopicEvidenceHandles(data),
		RecommendedNextCalls: querycontract.MapSliceValue(data, "recommended_next_calls"),
	})
}
