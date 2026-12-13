// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

func descendingNames(prefix string, n int) []string {
	names := make([]string, 0, n)
	for i := n - 1; i >= 0; i-- {
		names = append(names, fmt.Sprintf("%s-%04d", prefix, i))
	}
	return names
}

func TestStoryReadModelWorkloadAndPlatformPathsCapAndDisclose(t *testing.T) {
	t.Parallel()

	over := repositoryStoryStringRowLimit + 6
	summary := &repository.RepositoryReadModelSummary{
		Available:     true,
		WorkloadNames: descendingNames("workload", over),
		PlatformTypes: descendingNames("platform", over),
	}
	reader := graph.FakeRepoGraphReader{}
	params := map[string]any{"repo_id": "repository:repo-a"}

	workloads, workloadsTruncated, err := queryRepositoryStoryWorkloadNames(t.Context(), reader, params, nil, summary)
	if err != nil {
		t.Fatalf("workload names: %v", err)
	}
	if len(workloads) != repositoryStoryStringRowLimit || !workloadsTruncated || workloads[0] != "workload-0000" {
		t.Fatalf("workloads len=%d truncated=%v first=%q, want %d/true/workload-0000", len(workloads), workloadsTruncated, workloads[0], repositoryStoryStringRowLimit)
	}
	platforms, platformsTruncated, err := queryRepositoryStoryPlatformTypes(t.Context(), reader, params, nil, summary)
	if err != nil {
		t.Fatalf("platform types: %v", err)
	}
	if len(platforms) != repositoryStoryStringRowLimit || !platformsTruncated || platforms[0] != "platform-0000" {
		t.Fatalf("platforms len=%d truncated=%v first=%q, want %d/true/platform-0000", len(platforms), platformsTruncated, platforms[0], repositoryStoryStringRowLimit)
	}
}

func TestStoryReadModelPathsUnderCapKeepOrderAndAreNotTruncated(t *testing.T) {
	t.Parallel()

	summary := &repository.RepositoryReadModelSummary{Available: true, WorkloadNames: []string{"z", "a"}}
	got, truncated, err := queryRepositoryStoryWorkloadNames(t.Context(), graph.FakeRepoGraphReader{}, nil, nil, summary)
	if err != nil || truncated || len(got) != 2 || got[0] != "z" {
		t.Fatalf("got=%v truncated=%v err=%v, want unchanged [z a] not truncated", got, truncated, err)
	}
}

func TestStoryLanguagesFromCoverageCapAndDisclose(t *testing.T) {
	t.Parallel()

	coverage := &querycontract.RepositoryContentCoverage{
		Available: true,
		Languages: coverageLanguageRows(repositoryStoryStringRowLimit + 4),
	}
	got, truncated, err := queryRepositoryStoryLanguages(t.Context(), graph.FakeRepoGraphReader{}, nil, nil, coverage)
	if err != nil {
		t.Fatalf("languages: %v", err)
	}
	want := fmt.Sprintf("lang-%04d", repositoryStoryStringRowLimit+3)
	if len(got) != repositoryStoryStringRowLimit || !truncated || got[0] != want {
		t.Fatalf("languages len=%d truncated=%v first=%q, want %d/true/%s", len(got), truncated, got[0], repositoryStoryStringRowLimit, want)
	}
}
