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
	// single ContentStore.GetFileBodies / GetFileContents call during the
	// content fallback (#12053, #12145). At max scope (10 repos x 10,000 files),
	// 180 paths per batch takes <= 584 store statements (<= 600) while keeping
	// each batch query hold time small under MAX_CONNS=2 contention.
	deadIaCContentBatchSize = 180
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

// errDeadIaCAnalyzeFailed distinguishes cancellation or failure inside the
// reachability analyzer from a storage read failure so the handler keeps the
// fixed per-step response message (#7674, #12054).
var errDeadIaCAnalyzeFailed = errors.New("analyze dead-IaC reachability failed")

type deadIaCPathLister interface {
	ListRepoFilePaths(ctx context.Context, repoID string, limit int) ([]string, error)
}

type deadIaCBodyLoader interface {
	GetFileBodies(ctx context.Context, repoID string, relativePaths []string) ([]querycontract.FileContent, error)
}

type deadIaCRepoPlan struct {
	repoID       string
	composePaths []string
	otherPaths   []string
	inlineBodies map[string]string
}

// readDeadIaCRequest reads the whole request body through
// http.MaxBytesReader before decoding, so trailing bytes after the first JSON
// value still count toward deadIaCRequestMaxBytes; json.Decoder alone stops
// after the first value and would serve such a body. A body within the bound
// is then decoded by querycontract.ReadJSONLenient: trailing data after the
// first value and unknown fields are still ignored, which the request-size
// bound tests rely on (padding rides an unknown field). A read failure,
// including an over-bound body, returns the same "invalid JSON: ..." error
// the strict decoder returns for a decode failure.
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
	return querycontract.ReadJSONLenient(r, req)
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

// analyzeDeadIaCFromContent streams IaC-relevant files across every repository
// in scope through iacreachability.StreamAnalyzer in bounded batches so file
// content is discarded after each batch instead of accumulating up to 128 MiB
// per request in memory.
//
// It lists every repository first with limit deadFileLimit+1 (preferring the
// narrow index-only ListRepoFilePaths read when available) so any repository
// exceeding deadFileLimit fails closed with errDeadIaCFileLimitExceeded before
// any file content is fetched. Compose definitions are streamed first so all
// compose service names are known before scanning references, and each batch
// enforces deadIaCContentMaxBytes incrementally before analyzing.
func analyzeDeadIaCFromContent(
	ctx context.Context,
	content querycontract.ContentStore,
	repoIDs []string,
	families map[string]bool,
	includeAmbiguous bool,
) ([]deadIaCFinding, int64, error) {
	stream := iacreachability.NewStreamAnalyzer(iacreachability.Options{
		Families:         families,
		IncludeAmbiguous: includeAmbiguous,
	})
	wantCompose := len(families) == 0 || families["compose"]

	plans, err := planDeadIaCRepos(ctx, content, repoIDs, stream, wantCompose)
	if err != nil {
		return nil, 0, err
	}

	var contentBytes int64
	if wantCompose {
		if err := streamDeadIaCComposeFiles(ctx, content, plans, stream, &contentBytes); err != nil {
			return nil, contentBytes, err
		}
	}
	for i := range plans {
		if len(plans[i].otherPaths) > 0 {
			err := streamRepoPaths(ctx, content, &plans[i], plans[i].otherPaths, &contentBytes, func(file iacreachability.File) error {
				if err := stream.AddFile(ctx, file); err != nil {
					return fmt.Errorf("%w: %w", errDeadIaCAnalyzeFailed, err)
				}
				return nil
			})
			if err != nil {
				return nil, contentBytes, err
			}
		}
		plans[i].otherPaths = nil
		plans[i].inlineBodies = nil
	}

	rows, err := stream.Finalize(ctx)
	if err != nil {
		return nil, contentBytes, fmt.Errorf("%w: %w", errDeadIaCAnalyzeFailed, err)
	}
	rows = iacreachability.CleanupRows(rows, includeAmbiguous)
	findings := make([]deadIaCFinding, 0, len(rows))
	for _, row := range rows {
		findings = append(findings, deadIaCFinding{
			ID:           row.ID,
			Family:       row.Family,
			RepoID:       row.RepoID,
			Artifact:     row.ArtifactPath,
			Reachability: string(row.Reachability),
			Finding:      string(row.Finding),
			Confidence:   row.Confidence,
			Evidence:     append([]string(nil), row.Evidence...),
			Limitations:  append([]string(nil), row.Limitations...),
		})
	}
	return findings, contentBytes, nil
}

