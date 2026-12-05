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
	// fallback accumulates for one request. The budget is checked
	// incrementally across files as each GetFileContents batch lands, so the
	// peak held content is up to this budget plus one batch. It is per request
	// with no cap on concurrent requests, and it does not count
	// iacreachability.AnalyzeContext's own allocations, so it bounds one
	// request's content load; it does not prevent an out-of-memory kill.
	// The content budget never truncates: a partial file set would report
	// used artifacts as dead, so an over-budget load fails whole. The
	// deadFileLimit per-repository file listing bound likewise fails closed
	// rather than truncating (see deadFileLimit).
	deadIaCContentMaxBytes = int64(128 << 20)
	// deadIaCContentBatchSize bounds the number of file paths requested in a
	// single ContentStore.GetFileContents call during the content fallback
	// (#12053, #12145). At max scope (10 repos x 10,000 files), 250 paths per
	// batch takes 10 ListRepoFiles + 400 GetFileContents = 410 store
	// statements (<= 600) while staying below the 500- and 4,950-path
	// GetFilesStatement row-parity sizes proven in
	// content_reader_wide_window_live_test.go.
	deadIaCContentBatchSize = 250
)

// Fixed 4xx bodies for a request above a dead-IaC bound. An over-budget
// content load answers 422, the status the other scope-too-broad query routes
// use: the request is well formed, but its scope is too wide to analyze.
const (
	deadIaCRepoScopeMessage     = "repo_ids exceeds maximum"
	deadIaCContentBudgetMessage = "dead-IaC content scope exceeds the 128 MiB analysis budget; narrow repo_ids or wait for reducer-materialized reachability rows"
	deadIaCFileLimitMessage     = "dead-IaC content scope exceeds the 10,000 files per repository limit; narrow repo_ids or wait for reducer-materialized reachability rows"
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
	deadIaCBoundFileLimit     = "file_limit"
)

// errDeadIaCContentBudgetExceeded reports a content fallback whose loaded IaC
// file content passed deadIaCContentMaxBytes.
var errDeadIaCContentBudgetExceeded = errors.New("dead-IaC content budget exceeded")

// errDeadIaCFileLimitExceeded reports a repository in the content fallback
// that has more than deadFileLimit indexed files.
var errDeadIaCFileLimitExceeded = errors.New("dead-IaC file limit exceeded")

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

// writeDeadIaCFileLimitRejection answers a content fallback whose scope
// includes a repository with more than deadFileLimit indexed files. No
// findings are written.
func writeDeadIaCFileLimitRejection(w http.ResponseWriter, span trace.Span, err error) {
	span.RecordError(err)
	span.SetAttributes(attribute.String(deadIaCRejectedBoundAttr, deadIaCBoundFileLimit))
	querycontract.WriteError(w, http.StatusUnprocessableEntity, deadIaCFileLimitMessage)
}

// loadIaCDeadFiles reads the IaC-relevant files of every repository in scope
// for the content fallback using bounded GetFileContents batches and returns
// them in deterministic ListRepoFiles order with the total content bytes held.
// It lists every repository first with limit deadFileLimit+1 so any repository
// exceeding deadFileLimit fails closed with errDeadIaCFileLimitExceeded before
// any file content is fetched: neither the file limit nor the content budget
// ever returns a partial file set. Once loaded content bytes pass
// deadIaCContentMaxBytes it stops reading without issuing further batches and
// returns errDeadIaCContentBudgetExceeded with no files.
func loadIaCDeadFiles(ctx context.Context, content querycontract.ContentStore, repoIDs []string) (map[string][]iacreachability.File, int64, error) {
	relevantByRepo := make([][]querycontract.FileContent, len(repoIDs))
	for i, repoID := range repoIDs {
		if err := ctx.Err(); err != nil {
			return nil, 0, fmt.Errorf("list IaC files for %q: %w", repoID, err)
		}
		files, err := content.ListRepoFiles(ctx, repoID, deadFileLimit+1)
		if err != nil {
			return nil, 0, fmt.Errorf("list IaC files for %q: %w", repoID, err)
		}
		if len(files) > deadFileLimit {
			return nil, 0, fmt.Errorf("%w: more than %d files in %q", errDeadIaCFileLimitExceeded, deadFileLimit, repoID)
		}
		relevant := make([]querycontract.FileContent, 0, len(files))
		for _, file := range files {
			if iacreachability.RelevantFile(file.RelativePath) {
				relevant = append(relevant, file)
			}
		}
		relevantByRepo[i] = relevant
	}

	filesByRepo := make(map[string][]iacreachability.File, len(repoIDs))
	var contentBytes int64
	for i, repoID := range repoIDs {
		repoFiles, nextBytes, err := loadRepoIaCDeadFiles(ctx, content, repoID, relevantByRepo[i], contentBytes)
		relevantByRepo[i] = nil
		contentBytes = nextBytes
		if err != nil {
			return nil, contentBytes, err
		}
		filesByRepo[repoID] = repoFiles
	}
	return filesByRepo, contentBytes, nil
}

func loadRepoIaCDeadFiles(
	ctx context.Context,
	content querycontract.ContentStore,
	repoID string,
	relevant []querycontract.FileContent,
	contentBytes int64,
) ([]iacreachability.File, int64, error) {
	repoFiles := make([]iacreachability.File, 0, len(relevant))
	batchPaths := make([]string, 0, min(len(relevant), deadIaCContentBatchSize))
	for i := 0; i < len(relevant); {
		if strings.TrimSpace(relevant[i].Content) != "" {
			file := relevant[i]
			contentBytes += int64(len(file.Content))
			if contentBytes > deadIaCContentMaxBytes {
				return nil, contentBytes, fmt.Errorf("%w: more than %d bytes after %q in %q",
					errDeadIaCContentBudgetExceeded, deadIaCContentMaxBytes, file.RelativePath, repoID)
			}
			repoFiles = append(repoFiles, iacreachability.File{
				RepoID:       file.RepoID,
				RelativePath: file.RelativePath,
				Content:      file.Content,
			})
			i++
			continue
		}

		if err := ctx.Err(); err != nil {
			return nil, contentBytes, fmt.Errorf("get IaC files from %q: %w", repoID, err)
		}
		batchPaths = batchPaths[:0]
		end := i
		for end < len(relevant) && len(batchPaths) < deadIaCContentBatchSize {
			if strings.TrimSpace(relevant[end].Content) == "" {
				batchPaths = append(batchPaths, relevant[end].RelativePath)
			}
			end++
		}
		loaded, err := content.GetFileContents(ctx, repoID, batchPaths)
		if err != nil {
			return nil, contentBytes, fmt.Errorf("get IaC files from %q: %w", repoID, err)
		}
		byPath := make(map[string]querycontract.FileContent, len(loaded))
		for _, row := range loaded {
			byPath[row.RelativePath] = row
		}
		for j := i; j < end; j++ {
			file := relevant[j]
			if strings.TrimSpace(file.Content) == "" {
				if fetched, ok := byPath[file.RelativePath]; ok {
					file = fetched
				}
			}
			contentBytes += int64(len(file.Content))
			if contentBytes > deadIaCContentMaxBytes {
				return nil, contentBytes, fmt.Errorf("%w: more than %d bytes after %q in %q",
					errDeadIaCContentBudgetExceeded, deadIaCContentMaxBytes, file.RelativePath, repoID)
			}
			repoFiles = append(repoFiles, iacreachability.File{
				RepoID:       file.RepoID,
				RelativePath: file.RelativePath,
				Content:      file.Content,
			})
		}
		i = end
	}
	return repoFiles, contentBytes, nil
}
