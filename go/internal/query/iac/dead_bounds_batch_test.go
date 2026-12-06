// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/iacreachability"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// countingDeadContentStore counts every store statement issued by the dead-IaC
// content fallback and simulates production ListRepoFiles (empty Content).
type countingDeadContentStore struct {
	content.FakePortContentStore
	repoFiles        map[string][]querycontract.FileContent
	bodies           map[string]map[string]string
	listCalls        atomic.Int64
	lastListLimit    atomic.Int64
	getCalls         atomic.Int64
	getContentsCalls atomic.Int64
	maxBatchLen      atomic.Int64
	onBatch          func(call int64) error
}

func (s *countingDeadContentStore) ListRepoFiles(ctx context.Context, repoID string, limit int) ([]querycontract.FileContent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.listCalls.Add(1)
	s.lastListLimit.Store(int64(limit))
	listed := s.repoFiles[repoID]
	if limit > 0 && len(listed) > limit {
		listed = listed[:limit]
	}
	return append([]querycontract.FileContent(nil), listed...), nil
}

func (s *countingDeadContentStore) GetFileContent(ctx context.Context, repoID, relativePath string) (*querycontract.FileContent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.getCalls.Add(1)
	body, ok := s.bodies[repoID][relativePath]
	if !ok {
		return nil, nil
	}
	return &querycontract.FileContent{RepoID: repoID, RelativePath: relativePath, Content: body}, nil
}

func (s *countingDeadContentStore) GetFileContents(ctx context.Context, repoID string, relativePaths []string) ([]querycontract.FileContent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	call := s.getContentsCalls.Add(1)
	for {
		prev := s.maxBatchLen.Load()
		if int64(len(relativePaths)) <= prev || s.maxBatchLen.CompareAndSwap(prev, int64(len(relativePaths))) {
			break
		}
	}
	if s.onBatch != nil {
		if err := s.onBatch(call); err != nil {
			return nil, err
		}
	}
	repoBodies := s.bodies[repoID]
	out := make([]querycontract.FileContent, 0, len(relativePaths))
	// Return in reverse order to prove the loader keys by RelativePath and
	// preserves ListRepoFiles deterministic ordering regardless of store order.
	for i := len(relativePaths) - 1; i >= 0; i-- {
		p := relativePaths[i]
		body, ok := repoBodies[p]
		if !ok {
			continue
		}
		out = append(out, querycontract.FileContent{RepoID: repoID, RelativePath: p, Content: body})
	}
	return out, nil
}