func planDeadIaCRepos(
	ctx context.Context,
	content querycontract.ContentStore,
	repoIDs []string,
	stream *iacreachability.StreamAnalyzer,
	wantCompose bool,
) ([]deadIaCRepoPlan, error) {
	plans := make([]deadIaCRepoPlan, 0, len(repoIDs))
	pathLister, hasPathLister := content.(deadIaCPathLister)
	for _, repoID := range repoIDs {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("list IaC files for %q: %w", repoID, err)
		}
		plan := deadIaCRepoPlan{repoID: repoID}
		if hasPathLister {
			paths, err := pathLister.ListRepoFilePaths(ctx, repoID, deadFileLimit+1)
			if err != nil {
				return nil, fmt.Errorf("list IaC files for %q: %w", repoID, err)
			}
			if len(paths) > deadFileLimit {
				return nil, fmt.Errorf("%w: more than %d files in %q", errDeadIaCFileLimitExceeded, deadFileLimit, repoID)
			}
			for _, relPath := range paths {
				recordPlannedPath(&plan, stream, relPath, "", false, wantCompose)
			}
		} else {
			files, err := content.ListRepoFiles(ctx, repoID, deadFileLimit+1)
			if err != nil {
				return nil, fmt.Errorf("list IaC files for %q: %w", repoID, err)
			}
			if len(files) > deadFileLimit {
				return nil, fmt.Errorf("%w: more than %d files in %q", errDeadIaCFileLimitExceeded, deadFileLimit, repoID)
			}
			for _, file := range files {
				hasInline := strings.TrimSpace(file.Content) != ""
				recordPlannedPath(&plan, stream, file.RelativePath, file.Content, hasInline, wantCompose)
			}
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

func recordPlannedPath(
	plan *deadIaCRepoPlan,
	stream *iacreachability.StreamAnalyzer,
	relPath string,
	inlineContent string,
	hasInline bool,
	wantCompose bool,
) {
	if !iacreachability.RelevantFile(relPath) {
		return
	}
	stream.DiscoverPath(plan.repoID, relPath)
	if hasInline {
		if plan.inlineBodies == nil {
			plan.inlineBodies = map[string]string{}
		}
		plan.inlineBodies[relPath] = inlineContent
	}
	if wantCompose && iacreachability.IsComposePath(relPath) {
		plan.composePaths = append(plan.composePaths, relPath)
		return
	}
	plan.otherPaths = append(plan.otherPaths, relPath)
}

func streamDeadIaCComposeFiles(
	ctx context.Context,
	content querycontract.ContentStore,
	plans []deadIaCRepoPlan,
	stream *iacreachability.StreamAnalyzer,
	contentBytes *int64,
) error {
	var deferredCompose []iacreachability.File
	for i := range plans {
		if len(plans[i].composePaths) == 0 {
			continue
		}
		err := streamRepoPaths(ctx, content, &plans[i], plans[i].composePaths, contentBytes, func(file iacreachability.File) error {
			stream.DiscoverComposeFile(file)
			if strings.Contains(file.Content, "docker compose") || strings.Contains(file.Content, "docker-compose") {
				deferredCompose = append(deferredCompose, file)
				return nil
			}
			if err := stream.AddFile(ctx, file); err != nil {
				return fmt.Errorf("%w: %w", errDeadIaCAnalyzeFailed, err)
			}
			return nil
		})
		if err != nil {
			return err
		}
		plans[i].composePaths = nil
	}
	for _, file := range deferredCompose {
		if err := stream.AddFile(ctx, file); err != nil {
			return fmt.Errorf("%w: %w", errDeadIaCAnalyzeFailed, err)
		}
	}
	return nil
}

func streamRepoPaths(
	ctx context.Context,
	content querycontract.ContentStore,
	plan *deadIaCRepoPlan,
	paths []string,
	contentBytes *int64,
	handle func(iacreachability.File) error,
) error {
	batchPaths := make([]string, 0, min(len(paths), deadIaCContentBatchSize))
	for i := 0; i < len(paths); {
		if body, ok := plan.inlineBodies[paths[i]]; ok {
			if err := checkAndHandleDeadIaCFile(plan.repoID, paths[i], body, contentBytes, handle); err != nil {
				return err
			}
			i++
			continue
		}

		if err := ctx.Err(); err != nil {
			return fmt.Errorf("get IaC files from %q: %w", plan.repoID, err)
		}
		batchPaths = batchPaths[:0]
		end := i
		for end < len(paths) && len(batchPaths) < deadIaCContentBatchSize {
			if _, inline := plan.inlineBodies[paths[end]]; !inline {
				batchPaths = append(batchPaths, paths[end])
			}
			end++
		}
		if err := processDeadIaCBatch(ctx, content, plan, paths[i:end], batchPaths, contentBytes, handle); err != nil {
			return err
		}
		i = end
	}
	return nil
}

func processDeadIaCBatch(
	ctx context.Context,
	content querycontract.ContentStore,
	plan *deadIaCRepoPlan,
	windowPaths []string,
	batchPaths []string,
	contentBytes *int64,
	handle func(iacreachability.File) error,
) error {
	loaded, err := fetchDeadIaCBatch(ctx, content, plan.repoID, batchPaths)
	if err != nil {
		return fmt.Errorf("get IaC files from %q: %w", plan.repoID, err)
	}
	byPath := make(map[string]string, len(loaded))
	for _, row := range loaded {
		byPath[row.RelativePath] = row.Content
	}
	for _, relPath := range windowPaths {
		body, ok := plan.inlineBodies[relPath]
		if !ok {
			body = byPath[relPath]
		}
		if err := checkAndHandleDeadIaCFile(plan.repoID, relPath, body, contentBytes, handle); err != nil {
			return err
		}
	}
	return nil
}

func checkAndHandleDeadIaCFile(
	repoID string,
	relPath string,
	body string,
	contentBytes *int64,
	handle func(iacreachability.File) error,
) error {
	*contentBytes += int64(len(body))
	if *contentBytes > deadIaCContentMaxBytes {
		return fmt.Errorf("%w: more than %d bytes after %q in %q",
			errDeadIaCContentBudgetExceeded, deadIaCContentMaxBytes, relPath, repoID)
	}
	return handle(iacreachability.File{
		RepoID:       repoID,
		RelativePath: relPath,
		Content:      body,
	})
}

func fetchDeadIaCBatch(
	ctx context.Context,
	content querycontract.ContentStore,
	repoID string,
	paths []string,
) ([]querycontract.FileContent, error) {
	if loader, ok := content.(deadIaCBodyLoader); ok {
		files, err := loader.GetFileBodies(ctx, repoID, paths)
		if err != nil {
			return nil, fmt.Errorf("get file bodies: %w", err)
		}
		return files, nil
	}
	files, err := content.GetFileContents(ctx, repoID, paths)
	if err != nil {
		return nil, fmt.Errorf("get file contents: %w", err)
	}
	return files, nil
}
