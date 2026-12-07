// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// deadBoundsContent serves the dead-IaC content fallback the way production
// does: ListRepoFiles returns paths with empty Content, and GetFileContents
// loads relevant files' bytes in bounded batches.
type deadBoundsContent struct {
	content.FakePortContentStore
	files            map[string]map[string]string
	listCalls        *int
	getCalls         *int
	getContentsCalls *int
	matchCalls       *int
}

// MatchRepositories is the catalog read behind selector resolution. It maps the
// name "svc_NN" to "repository:r_NN"; a canonical repository id never gets here.
func (s deadBoundsContent) MatchRepositories(_ context.Context, name string) ([]querycontract.RepositoryCatalogEntry, error) {
	if s.matchCalls != nil {
		*s.matchCalls++
	}
	suffix, ok := strings.CutPrefix(name, "svc_")
	if !ok {
		return nil, nil
	}
	return []querycontract.RepositoryCatalogEntry{{ID: "repository:r_" + suffix, Name: name}}, nil
}

func (s deadBoundsContent) ListRepoFiles(_ context.Context, repoID string, limit int) ([]querycontract.FileContent, error) {
	if s.listCalls != nil {
		*s.listCalls++
	}
	paths := make([]string, 0, len(s.files[repoID]))
	for path := range s.files[repoID] {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	if limit > 0 && len(paths) > limit {
		paths = paths[:limit]
	}
	listed := make([]querycontract.FileContent, 0, len(paths))
	for _, path := range paths {
		listed = append(listed, querycontract.FileContent{RepoID: repoID, RelativePath: path})
	}
	return listed, nil
}

func (s deadBoundsContent) GetFileContent(_ context.Context, repoID, relativePath string) (*querycontract.FileContent, error) {
	if s.getCalls != nil {
		*s.getCalls++
	}
	body, ok := s.files[repoID][relativePath]
	if !ok {
		return nil, nil
	}
	return &querycontract.FileContent{RepoID: repoID, RelativePath: relativePath, Content: body}, nil
}

func (s deadBoundsContent) GetFileContents(_ context.Context, repoID string, relativePaths []string) ([]querycontract.FileContent, error) {
	if s.getContentsCalls != nil {
		*s.getContentsCalls++
	}
	seen := make(map[string]struct{}, len(relativePaths))
	out := make([]querycontract.FileContent, 0, len(relativePaths))
	for _, relativePath := range relativePaths {
		if _, ok := seen[relativePath]; ok {
			continue
		}
		seen[relativePath] = struct{}{}
		body, ok := s.files[repoID][relativePath]
		if !ok {
			continue
		}
		out = append(out, querycontract.FileContent{RepoID: repoID, RelativePath: relativePath, Content: body})
	}
	return out, nil
}

const deadBoundsTerraform = "module \"cache\" {\n  source = \"./modules/cache\"\n}\n"

func deadBoundsRepoIDs(n int) []string {
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		ids = append(ids, fmt.Sprintf("repository:r_%02d", i))
	}
	return ids
}

// deadBoundsRepoNames returns n selectors that only the catalog can resolve,
// matching deadBoundsRepoIDs(n) position by position.
func deadBoundsRepoNames(n int) []string {
	names := make([]string, 0, n)
	for i := 0; i < n; i++ {
		names = append(names, fmt.Sprintf("svc_%02d", i))
	}
	return names
}

func smallDeadBoundsStore(repoIDs []string, listCalls *int) deadBoundsContent {
	files := make(map[string]map[string]string, len(repoIDs))
	for _, repoID := range repoIDs {
		files[repoID] = map[string]string{"main.tf": deadBoundsTerraform}
	}
	return deadBoundsContent{files: files, listCalls: listCalls}
}