// TestLoadIaCDeadFilesBatchesStoreStatementsAtMaxScope pins #12053 and #12145
// AC 1: loading 10 repositories x 10,000 relevant files must issue <= 600 total
// store statements using bounded GetFileContents batches (never per-file
// GetFileContent), while preserving deterministic ListRepoFiles ordering.
func TestLoadIaCDeadFilesBatchesStoreStatementsAtMaxScope(t *testing.T) {
	t.Parallel()

	const (
		repoCount    = deadIaCMaxRepoIDs // 10
		filesPerRepo = deadFileLimit     // 10,000
		maxStmts     = 600
		maxBatch     = 500
	)
	repoIDs := deadBoundsRepoIDs(repoCount)
	repoFiles := make(map[string][]querycontract.FileContent, repoCount)
	bodies := make(map[string]map[string]string, repoCount)
	for _, repoID := range repoIDs {
		listed := make([]querycontract.FileContent, 0, filesPerRepo)
		repoBody := make(map[string]string, filesPerRepo)
		for i := 0; i < filesPerRepo; i++ {
			p := fmt.Sprintf("infra/f_%05d.tf", i)
			switch i {
			case 0:
				p = "modules/alpha/a_00.tf"
				repoBody[p] = `resource "aws_s3_bucket" "a" {}`
			case 1:
				p = "modules/alpha/z_99.tf"
				repoBody[p] = `resource "aws_s3_bucket" "z" {}`
			default:
				repoBody[p] = "x"
			}
			listed = append(listed, querycontract.FileContent{RepoID: repoID, RelativePath: p})
		}
		repoFiles[repoID] = listed
		bodies[repoID] = repoBody
	}
	store := &countingDeadContentStore{repoFiles: repoFiles, bodies: bodies}

	findings, contentBytes, err := analyzeDeadIaCFromContent(context.Background(), store, repoIDs, nil, true)
	if err != nil {
		t.Fatalf("analyzeDeadIaCFromContent() error = %v, want nil", err)
	}
	var wantBytes int64
	for _, repoBody := range bodies {
		for _, body := range repoBody {
			wantBytes += int64(len(body))
		}
	}
	if contentBytes != wantBytes {
		t.Fatalf("contentBytes = %d, want %d", contentBytes, wantBytes)
	}
	totalStmts := store.listCalls.Load() + store.getCalls.Load() + store.getContentsCalls.Load()
	if store.getCalls.Load() != 0 {
		t.Errorf("GetFileContent calls = %d, want 0 (must use batched GetFileContents)", store.getCalls.Load())
	}
	if totalStmts > maxStmts {
		t.Fatalf("total store statements = %d (list=%d, get=%d, getContents=%d), want <= %d",
			totalStmts, store.listCalls.Load(), store.getCalls.Load(), store.getContentsCalls.Load(), maxStmts)
	}
	if got := store.maxBatchLen.Load(); got == 0 || got > maxBatch {
		t.Fatalf("max GetFileContents batch len = %d, want in [1, %d]", got, maxBatch)
	}
	// Verify deterministic ListRepoFiles ordering is preserved even though the
	// fake store returns GetFileContents rows in reverse order.
	if len(findings) != repoCount {
		t.Fatalf("findings = %d, want %d", len(findings), repoCount)
	}
	wantEvidence := "modules/alpha/a_00.tf: module directory exists"
	if len(findings[0].Evidence) != 1 || findings[0].Evidence[0] != wantEvidence {
		t.Fatalf("findings[0].Evidence = %v, want [%q]", findings[0].Evidence, wantEvidence)
	}
}

// TestLoadIaCDeadFilesAbortsBetweenBatchesOnBudgetOrCancel verifies that the
// batched loader stops before issuing later batches when either the 128 MiB
// budget is crossed or ctx is canceled.
func TestLoadIaCDeadFilesAbortsBetweenBatchesOnBudgetOrCancel(t *testing.T) {
	t.Parallel()

	t.Run("stops before next batch when over budget", func(t *testing.T) {
		t.Parallel()
		const totalFiles = 600
		half := deadIaCContentMaxBytes / 2
		big := strings.Repeat("a", int(half)+1)

		listed := make([]querycontract.FileContent, 0, totalFiles)
		repoBody := make(map[string]string, totalFiles)
		for i := 0; i < totalFiles; i++ {
			p := fmt.Sprintf("f_%04d.tf", i)
			listed = append(listed, querycontract.FileContent{RepoID: "repository:r_a", RelativePath: p})
			switch i {
			case 0:
				repoBody[p] = big[:half]
			case 1:
				repoBody[p] = big[:deadIaCContentMaxBytes-half+1]
			default:
				repoBody[p] = "small"
			}
		}
		store := &countingDeadContentStore{
			repoFiles: map[string][]querycontract.FileContent{"repository:r_a": listed},
			bodies:    map[string]map[string]string{"repository:r_a": repoBody},
		}
		findings, loadedBytes, err := analyzeDeadIaCFromContent(context.Background(), store, []string{"repository:r_a"}, nil, true)
		if !errors.Is(err, errDeadIaCContentBudgetExceeded) {
			t.Fatalf("err = %v, want errDeadIaCContentBudgetExceeded", err)
		}
		if findings != nil {
			t.Fatalf("findings = %v, want nil on over-budget load", findings)
		}
		if loadedBytes != deadIaCContentMaxBytes+1 {
			t.Fatalf("loadedBytes = %d, want %d (stopped at crossing file)", loadedBytes, deadIaCContentMaxBytes+1)
		}
		if store.getCalls.Load() != 0 {
			t.Fatalf("GetFileContent calls = %d, want 0", store.getCalls.Load())
		}
		if store.getContentsCalls.Load() != 1 {
			t.Fatalf("GetFileContents calls = %d, want 1 (must not fetch subsequent batches)", store.getContentsCalls.Load())
		}
	})

	t.Run("cancels between batches", func(t *testing.T) {
		t.Parallel()
		const totalFiles = 1000
		listed := make([]querycontract.FileContent, 0, totalFiles)
		repoBody := make(map[string]string, totalFiles)
		for i := 0; i < totalFiles; i++ {
			p := fmt.Sprintf("f_%04d.tf", i)
			listed = append(listed, querycontract.FileContent{RepoID: "repository:r_a", RelativePath: p})
			repoBody[p] = "x"
		}
		ctx, cancel := context.WithCancel(context.Background())
		store := &countingDeadContentStore{
			repoFiles: map[string][]querycontract.FileContent{"repository:r_a": listed},
			bodies:    map[string]map[string]string{"repository:r_a": repoBody},
			onBatch: func(call int64) error {
				if call == 1 {
					cancel()
				}
				return nil
			},
		}
		findings, _, err := analyzeDeadIaCFromContent(ctx, store, []string{"repository:r_a"}, nil, true)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if findings != nil {
			t.Fatalf("findings = %v, want nil on canceled load", findings)
		}
		if store.getContentsCalls.Load() != 1 {
			t.Fatalf("GetFileContents calls = %d, want 1 (stopped before batch 2)", store.getContentsCalls.Load())
		}
	})
}

