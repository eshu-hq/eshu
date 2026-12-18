// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentread

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestSearchFilesGroupedForwardsSourceOptionsAndDisclosesOmission pins
// #12975 at the handler: include_lockfiles, language, and path_prefix reach
// the grouped seam, and the default exclusion is disclosed in
// truth.omissions while the opt-in carries none.
func TestSearchFilesGroupedForwardsSourceOptionsAndDisclosesOmission(t *testing.T) {
	t.Parallel()

	store := &unscopedSearchStore{groupPage: querycontract.FileSearchGroupPage{
		Groups: []querycontract.RepoContentMatchGroup{{RepoID: "r1", MatchCount: 2}},
	}}
	h := &ContentHandler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rec, raw := postContentEnvelope(t, h, context.Background(), "/api/v0/content/files/search",
		`{"query":"render","group_by":"repo_id","language":"go","path_prefix":"src/"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if store.gotArg.includeLockfiles || store.gotArg.language != "go" || store.gotArg.pathPrefix != "src/" {
		t.Fatalf("grouped args = %+v, want include=false language=go path=src/", store.gotArg)
	}
	truth, _ := raw["truth"].(map[string]any)
	omissions, _ := truth["omissions"].([]any)
	if len(omissions) != 1 {
		t.Fatalf("truth.omissions = %v, want one lockfile omission; body = %s", truth["omissions"], rec.Body.String())
	}
	if detail, _ := omissions[0].(map[string]any)["detail"].(string); !strings.Contains(detail, "include_lockfiles=true") {
		t.Fatalf("omission detail = %q, want the opt-in named", detail)
	}

	rec2, raw2 := postContentEnvelope(t, h, context.Background(), "/api/v0/content/files/search",
		`{"query":"render","group_by":"repo_id","include_lockfiles":true}`)
	if rec2.Code != http.StatusOK {
		t.Fatalf("opt-in status = %d, body = %s", rec2.Code, rec2.Body.String())
	}
	if !store.gotArg.includeLockfiles {
		t.Fatalf("opt-in grouped args = %+v, want include=true", store.gotArg)
	}
	if truth2, _ := raw2["truth"].(map[string]any); truth2["omissions"] != nil {
		t.Fatalf("opt-in truth.omissions = %v, want absent", truth2["omissions"])
	}
}

// TestSearchEntitiesUnscopedUnorderedBudgetAndOmission pins entity parity:
// order="unordered" and budget_ms reach the seam, the reply echoes the
// order, and the default lockfile exclusion is disclosed.
func TestSearchEntitiesUnscopedUnorderedBudgetAndOmission(t *testing.T) {
	t.Parallel()

	store := &unscopedEntitySearchStore{page: querycontract.EntitySearchPage{
		Entities: []querycontract.EntityContent{{EntityID: "entity-1", RepoID: "r1", RelativePath: "a.go"}},
	}}
	h := &ContentHandler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rec, env := postEntitySearch(t, h, context.Background(),
		`{"query":"render","order":"unordered","budget_ms":500}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !store.gotArg.unordered || store.gotArg.budgetMS != 500 || store.gotArg.includeLockfiles {
		t.Fatalf("entity args = %+v, want unordered budget 500 include=false", store.gotArg)
	}
	if !strings.Contains(rec.Body.String(), `"order":"unordered"`) {
		t.Fatalf("body missing order echo: %s", rec.Body.String())
	}
	if len(env.Truth.Omissions) != 1 || !strings.Contains(env.Truth.Omissions[0].Detail, "include_lockfiles=true") {
		t.Fatalf("truth.omissions = %+v, want one lockfile omission", env.Truth.Omissions)
	}
}

// TestSearchEntitiesScopedBudgetRejected proves budget_ms stays unscoped-only
// on the entity route.
func TestSearchEntitiesScopedBudgetRejected(t *testing.T) {
	t.Parallel()

	store := &unscopedEntitySearchStore{}
	h := &ContentHandler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rec, _ := postEntitySearch(t, h, context.Background(),
		`{"query":"render","repo_id":"repository:r_ok","budget_ms":500}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if store.calls != 0 {
		t.Fatalf("unscoped seam called %d times for a scoped budget request", store.calls)
	}
}

// TestSearchFilesUnorderedNonTrigramNoLockfileOmission pins P2#5: a
// non-trigram order="unordered" search falls back to the ordered walk,
// which does not exclude lockfiles, so truth.omissions must not claim it
// did. A trigram unordered search keeps the omission.
func TestSearchFilesUnorderedNonTrigramNoLockfileOmission(t *testing.T) {
	t.Parallel()

	store := &unscopedSearchStore{unorderedPg: querycontract.FileSearchPage{
		Files: []querycontract.FileContent{{RepoID: "r1", RelativePath: "a.go"}},
	}}
	h := &ContentHandler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rec, env := postFileSearch(t, h, context.Background(), `{"query":"ab","order":"unordered"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("non-trigram status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if len(env.Truth.Omissions) != 0 {
		t.Fatalf("non-trigram truth.omissions = %+v, want none (fallback does not exclude lockfiles)", env.Truth.Omissions)
	}
	rec2, env2 := postFileSearch(t, h, context.Background(), `{"query":"render","order":"unordered"}`)
	if rec2.Code != http.StatusOK {
		t.Fatalf("trigram status = %d, body = %s", rec2.Code, rec2.Body.String())
	}
	if len(env2.Truth.Omissions) != 1 {
		t.Fatalf("trigram truth.omissions = %+v, want one lockfile omission", env2.Truth.Omissions)
	}
}

// TestIncludeLockfilesFalseUniformNoOp pins P2#6: explicit
// include_lockfiles:false is the default on every shape. It is accepted
// as a no-op on shapes that do not exclude lockfiles (scoped file/entity,
// unscoped ordered file, rank_cursor) and emits no truth.omissions there,
// while language stays refused on scoped file search.
func TestIncludeLockfilesFalseUniformNoOp(t *testing.T) {
	t.Parallel()

	fileStore := &unscopedSearchStore{
		page:        querycontract.FileSearchPage{Files: []querycontract.FileContent{{RepoID: "r1", RelativePath: "a.go"}}},
		unorderedPg: querycontract.FileSearchPage{Files: []querycontract.FileContent{{RepoID: "r1", RelativePath: "a.go"}}},
	}
	fh := &ContentHandler{Content: fileStore, Profile: querycontract.ProfileLocalAuthoritative}
	for name, body := range map[string]string{
		"scoped file":           `{"query":"render","repo_id":"repository:r_ok","include_lockfiles":false}`,
		"unscoped ordered file": `{"query":"render","include_lockfiles":false}`,
	} {
		rec, env := postFileSearch(t, fh, context.Background(), body)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200; body = %s", name, rec.Code, rec.Body.String())
			continue
		}
		if len(env.Truth.Omissions) != 0 {
			t.Errorf("%s: truth.omissions = %+v, want none on a non-excluding shape", name, env.Truth.Omissions)
		}
	}
	if rec, _ := postFileSearch(t, fh, context.Background(),
		`{"query":"render","repo_id":"repository:r_ok","language":"go"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("scoped language: status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}

	entityStore := &unscopedEntitySearchStore{page: querycontract.EntitySearchPage{
		Entities: []querycontract.EntityContent{{EntityID: "entity-1", RepoID: "r1", RelativePath: "a.go"}},
	}}
	eh := &ContentHandler{Content: entityStore, Profile: querycontract.ProfileLocalAuthoritative}
	rec, env := postEntitySearch(t, eh, context.Background(),
		`{"query":"render","repo_id":"repository:r_ok","include_lockfiles":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("scoped entity: status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if len(env.Truth.Omissions) != 0 {
		t.Fatalf("scoped entity: truth.omissions = %+v, want none", env.Truth.Omissions)
	}
	// rank_cursor: no hybrid ranker is configured, so the walk answers its
	// own unsupported error; include_lockfiles:false must not be the reason.
	recRank, _ := postEntitySearch(t, eh, context.Background(),
		`{"query":"render","repo_id":"repository:r_ok","rank_cursor":"start","include_lockfiles":false}`)
	if strings.Contains(recRank.Body.String(), "include_lockfiles") {
		t.Fatalf("rank_cursor must not refuse include_lockfiles:false: %s", recRank.Body.String())
	}
	if !strings.Contains(recRank.Body.String(), "rank_cursor") {
		t.Fatalf("rank_cursor body = %s, want the rank unsupported answer", recRank.Body.String())
	}
}