func serveDeadIaC(t *testing.T, h *Handler, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/iac/dead", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// paddedDeadIaCBody returns a valid dead-IaC request body of exactly size
// bytes. The padding is JSON whitespace before the closing brace, which the
// strict decoder accepts, so the only thing that differs between sizes is
// the byte count.
func paddedDeadIaCBody(t *testing.T, repoID string, size int) []byte {
	t.Helper()
	prefix := fmt.Sprintf(`{"repo_id":%q`, repoID)
	const suffix = `}`
	padding := size - len(prefix) - len(suffix)
	if padding < 0 {
		t.Fatalf("size %d is smaller than the request skeleton", size)
	}
	body := prefix + strings.Repeat(" ", padding) + suffix
	if len(body) != size {
		t.Fatalf("body is %d bytes, want %d", len(body), size)
	}
	return []byte(body)
}

// TestHandleDeadIaCRequestBodyBound pins the #12048 request-size bound: a body
// one byte over deadIaCRequestMaxBytes answers the existing 400 invalid JSON
// path and never reaches a store, and a body of exactly the bound is served as
// before.
func TestHandleDeadIaCRequestBodyBound(t *testing.T) {
	t.Parallel()
	const repoID = "repository:r_body"

	t.Run("at bound", func(t *testing.T) {
		t.Parallel()
		var listCalls int
		h := &Handler{Content: smallDeadBoundsStore([]string{repoID}, &listCalls)}
		rec := serveDeadIaC(t, h, paddedDeadIaCBody(t, repoID, deadIaCRequestMaxBytes))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if listCalls != 1 {
			t.Fatalf("ListRepoFiles calls = %d, want 1", listCalls)
		}
	})

	t.Run("over bound", func(t *testing.T) {
		t.Parallel()
		var listCalls int
		h := &Handler{Content: smallDeadBoundsStore([]string{repoID}, &listCalls)}
		rec := serveDeadIaC(t, h, paddedDeadIaCBody(t, repoID, deadIaCRequestMaxBytes+1))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "invalid JSON") {
			t.Fatalf("body = %s, want the invalid JSON 400", rec.Body.String())
		}
		if listCalls != 0 {
			t.Fatalf("ListRepoFiles calls = %d, want 0 for a rejected body", listCalls)
		}
	})

	// json.Decoder stops after the first JSON value, so a small valid object
	// followed by trailing bytes past the bound must still be rejected: the
	// bound applies to the whole body, not to the first value.
	t.Run("trailing bytes over bound", func(t *testing.T) {
		t.Parallel()
		var listCalls int
		h := &Handler{Content: smallDeadBoundsStore([]string{repoID}, &listCalls)}
		rec := serveDeadIaC(t, h, deadIaCBodyWithTrailing(repoID, deadIaCRequestMaxBytes+1))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body = %.200s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "invalid JSON") {
			t.Fatalf("body = %.200s, want the invalid JSON 400", rec.Body.String())
		}
		if listCalls != 0 {
			t.Fatalf("ListRepoFiles calls = %d, want 0 for a rejected body", listCalls)
		}
	})

	// At the bound the size check passes, but strict decoding (#11766) still
	// rejects the non-JSON trailing bytes with the same invalid-JSON 400 and
	// never reaches a store. (Before strict decoding this body was served;
	// the byte bound itself is unchanged, as the at-bound case above proves.)
	t.Run("trailing bytes at bound", func(t *testing.T) {
		t.Parallel()
		var listCalls int
		h := &Handler{Content: smallDeadBoundsStore([]string{repoID}, &listCalls)}
		rec := serveDeadIaC(t, h, deadIaCBodyWithTrailing(repoID, deadIaCRequestMaxBytes))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body = %.200s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "invalid JSON") {
			t.Fatalf("body = %.200s, want the invalid JSON 400", rec.Body.String())
		}
		if listCalls != 0 {
			t.Fatalf("ListRepoFiles calls = %d, want 0 for a rejected body", listCalls)
		}
	})
}

// deadIaCBodyWithTrailing returns a small valid dead-IaC request object
// followed by non-JSON trailing bytes, size bytes in total.
func deadIaCBodyWithTrailing(repoID string, size int) []byte {
	object := fmt.Sprintf(`{"repo_id":%q}`, repoID)
	return []byte(object + strings.Repeat("x", size-len(object)))
}