// TestHandleDeadIaCReturnsErrorWhenCanceledDuringAnalysis pins #12054 and
// #12145 AC 3 at the HTTP handler boundary: if the request context is canceled
// right after files are loaded (before/during iacreachability analysis),
// handleDeadIaC must NOT return HTTP 200 with empty/partial findings; it must
// return the client-canceled 499 error via writeIaCReadFailure.
func TestHandleDeadIaCReturnsErrorWhenCanceledDuringAnalysis(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Populate a single repo whose content is already inline in ListRepoFiles,
	// and cancel ctx immediately after ListRepoFiles returns so streaming/analysis
	// sees an already-canceled context.
	store := &cancelAfterListContentStore{
		files: []querycontract.FileContent{
			{
				RepoID:       "repository:r_cancel",
				RelativePath: "modules/orphan/main.tf",
				Content:      `resource "aws_s3_bucket" "this" {}`,
			},
		},
		onListed: cancel,
	}
	h := &Handler{Content: store}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/iac/dead", strings.NewReader(`{"repo_id":"repository:r_cancel"}`)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	start := time.Now()
	mux.ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if rec.Code == http.StatusOK {
		t.Fatalf("status = 200 (body=%s), want non-200 error when context canceled before/during analysis", rec.Body.String())
	}
	if rec.Code != querycontract.StatusClientClosedRequest {
		t.Fatalf("status = %d, want %d (499 client canceled); body=%s", rec.Code, querycontract.StatusClientClosedRequest, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), deadIaCAnalyzeFailedMessage) {
		t.Fatalf("body = %s, want fixed analyze failure message %q", rec.Body.String(), deadIaCAnalyzeFailedMessage)
	}
	if strings.Contains(rec.Body.String(), "findings") {
		t.Fatalf("body = %s, want no partial findings on canceled analysis", rec.Body.String())
	}
	if elapsed > time.Second {
		t.Fatalf("handler took %v after cancellation, want < 1s", elapsed)
	}
}

