// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// buildFileLimitRepo constructs a repository fixture in deterministic
// relative_path order with totalFiles indexed files:
//   - modules/cache/main.tf (file #1): Terraform module
//   - p/f_NNNNN.txt: non-IaC filler files
//   - zzzzz/main.tf (last file): references ../modules/cache
//
// When totalFiles == deadFileLimit+1 and ListRepoFiles truncates at
// deadFileLimit, zzzzz/main.tf is silently dropped and modules/cache is
// falsely reported as dead.
func buildFileLimitRepo(repoID string, totalFiles int) ([]querycontract.FileContent, map[string]string) {
	const (
		modulePath = "modules/cache/main.tf"
		moduleBody = `resource "aws_elasticache_cluster" "this" {}`
		callerPath = "zzzzz/main.tf"
		callerBody = "module \"cache\" {\n  source = \"../modules/cache\"\n}\n"
	)
	listed := make([]querycontract.FileContent, 0, totalFiles)
	bodies := make(map[string]string, 2)
	listed = append(listed, querycontract.FileContent{RepoID: repoID, RelativePath: modulePath})
	bodies[modulePath] = moduleBody
	fillers := totalFiles - 2
	for i := 0; i < fillers; i++ {
		listed = append(listed, querycontract.FileContent{
			RepoID:       repoID,
			RelativePath: fmt.Sprintf("p/f_%05d.txt", i),
		})
	}
	listed = append(listed, querycontract.FileContent{RepoID: repoID, RelativePath: callerPath})
	bodies[callerPath] = callerBody
	return listed, bodies
}

