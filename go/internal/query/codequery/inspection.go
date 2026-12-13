// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/codequery/quality"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// This file holds the HTTP handler of the code-quality family.
// Inspection requests, the bounded scan, and result shaping live in the
// quality leaf; the handler stays here because Go requires methods to
// live in their type's package.

// codeQualityCapability aliases the quality leaf's capability so the
// contract tests keep naming the pre-move spelling.
const codeQualityCapability = quality.Capability

func (h *CodeHandler) handleCodeQualityInspection(w http.ResponseWriter, r *http.Request) {
	if querycontract.CapabilityUnsupported(h.profile(), codeQualityCapability) {
		WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"code quality inspection requires authoritative graph mode",
			ErrorCodeUnsupportedCapability,
			codeQualityCapability,
			h.profile(),
			querycontract.RequiredProfile(codeQualityCapability),
		)
		return
	}

	var req quality.Request
	if err := ReadJSON(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Refuse a negative offset before Normalize floors it, so the documented
	// minimum of 0 answers 400 instead of silently serving page one.
	if req.Offset < 0 {
		WriteError(w, http.StatusBadRequest, "offset must be >= 0")
		return
	}
	req.Normalize()
	if !quality.SupportedCheck(req.Check) {
		WriteError(w, http.StatusBadRequest, "unsupported code quality check")
		return
	}
	if req.Offset > quality.MaxOffset {
		WriteError(w, http.StatusBadRequest, "offset exceeds maximum")
		return
	}
	if !h.applyRepositorySelectorForCapability(w, r, &req.RepoID, codeQualityCapability) {
		return
	}

	ctx := querycontract.WithGraphQueryName(r.Context(), codeQualityCapability)
	rows, err := quality.Inspect(ctx, h.Neo4j, req, codeGrantAccessFilter(ctx))
	if err != nil {
		writeCodeReadFailure(w, r, err, codeQualityCapability, codeQualityFailedMessage)
		return
	}
	results, truncated := quality.TrimResults(quality.Rows(rows), req.Limit)
	pageMeta := pagination.OffsetLowerBound(len(results), req.Limit, req.Offset, truncated, "")
	var nextOffset any
	if truncated && len(results) > 0 && req.Offset+len(results) <= quality.MaxOffset {
		nextOffset = req.Offset + len(results)
	} else if req.Offset+len(results) > quality.MaxOffset {
		pageMeta.NextArgs = nil
	}
	WriteSuccess(w, r, http.StatusOK, map[string]any{
		"source":                 "graph",
		"source_backend":         "graph",
		"check":                  req.Check,
		"repo_id":                req.RepoID,
		"language":               req.Language,
		"count":                  len(results),
		"limit":                  req.Limit,
		"offset":                 req.Offset,
		"next_offset":            nextOffset,
		"pagination":             pageMeta,
		"truncated":              truncated,
		"result_key":             "entity_id",
		"thresholds":             quality.Thresholds(req),
		"results":                results,
		"recommended_next_calls": quality.NextCalls(results),
	}, BuildTruthEnvelope(h.profile(), codeQualityCapability, TruthBasisAuthoritativeGraph, "resolved from bounded graph code-quality metrics"))
}
