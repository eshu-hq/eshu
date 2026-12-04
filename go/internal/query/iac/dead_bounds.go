// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
	// deadIaCRequestMaxBytes caps the whole request body, trailing bytes after
	// the first JSON value included. A larger body answers the existing 400
	// invalid JSON response.
	deadIaCRequestMaxBytes = 1 << 20
	// deadIaCMaxRepoIDs caps the distinct repository selectors (repo_id plus
	// repo_ids, trimmed and deduplicated as strings). It counts selectors, not
	// resolved repositories: 11 different aliases of one repository are 11
	// selectors and answer 400. It is checked before selector resolution, so
	// an over-wide scope costs no catalog or content read.
	deadIaCMaxRepoIDs = 10
	// deadIaCContentMaxBytes caps the IaC file content bytes the content
	// fallback accumulates for one request. The budget is checked after each
	// file is loaded, so the peak held content is up to this budget plus one
	// file. It is per request with no cap on concurrent requests, and it does
	// not count iacreachability.Analyze's own allocations, so it bounds one
	// request's content load; it does not prevent an out-of-memory kill.
	// The content budget never truncates: a partial file set would report
	// used artifacts as dead, so an over-budget load fails whole. The
	// deadFileLimit per-repository file listing cap is separate and does
	// truncate (see deadFileLimit).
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

// readDeadIaCRequest reads the whole request body through
// http.MaxBytesReader before decoding, so trailing bytes after the first JSON
// value still count toward deadIaCRequestMaxBytes; json.Decoder alone stops
// after the first value and would serve such a body. A body within the bound
// is then decoded by querycontract.ReadJSON unchanged: trailing data after the
// first value and unknown fields are still ignored. A read failure, including
// an over-bound body, returns the same "invalid JSON: ..." error ReadJSON
// returns for a decode failure.
func readDeadIaCRequest(w http.ResponseWriter, r *http.Request, req *deadIaCRequest) error {
	if r.Body != nil {
		limited := http.MaxBytesReader(w, r.Body, deadIaCRequestMaxBytes)
		body, err := io.ReadAll(limited)
		_ = limited.Close()
		if err != nil {
			return fmt.Errorf("invalid JSON: %w", err)
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	return querycontract.ReadJSON(r, req)
}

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
// errDeadIaCContentBudgetExceeded with no files: the content budget never
// returns a partial set. Each repository's file list is still capped at
// deadFileLimit by ListRepoFiles, and files past that cap are dropped without
// an error.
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
