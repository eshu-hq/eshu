// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package querycontract

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

type stubFastPathSearcher struct {
	groupedPage   FileSearchGroupPage
	unorderedPage FileSearchPage
	gotRepoIDs    []string
	gotPattern    string
	gotLimit      int
	gotOffset     int
	gotBudgetMS   int
}

func (s *stubFastPathSearcher) SearchFilesGrouped(
	_ context.Context,
	repoIDs []string,
	pattern string,
	limit, offset, budgetMS int,
	_ bool, _, _ string,
) (FileSearchGroupPage, error) {
	s.gotRepoIDs = repoIDs
	s.gotPattern = pattern
	s.gotLimit = limit
	s.gotOffset = offset
	s.gotBudgetMS = budgetMS
	return s.groupedPage, nil
}

func (s *stubFastPathSearcher) SearchFilesUnordered(
	_ context.Context,
	pattern string,
	limit, budgetMS int,
	_ bool, _, _ string,
) (FileSearchPage, error) {
	s.gotPattern = pattern
	s.gotLimit = limit
	s.gotBudgetMS = budgetMS
	return s.unorderedPage, nil
}

func TestRepoContentMatchGroupJSONContract(t *testing.T) {
	t.Parallel()

	withName, err := json.Marshal(RepoContentMatchGroup{
		RepoID:     "repo-1",
		RepoName:   "alpha",
		MatchCount: 7,
	})
	if err != nil {
		t.Fatalf("marshal with RepoName: %v", err)
	}
	var gotWithName map[string]any
	if err := json.Unmarshal(withName, &gotWithName); err != nil {
		t.Fatalf("unmarshal with RepoName: %v", err)
	}
	wantWithName := map[string]any{"repo_id": "repo-1", "repo_name": "alpha", "match_count": float64(7)}
	if !reflect.DeepEqual(gotWithName, wantWithName) {
		t.Fatalf("with RepoName = %#v, want %#v", gotWithName, wantWithName)
	}

	withoutName, err := json.Marshal(RepoContentMatchGroup{
		RepoID:     "repo-2",
		MatchCount: 3,
	})
	if err != nil {
		t.Fatalf("marshal without RepoName: %v", err)
	}
	var gotWithoutName map[string]any
	if err := json.Unmarshal(withoutName, &gotWithoutName); err != nil {
		t.Fatalf("unmarshal without RepoName: %v", err)
	}
	wantWithoutName := map[string]any{"repo_id": "repo-2", "match_count": float64(3)}
	if !reflect.DeepEqual(gotWithoutName, wantWithoutName) {
		t.Fatalf("without RepoName = %#v, want %#v (repo_name omitempty)", gotWithoutName, wantWithoutName)
	}
}

func TestFastPathSearcherContracts(t *testing.T) {
	t.Parallel()

	partial := &SearchPartial{
		Reason:    SearchPartialCandidateBudgetExceeded,
		BudgetMS:  250,
		ElapsedMS: 251,
	}
	stub := &stubFastPathSearcher{
		groupedPage: FileSearchGroupPage{
			Groups:               []RepoContentMatchGroup{{RepoID: "repo-a", RepoName: "alpha", MatchCount: 4}},
			More:                 true,
			Partial:              partial,
			DocumentsNotSearched: DocumentsNotSearchedUnknownValue,
		},
		unorderedPage: FileSearchPage{
			Files:                []FileContent{{RepoID: "repo-a", RelativePath: "main.go"}},
			More:                 true,
			DocumentsNotSearched: DocumentsNotSearchedUnknownValue,
		},
	}

	var grouped GroupedFileSearcher = stub
	gPage, err := grouped.SearchFilesGrouped(context.Background(), []string{"repo-a"}, "terraform", 20, 5, 250, false, "", "")
	if err != nil {
		t.Fatalf("SearchFilesGrouped error = %v", err)
	}
	if !gPage.More || gPage.Partial != partial || gPage.DocumentsNotSearched != DocumentsNotSearchedUnknownValue || len(gPage.Groups) != 1 {
		t.Fatalf("FileSearchGroupPage = %+v, unexpected fields", gPage)
	}
	if !reflect.DeepEqual(stub.gotRepoIDs, []string{"repo-a"}) || stub.gotPattern != "terraform" || stub.gotLimit != 20 || stub.gotOffset != 5 || stub.gotBudgetMS != 250 {
		t.Fatalf("grouped call args = (%v, %q, %d, %d, %d)", stub.gotRepoIDs, stub.gotPattern, stub.gotLimit, stub.gotOffset, stub.gotBudgetMS)
	}

	var unordered UnorderedFileSearcher = stub
	uPage, err := unordered.SearchFilesUnordered(context.Background(), "needle", 10, 500, false, "", "")
	if err != nil {
		t.Fatalf("SearchFilesUnordered error = %v", err)
	}
	if !uPage.More || uPage.DocumentsNotSearched != DocumentsNotSearchedUnknownValue || len(uPage.Files) != 1 {
		t.Fatalf("FileSearchPage = %+v, unexpected fields", uPage)
	}
	if stub.gotPattern != "needle" || stub.gotLimit != 10 || stub.gotBudgetMS != 500 {
		t.Fatalf("unordered call args = (%q, %d, %d)", stub.gotPattern, stub.gotLimit, stub.gotBudgetMS)
	}
}