// TestLoadIaCDeadFilesMixedInlineAndBlankPreservesOrder verifies that when a
// repository has a mix of inline-content and blank-content relevant files, the
// batched loader fetches only the blank paths via GetFileContents while
// preserving deterministic ListRepoFiles ordering and skipping irrelevant files.
func TestLoadIaCDeadFilesMixedInlineAndBlankPreservesOrder(t *testing.T) {
	t.Parallel()

	const repoID = "repository:r_mix"
	store := &countingDeadContentStore{
		repoFiles: map[string][]querycontract.FileContent{
			repoID: {
				{RepoID: repoID, RelativePath: "README.md", Content: "ignored"},
				{RepoID: repoID, RelativePath: "modules/inline_mod/main.tf", Content: "resource \"aws_s3_bucket\" \"i\" {}"},
				{RepoID: repoID, RelativePath: "modules/blank_mod/main.tf"},
				{RepoID: repoID, RelativePath: "charts/used_chart/Chart.yaml", Content: "name: used_chart"},
				{RepoID: repoID, RelativePath: "deploy/app.yml"},
				{RepoID: repoID, RelativePath: "missing.tf"},
			},
		},
		bodies: map[string]map[string]string{
			repoID: {
				"modules/blank_mod/main.tf": `resource "aws_s3_bucket" "b" {}`,
				"deploy/app.yml":            "path: charts/used_chart",
			},
		},
	}

	findings, contentBytes, err := analyzeDeadIaCFromContent(context.Background(), store, []string{repoID}, nil, true)
	if err != nil {
		t.Fatalf("analyzeDeadIaCFromContent() error = %v, want nil", err)
	}
	if store.getCalls.Load() != 0 {
		t.Fatalf("GetFileContent calls = %d, want 0", store.getCalls.Load())
	}
	if store.getContentsCalls.Load() != 1 {
		t.Fatalf("GetFileContents calls = %d, want 1", store.getContentsCalls.Load())
	}
	wantBytes := int64(len("resource \"aws_s3_bucket\" \"i\" {}") +
		len(`resource "aws_s3_bucket" "b" {}`) +
		len("name: used_chart") +
		len("path: charts/used_chart"))
	if contentBytes != wantBytes {
		t.Fatalf("contentBytes = %d, want %d", contentBytes, wantBytes)
	}
	if len(findings) != 2 ||
		findings[0].ID != "terraform:repository:r_mix:modules/blank_mod" ||
		findings[1].ID != "terraform:repository:r_mix:modules/inline_mod" {
		t.Fatalf("findings = %#v, want [blank_mod inline_mod]", findings)
	}
}

type narrowDeadContentStore struct {
	countingDeadContentStore
	listPathCalls atomic.Int64
	getBodyCalls  atomic.Int64
}

func (s *narrowDeadContentStore) ListRepoFilePaths(ctx context.Context, repoID string, limit int) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.listPathCalls.Add(1)
	s.lastListLimit.Store(int64(limit))
	listed := s.repoFiles[repoID]
	if limit > 0 && len(listed) > limit {
		listed = listed[:limit]
	}
	paths := make([]string, 0, len(listed))
	for _, f := range listed {
		paths = append(paths, f.RelativePath)
	}
	return paths, nil
}

func (s *narrowDeadContentStore) GetFileBodies(ctx context.Context, repoID string, relativePaths []string) ([]querycontract.FileContent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.getBodyCalls.Add(1)
	repoBodies := s.bodies[repoID]
	out := make([]querycontract.FileContent, 0, len(relativePaths))
	for i := len(relativePaths) - 1; i >= 0; i-- {
		p := relativePaths[i]
		if body, ok := repoBodies[p]; ok {
			out = append(out, querycontract.FileContent{RepoID: repoID, RelativePath: p, Content: body})
		}
	}
	return out, nil
}