// TestHandleDeadIaCFileLimitBound pins the #12052 fail-closed per-repository
// file limit on the dead-IaC content fallback:
//   - exactly deadFileLimit (10,000) files succeeds with 200 OK
//   - deadFileLimit+1 (10,001) files fails closed with 422 and zero
//     GetFileContents calls instead of silently truncating and falsely
//     reporting referenced artifacts as dead
//   - reducer-materialized reachability rows are unaffected
func TestHandleDeadIaCFileLimitBound(t *testing.T) {
	t.Parallel()
	const repoID = "repository:r_file_limit"
	reqBody := []byte(`{"repo_id":"` + repoID + `"}`)

	t.Run("at limit succeeds", func(t *testing.T) {
		t.Parallel()
		listed, bodies := buildFileLimitRepo(repoID, deadFileLimit)
		store := &countingDeadContentStore{
			repoFiles: map[string][]querycontract.FileContent{repoID: listed},
			bodies:    map[string]map[string]string{repoID: bodies},
		}
		rec := serveDeadIaC(t, &Handler{Content: store}, reqBody)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %.300s", rec.Code, rec.Body.String())
		}
		var payload struct {
			FindingsCount int `json:"findings_count"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode response: %v; body = %.300s", err, rec.Body.String())
		}
		if payload.FindingsCount != 0 {
			t.Fatalf("findings_count = %d, want 0 (modules/cache is referenced by zzzzz/main.tf); body = %.300s",
				payload.FindingsCount, rec.Body.String())
		}
		if store.listCalls.Load() != 1 {
			t.Fatalf("ListRepoFiles calls = %d, want 1", store.listCalls.Load())
		}
		if store.getContentsCalls.Load() != 1 {
			t.Fatalf("GetFileContents calls = %d, want 1", store.getContentsCalls.Load())
		}
	})

	t.Run("over limit fails closed before content reads", func(t *testing.T) {
		t.Parallel()
		listed, bodies := buildFileLimitRepo(repoID, deadFileLimit+1)
		store := &countingDeadContentStore{
			repoFiles: map[string][]querycontract.FileContent{repoID: listed},
			bodies:    map[string]map[string]string{repoID: bodies},
		}
		rec := serveDeadIaC(t, &Handler{Content: store}, reqBody)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body = %.400s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), deadIaCFileLimitMessage) {
			t.Fatalf("body = %.300s, want fixed file-limit message %q", rec.Body.String(), deadIaCFileLimitMessage)
		}
		if strings.Contains(rec.Body.String(), "findings") {
			t.Fatalf("body = %.300s, want no findings on an over-limit repo", rec.Body.String())
		}
		if store.lastListLimit.Load() != deadFileLimit+1 {
			t.Fatalf("ListRepoFiles limit = %d, want %d", store.lastListLimit.Load(), deadFileLimit+1)
		}
		if store.getContentsCalls.Load() != 0 {
			t.Fatalf("GetFileContents calls = %d, want 0 for an overflowing repo", store.getContentsCalls.Load())
		}
		if store.getCalls.Load() != 0 {
			t.Fatalf("GetFileContent calls = %d, want 0", store.getCalls.Load())
		}
	})

	t.Run("over limit with single IaC file fails closed", func(t *testing.T) {
		t.Parallel()
		listed := make([]querycontract.FileContent, 0, deadFileLimit+1)
		listed = append(listed, querycontract.FileContent{RepoID: repoID, RelativePath: "modules/orphan/main.tf"})
		for i := 0; i < deadFileLimit; i++ {
			listed = append(listed, querycontract.FileContent{
				RepoID:       repoID,
				RelativePath: fmt.Sprintf("p/f_%05d.txt", i),
			})
		}
		store := &countingDeadContentStore{
			repoFiles: map[string][]querycontract.FileContent{repoID: listed},
			bodies: map[string]map[string]string{
				repoID: {"modules/orphan/main.tf": `resource "aws_s3_bucket" "this" {}`},
			},
		}
		rec := serveDeadIaC(t, &Handler{Content: store}, reqBody)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body = %.400s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), deadIaCFileLimitMessage) {
			t.Fatalf("body = %.300s, want fixed file-limit message %q", rec.Body.String(), deadIaCFileLimitMessage)
		}
		if store.getContentsCalls.Load() != 0 {
			t.Fatalf("GetFileContents calls = %d, want 0", store.getContentsCalls.Load())
		}
	})

	t.Run("multi-repo scope fails closed before loading any content", func(t *testing.T) {
		t.Parallel()
		// smallRepo sorts before bigRepo so this proves all repositories are
		// listed and validated before any GetFileContents batch is issued.
		const smallRepo = "repository:r_a_small"
		const bigRepo = "repository:r_z_big"
		bigListed, bigBodies := buildFileLimitRepo(bigRepo, deadFileLimit+1)
		store := &countingDeadContentStore{
			repoFiles: map[string][]querycontract.FileContent{
				smallRepo: {{RepoID: smallRepo, RelativePath: "main.tf"}},
				bigRepo:   bigListed,
			},
			bodies: map[string]map[string]string{
				smallRepo: {"main.tf": deadBoundsTerraform},
				bigRepo:   bigBodies,
			},
		}
		body := []byte(`{"repo_ids":["` + smallRepo + `","` + bigRepo + `"]}`)
		rec := serveDeadIaC(t, &Handler{Content: store}, body)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body = %.400s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), deadIaCFileLimitMessage) {
			t.Fatalf("body = %.300s, want fixed file-limit message %q", rec.Body.String(), deadIaCFileLimitMessage)
		}
		if store.getContentsCalls.Load() != 0 {
			t.Fatalf("GetFileContents calls = %d, want 0 when any repo in scope overflows", store.getContentsCalls.Load())
		}
	})

	t.Run("materialized rows unaffected", func(t *testing.T) {
		t.Parallel()
		listed, bodies := buildFileLimitRepo(repoID, deadFileLimit+1)
		store := &countingDeadContentStore{
			repoFiles: map[string][]querycontract.FileContent{repoID: listed},
			bodies:    map[string]map[string]string{repoID: bodies},
		}
		reach := deadBoundsReachability{rows: []ReachabilityFindingRow{{
			ID: "dead_iac:terraform:orphan", Family: "terraform", RepoID: repoID,
			ArtifactPath: "modules/orphan", Reachability: "unused", Finding: "candidate_dead_iac", Confidence: 0.9,
		}}}
		rec := serveDeadIaC(t, &Handler{Content: store, Reachability: reach}, reqBody)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %.300s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "materialized_reducer_rows") {
			t.Fatalf("body = %.300s, want materialized_reducer_rows", rec.Body.String())
		}
		if store.listCalls.Load() != 0 || store.getContentsCalls.Load() != 0 {
			t.Fatalf("store calls = (list=%d, getContents=%d), want (0, 0)",
				store.listCalls.Load(), store.getContentsCalls.Load())
		}
	})
}

// TestLoadIaCDeadFilesFileLimit pins the loader sentinel error and zero-read
// behavior when a repository exceeds deadFileLimit.
func TestLoadIaCDeadFilesFileLimit(t *testing.T) {
	t.Parallel()
	const repoID = "repository:r_loader_limit"

	t.Run("at limit", func(t *testing.T) {
		t.Parallel()
		listed, bodies := buildFileLimitRepo(repoID, deadFileLimit)
		store := &countingDeadContentStore{
			repoFiles: map[string][]querycontract.FileContent{repoID: listed},
			bodies:    map[string]map[string]string{repoID: bodies},
		}
		findings, loaded, err := analyzeDeadIaCFromContent(context.Background(), store, []string{repoID}, nil, true)
		if err != nil {
			t.Fatalf("analyzeDeadIaCFromContent() error = %v, want nil", err)
		}
		if store.lastListLimit.Load() != deadFileLimit+1 {
			t.Fatalf("ListRepoFiles limit = %d, want %d", store.lastListLimit.Load(), deadFileLimit+1)
		}
		if len(findings) != 0 {
			t.Fatalf("findings = %d, want 0 (modules/cache is referenced by zzzzz/main.tf)", len(findings))
		}
		if loaded == 0 {
			t.Fatal("loaded bytes = 0, want > 0")
		}
	})

	t.Run("over limit", func(t *testing.T) {
		t.Parallel()
		listed, bodies := buildFileLimitRepo(repoID, deadFileLimit+1)
		store := &countingDeadContentStore{
			repoFiles: map[string][]querycontract.FileContent{repoID: listed},
			bodies:    map[string]map[string]string{repoID: bodies},
		}
		findings, loaded, err := analyzeDeadIaCFromContent(context.Background(), store, []string{repoID}, nil, true)
		if !errors.Is(err, errDeadIaCFileLimitExceeded) {
			t.Fatalf("analyzeDeadIaCFromContent() error = %v, want errDeadIaCFileLimitExceeded", err)
		}
		if findings != nil {
			t.Fatalf("findings = %v, want nil", findings)
		}
		if loaded != 0 {
			t.Fatalf("loaded bytes = %d, want 0", loaded)
		}
		if store.lastListLimit.Load() != deadFileLimit+1 {
			t.Fatalf("ListRepoFiles limit = %d, want %d", store.lastListLimit.Load(), deadFileLimit+1)
		}
		if store.getContentsCalls.Load() != 0 || store.getCalls.Load() != 0 {
			t.Fatalf("content reads = (getContents=%d, get=%d), want (0, 0)",
				store.getContentsCalls.Load(), store.getCalls.Load())
		}
	})
}
