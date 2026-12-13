// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func coverageLanguageRows(n int) []querycontract.RepositoryLanguageCount {
	rows := make([]querycontract.RepositoryLanguageCount, 0, n)
	// Ascending file_count so the cap must sort descending before it cuts.
	for i := 0; i < n; i++ {
		rows = append(rows, querycontract.RepositoryLanguageCount{
			Language:  fmt.Sprintf("lang-%04d", i),
			FileCount: i + 1,
		})
	}
	return rows
}

func TestRepositoryCoverageResponseCapsLanguagesAndDiscloses(t *testing.T) {
	t.Parallel()

	total := StatsItemLimit + 9
	response := repositoryCoverageResponse(
		"repository:repo-a",
		repositoryGraphCoverageStats{},
		querycontract.RepositoryContentCoverage{
			Available:     true,
			FileCount:     total,
			Languages:     coverageLanguageRows(total),
			FileIndexedAt: time.Unix(1, 0),
		},
		"",
	)
	languages := response["languages"].([]map[string]any)
	if len(languages) != StatsItemLimit {
		t.Fatalf("languages = %d, want %d", len(languages), StatsItemLimit)
	}
	if first := languages[0]["language"]; first != fmt.Sprintf("lang-%04d", total-1) {
		t.Fatalf("first kept language = %v, want the highest file_count", first)
	}
	if response["languages_truncated"] != true {
		t.Fatalf("languages_truncated = %v, want true", response["languages_truncated"])
	}
}

func TestRepositoryCoverageResponseLanguagesUnderCapNotTruncated(t *testing.T) {
	t.Parallel()

	response := repositoryCoverageResponse(
		"repository:repo-a",
		repositoryGraphCoverageStats{},
		querycontract.RepositoryContentCoverage{Available: true, Languages: coverageLanguageRows(3)},
		"",
	)
	if got := len(response["languages"].([]map[string]any)); got != 3 {
		t.Fatalf("languages = %d, want 3", got)
	}
	if response["languages_truncated"] != false {
		t.Fatalf("languages_truncated = %v, want false", response["languages_truncated"])
	}
}