// TestAnalyzeDeadIaCFromContentUsesNarrowPortsAndComposeFirst pins that
// when a ContentStore implements ListRepoFilePaths and GetFileBodies, the
// dead-IaC analyzer routes exclusively through those narrow statements and
// fetches compose files before scanning references regardless of path order.
func TestAnalyzeDeadIaCFromContentUsesNarrowPortsAndComposeFirst(t *testing.T) {
	t.Parallel()

	const repoID = "repository:r_narrow"
	store := &narrowDeadContentStore{
		countingDeadContentStore: countingDeadContentStore{
			repoFiles: map[string][]querycontract.FileContent{
				repoID: {
					{RepoID: repoID, RelativePath: "a_ci/Jenkinsfile"},
					{RepoID: repoID, RelativePath: "z_compose/compose.yaml"},
				},
			},
			bodies: map[string]map[string]string{
				repoID: {
					"a_ci/Jenkinsfile":       "sh 'docker compose up -d api'\n",
					"z_compose/compose.yaml": "services:\n  api:\n    image: api:1\n  dead:\n    image: dead:1\n",
				},
			},
		},
	}

	findings, contentBytes, err := analyzeDeadIaCFromContent(
		context.Background(),
		store,
		[]string{repoID},
		iacreachability.FamilyFilter([]string{"compose"}),
		true,
	)
	if err != nil {
		t.Fatalf("analyzeDeadIaCFromContent() error = %v", err)
	}
	if store.listCalls.Load() != 0 || store.getContentsCalls.Load() != 0 || store.getCalls.Load() != 0 {
		t.Fatalf("legacy wide calls = (list=%d, getContents=%d, get=%d), want (0, 0, 0)",
			store.listCalls.Load(), store.getContentsCalls.Load(), store.getCalls.Load())
	}
	if store.listPathCalls.Load() != 1 || store.getBodyCalls.Load() != 2 {
		t.Fatalf("narrow calls = (listPaths=%d, getBodies=%d), want (1, 2)",
			store.listPathCalls.Load(), store.getBodyCalls.Load())
	}
	wantBytes := int64(len(store.bodies[repoID]["a_ci/Jenkinsfile"]) + len(store.bodies[repoID]["z_compose/compose.yaml"]))
	if contentBytes != wantBytes {
		t.Fatalf("contentBytes = %d, want %d", contentBytes, wantBytes)
	}
	if len(findings) != 1 || findings[0].Artifact != "services/dead" {
		t.Fatalf("findings = %#v, want only services/dead (api must be marked used)", findings)
	}
}

func TestAnalyzeDeadIaCFromContentCrossRepoComposeCommandInComposeFile(t *testing.T) {
	t.Parallel()

	const (
		repoA = "repository:r_a_compose"
		repoB = "repository:r_b_compose"
	)
	store := &narrowDeadContentStore{
		countingDeadContentStore: countingDeadContentStore{
			repoFiles: map[string][]querycontract.FileContent{
				repoA: {{RepoID: repoA, RelativePath: "compose.yaml"}},
				repoB: {{RepoID: repoB, RelativePath: "compose.yaml"}},
			},
			bodies: map[string]map[string]string{
				repoA: {
					"compose.yaml": "services:\n  frontend:\n    image: fe:1\n# docker compose up -d worker\n",
				},
				repoB: {
					"compose.yaml": "services:\n  worker:\n    image: w:1\n  orphan:\n    image: o:1\n",
				},
			},
		},
	}

	findings, _, err := analyzeDeadIaCFromContent(context.Background(), store, []string{repoA, repoB}, nil, true)
	if err != nil {
		t.Fatalf("analyzeDeadIaCFromContent() error = %v", err)
	}
	if len(findings) != 2 ||
		findings[0].ID != "compose:repository:r_a_compose:services/frontend" ||
		findings[1].ID != "compose:repository:r_b_compose:services/orphan" {
		t.Fatalf("findings = %#v, want [r_a frontend, r_b orphan] (worker used across compose files)", findings)
	}
}

type cancelAfterListContentStore struct {
	content.FakePortContentStore
	files    []querycontract.FileContent
	onListed func()
}

func (s *cancelAfterListContentStore) ListRepoFiles(_ context.Context, _ string, _ int) ([]querycontract.FileContent, error) {
	if s.onListed != nil {
		s.onListed()
	}
	return append([]querycontract.FileContent(nil), s.files...), nil
}
