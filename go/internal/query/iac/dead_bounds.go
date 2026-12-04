// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/iacreachability"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// Bounds on one POST /api/v0/iac/dead request (#12048). Only a request above a
// bound changes behavior; a request at a bound is served exactly as before.
const (
	// deadIaCRequestMaxBytes caps the request body. A larger body fails the
	// JSON decode and answers the existing 400 invalid JSON response.
	deadIaCRequestMaxBytes = 1 << 20
	// deadIaCMaxRepoIDs caps the distinct repository selectors (repo_id plus
	// repo_ids, trimmed and deduplicated). It is checked before selector
	// resolution, so an over-wide scope costs no catalog or content read.
	deadIaCMaxRepoIDs = 10
	// deadIaCContentMaxBytes caps the IaC file content the content fallback
	// holds for one request. The fallback never truncates: a partial file set
	// would report used artifacts as dead, so an over-budget load fails whole.
	deadIaCContentMaxBytes = int64(128 << 20)
)

// Fixed 4xx bodies for a request above a dead-IaC bound. An over-budget
// content load answers 422, the status the other scope-too-broad query routes
// use: the request is well formed, but its scope is too wide to analyze.
const (
	deadIaCRepoScopeMessage     = "repo_ids exceeds maximum"
	deadIaCContentBudgetMessage = "dead-IaC content scope exceeds the 128 MiB analysis budget; narrow repo_ids or wait for reducer-materialized reachability rows"
)

// Span attributes on the dead-IaC handler span. The rejected-bound attribute
// takes one of the closed deadIaCBound* values.
const (
	deadIaCRejectedBoundAttr  = "eshu.query.dead_iac.rejected_bound"
	deadIaCRepoScopeCountAttr = "eshu.query.dead_iac.repo_scope_count"
	deadIaCContentBytesAttr   = "eshu.query.dead_iac.content_bytes"
	deadIaCBoundRequestBody   = "request_body"
	deadIaCBoundRepoScope     = "repo_scope"
	deadIaCBoundContentBudget = "content_budget"
)

// errDeadIaCContentBudgetExceeded reports a content fallback whose loaded IaC
// file content passed deadIaCContentMaxBytes.
var errDeadIaCContentBudgetExceeded = errors.New("dead-IaC content budget exceeded")

// markDeadIaCBodyRejection tags the handler span when a request decode failed
// because the body passed deadIaCRequestMaxBytes. Any other decode failure is
// an ordinary malformed body and leaves the span untouched.
func markDeadIaCBodyRejection(span trace.Span, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		span.SetAttributes(attribute.String(deadIaCRejectedBoundAttr, deadIaCBoundRequestBody))
	}
}

// writeDeadIaCRepoScopeRejection answers a repository scope wider than
// deadIaCMaxRepoIDs.
func writeDeadIaCRepoScopeRejection(w http.ResponseWriter, span trace.Span, count int) {
	span.SetAttributes(
		attribute.String(deadIaCRejectedBoundAttr, deadIaCBoundRepoScope),
		attribute.Int(deadIaCRepoScopeCountAttr, count),
	)
	querycontract.WriteError(w, http.StatusBadRequest, deadIaCRepoScopeMessage)
}

// writeDeadIaCContentBudgetRejection answers a content fallback that passed
// deadIaCContentMaxBytes. No findings are written.
func writeDeadIaCContentBudgetRejection(w http.ResponseWriter, span trace.Span, err error) {
	span.RecordError(err)
	span.SetAttributes(attribute.String(deadIaCRejectedBoundAttr, deadIaCBoundContentBudget))
	querycontract.WriteError(w, http.StatusUnprocessableEntity, deadIaCContentBudgetMessage)
}

// loadIaCDeadFiles reads the IaC-relevant files of every repository in scope
// for the content fallback and returns them with the total content bytes held.
// Once that total passes deadIaCContentMaxBytes it stops reading and returns
// errDeadIaCContentBudgetExceeded with no files, never a partial set.
func loadIaCDeadFiles(ctx context.Context, content querycontract.ContentStore, repoIDs []string) (map[string][]iacreachability.File, int64, error) {
	filesByRepo := make(map[string][]iacreachability.File, len(repoIDs))
	var contentBytes int64
	for _, repoID := range repoIDs {
		files, err := content.ListRepoFiles(ctx, repoID, deadFileLimit)
		if err != nil {
			return nil, contentBytes, fmt.Errorf("list IaC files for %q: %w", repoID, err)
		}
		for i, file := range files {
			if !iacreachability.RelevantFile(file.RelativePath) {
				continue
			}
			if strings.TrimSpace(file.Content) == "" {
				loaded, err := content.GetFileContent(ctx, repoID, file.RelativePath)
				if err != nil {
					return nil, contentBytes, fmt.Errorf("get IaC file %q from %q: %w", file.RelativePath, repoID, err)
				}
				if loaded != nil {
					files[i] = *loaded
				}
			}
			contentBytes += int64(len(files[i].Content))
			if contentBytes > deadIaCContentMaxBytes {
				return nil, contentBytes, fmt.Errorf("%w: more than %d bytes after %q in %q",
					errDeadIaCContentBudgetExceeded, deadIaCContentMaxBytes, file.RelativePath, repoID)
			}
		}
		filesByRepo[repoID] = queryFilesToIaCFiles(files)
	}
	return filesByRepo, contentBytes, nil
}

func queryFilesToIaCFiles(files []querycontract.FileContent) []iacreachability.File {
	result := make([]iacreachability.File, 0, len(files))
	for _, file := range files {
		if !iacreachability.RelevantFile(file.RelativePath) {
			continue
		}
		result = append(result, iacreachability.File{
			RepoID:       file.RepoID,
			RelativePath: file.RelativePath,
			Content:      file.Content,
		})
	}
	return result
}