// TestHandleDeadIaCRepoScopeBound pins the #12048 repository-count bound: more
// than deadIaCMaxRepoIDs repository selectors (repo_id plus repo_ids, after
// trimming and deduplication) answers 400 before selector resolution and any
// store read, and exactly the bound is served as before. The name cases are the
// ones that prove the ordering: only a non-canonical selector costs a catalog
// read to resolve.
func TestHandleDeadIaCRepoScopeBound(t *testing.T) {
	t.Parallel()
	atBound := deadBoundsRepoIDs(deadIaCMaxRepoIDs)
	overBound := deadBoundsRepoIDs(deadIaCMaxRepoIDs + 1)

	cases := []struct {
		name       string
		request    map[string]any
		wantStatus int
		// wantMatchCalls is the number of catalog reads selector resolution makes.
		wantMatchCalls int
	}{
		{"at bound", map[string]any{"repo_ids": atBound}, http.StatusOK, 0},
		{"at bound after dedup and trim", map[string]any{
			"repo_id":  " " + atBound[0] + " ",
			"repo_ids": append(append([]string{}, atBound...), atBound[3], "  "),
		}, http.StatusOK, 0},
		{"over bound", map[string]any{"repo_ids": overBound}, http.StatusBadRequest, 0},
		{"over bound via repo_id", map[string]any{
			"repo_id":  overBound[deadIaCMaxRepoIDs],
			"repo_ids": atBound,
		}, http.StatusBadRequest, 0},
		{"at bound by name", map[string]any{"repo_ids": deadBoundsRepoNames(deadIaCMaxRepoIDs)}, http.StatusOK, deadIaCMaxRepoIDs},
		{"over bound by name", map[string]any{"repo_ids": deadBoundsRepoNames(deadIaCMaxRepoIDs + 1)}, http.StatusBadRequest, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var listCalls, matchCalls int
			store := smallDeadBoundsStore(overBound, &listCalls)
			store.matchCalls = &matchCalls
			h := &Handler{Content: store}
			body, err := json.Marshal(tc.request)
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			rec := serveDeadIaC(t, h, body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if matchCalls != tc.wantMatchCalls {
				t.Fatalf("MatchRepositories calls = %d, want %d", matchCalls, tc.wantMatchCalls)
			}
			if tc.wantStatus == http.StatusBadRequest {
				if !strings.Contains(rec.Body.String(), "repo_ids exceeds maximum") {
					t.Fatalf("body = %s, want repo_ids exceeds maximum", rec.Body.String())
				}
				if listCalls != 0 {
					t.Fatalf("ListRepoFiles calls = %d, want 0 for a rejected scope", listCalls)
				}
				return
			}
			var payload struct {
				RepoIDs []string `json:"repo_ids"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode body: %v; body = %s", err, rec.Body.String())
			}
			if len(payload.RepoIDs) != deadIaCMaxRepoIDs || listCalls != deadIaCMaxRepoIDs {
				t.Fatalf("repo_ids = %d, ListRepoFiles calls = %d, want %d each",
					len(payload.RepoIDs), listCalls, deadIaCMaxRepoIDs)
			}
		})
	}
}

// TestLoadIaCDeadFilesContentBudget pins the #12048 fallback content budget on
// the loader: content totaling exactly deadIaCContentMaxBytes loads in full,
// and one byte more fails with errDeadIaCContentBudgetExceeded and no partial
// file set.
func TestLoadIaCDeadFilesContentBudget(t *testing.T) {
	t.Parallel()
	half := deadIaCContentMaxBytes / 2
	// One allocation backs every file: each fixture is a slice of big.
	big := strings.Repeat("a", int(half)+1)

	t.Run("at budget", func(t *testing.T) {
		t.Parallel()
		store := deadBoundsContent{files: map[string]map[string]string{
			"repository:r_a": {"a.tf": big[:half]},
			"repository:r_b": {"b.tf": big[:deadIaCContentMaxBytes-half]},
		}}
		findings, loaded, err := analyzeDeadIaCFromContent(context.Background(), store, []string{"repository:r_a", "repository:r_b"}, nil, true)
		if err != nil {
			t.Fatalf("analyzeDeadIaCFromContent() error = %v, want nil", err)
		}
		if loaded != deadIaCContentMaxBytes {
			t.Fatalf("loaded bytes = %d, want %d", loaded, deadIaCContentMaxBytes)
		}
		if len(findings) != 0 {
			t.Fatalf("findings = %d, want 0", len(findings))
		}
	})

	t.Run("over budget", func(t *testing.T) {
		t.Parallel()
		var getCalls, getContentsCalls int
		repoFiles := map[string]string{
			"a_000.tf": big[:half],
			"a_001.tf": big[:deadIaCContentMaxBytes-half+1],
		}
		for i := 0; i < deadIaCContentBatchSize+5; i++ {
			repoFiles[fmt.Sprintf("z_%04d.tf", i)] = "x"
		}
		store := deadBoundsContent{
			getCalls:         &getCalls,
			getContentsCalls: &getContentsCalls,
			files:            map[string]map[string]string{"repository:r_a": repoFiles},
		}
		findings, loaded, err := analyzeDeadIaCFromContent(context.Background(), store, []string{"repository:r_a"}, nil, true)
		if !errors.Is(err, errDeadIaCContentBudgetExceeded) {
			t.Fatalf("analyzeDeadIaCFromContent() error = %v, want errDeadIaCContentBudgetExceeded", err)
		}
		if findings != nil {
			t.Fatalf("findings = %d, want nil on an over-budget load", len(findings))
		}
		if loaded != deadIaCContentMaxBytes+1 {
			t.Fatalf("loaded bytes = %d, want %d: stops at the file that crosses the budget", loaded, deadIaCContentMaxBytes+1)
		}
		if getCalls != 0 {
			t.Fatalf("GetFileContent calls = %d, want 0 (must use batched GetFileContents)", getCalls)
		}
		if getContentsCalls != 1 {
			t.Fatalf("GetFileContents calls = %d, want 1: stops at the batch that crosses the budget", getContentsCalls)
		}
	})
}

// TestHandleDeadIaCContentBudgetExceeded pins the #12048 handler contract for
// an over-budget fallback: 422 with a fixed message and no findings. The
// materialized path never loads content, so the same scope is still served
// from reducer rows.
func TestHandleDeadIaCContentBudgetExceeded(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("a", int(deadIaCContentMaxBytes/2)+1)
	store := deadBoundsContent{files: map[string]map[string]string{
		"repository:r_a": {"a.tf": big},
		"repository:r_b": {"b.tf": big},
	}}
	body := []byte(`{"repo_ids":["repository:r_a","repository:r_b"]}`)

	t.Run("content fallback", func(t *testing.T) {
		t.Parallel()
		rec := serveDeadIaC(t, &Handler{Content: store}, body)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body = %.200s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), deadIaCContentBudgetMessage) {
			t.Fatalf("body = %.200s, want the fixed budget message", rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "findings") {
			t.Fatalf("body = %.200s, want no findings on an over-budget load", rec.Body.String())
		}
	})

	t.Run("materialized rows", func(t *testing.T) {
		t.Parallel()
		reach := deadBoundsReachability{rows: []ReachabilityFindingRow{{
			ID: "dead_iac:terraform:orphan", Family: "terraform", RepoID: "repository:r_a",
			ArtifactPath: "modules/orphan", Reachability: "unused", Finding: "candidate_dead_iac", Confidence: 0.9,
		}}}
		rec := serveDeadIaC(t, &Handler{Content: store, Reachability: reach}, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %.200s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "materialized_reducer_rows") {
			t.Fatalf("body = %.200s, want the materialized truth basis", rec.Body.String())
		}
	})
}

type deadBoundsReachability struct {
	rows []ReachabilityFindingRow
}

func (r deadBoundsReachability) ListLatestCleanupFindings(context.Context, []string, []string, bool, int, int) ([]ReachabilityFindingRow, error) {
	return r.rows, nil
}

func (r deadBoundsReachability) CountLatestCleanupFindings(context.Context, []string, []string, bool) (int, error) {
	return len(r.rows), nil
}

func (r deadBoundsReachability) HasLatestRows(context.Context, []string, []string) (bool, error) {
	return len(r.rows) > 0, nil
}
