// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// recordingPackageRegistryGraphReader is a test double for querycontract.GraphQuery.
//
// listPackages now issues up to two Run calls: the package anchor read, then
// (when the page is non-empty) a separate scoped packageRegistryVersionCountsCypher
// read (see attachPackageVersionCounts). runRowsQueue lets a test supply a
// distinct result per call, in order; once exhausted (or if never set), Run
// falls back to the single runRows value for every remaining call, which
// keeps every single-call-per-test-case (versions, dependencies, and empty
// pages that skip the count round trip) unchanged.
type recordingPackageRegistryGraphReader struct {
	runRows      []map[string]any
	runRowsQueue [][]map[string]any
	// errByCall maps a 1-based Run call index to an error to return on that
	// call. A nil map (the default) never injects an error, so it leaves every
	// existing test unchanged; it exists to exercise the second (version-count)
	// round trip's failure path that listPackages added.
	errByCall   map[int]error
	callCount   int
	lastCypher  string
	lastParams  map[string]any
	cypherCalls []string
	paramsCalls []map[string]any
	sawDeadline bool
}

func (r *recordingPackageRegistryGraphReader) Run(
	ctx context.Context,
	cypher string,
	params map[string]any,
) ([]map[string]any, error) {
	r.callCount++
	r.lastCypher = cypher
	r.lastParams = params
	r.cypherCalls = append(r.cypherCalls, cypher)
	r.paramsCalls = append(r.paramsCalls, params)
	_, r.sawDeadline = ctx.Deadline()
	if err := r.errByCall[r.callCount]; err != nil {
		return nil, err
	}
	if len(r.runRowsQueue) > 0 {
		next := r.runRowsQueue[0]
		r.runRowsQueue = r.runRowsQueue[1:]
		return next, nil
	}
	return r.runRows, nil
}

func (*recordingPackageRegistryGraphReader) RunSingle(
	context.Context,
	string,
	map[string]any,
) (map[string]any, error) {
	return nil, nil
}

func TestPackageRegistryListPackagesRequiresScopeAndLimit(t *testing.T) {
	t.Parallel()

	handler := &Handler{Neo4j: &recordingPackageRegistryGraphReader{}}
	mux := http.NewServeMux()
	handler.Mount(mux)

	for _, target := range []string{
		"/api/v0/package-registry/packages?limit=10",
		"/api/v0/package-registry/packages?ecosystem=npm",
	} {
		target := target
		t.Run(target, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, target, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			if got, want := w.Code, http.StatusBadRequest; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
			}
		})
	}
}

func TestPackageRegistryListPackagesNamesMissingEcosystem(t *testing.T) {
	t.Parallel()

	handler := &Handler{Neo4j: &recordingPackageRegistryGraphReader{}}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/package-registry/packages?name=core-api&limit=10", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusBadRequest; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if got, want := w.Body.String(), "ecosystem is required when name is provided"; !strings.Contains(got, want) {
		t.Fatalf("body = %s, want %q", got, want)
	}
}

func TestPackageRegistryListPackagesUsesIndexedPackageScopeAndTruncates(t *testing.T) {
	t.Parallel()

	reader := &recordingPackageRegistryGraphReader{
		runRowsQueue: [][]map[string]any{
			{
				{
					"package_id":         "package:npm:@eshu/core-api",
					"ecosystem":          "npm",
					"registry":           "npmjs",
					"namespace":          "@eshu",
					"normalized_name":    "core-api",
					"purl":               "pkg:npm/%40eshu/core-api",
					"bom_ref":            "pkg:npm/%40eshu/core-api",
					"package_manager":    "npm",
					"source_path":        "package.json",
					"source_specific_id": "npm:@eshu/core-api",
					"visibility":         "private",
				},
				{
					"package_id":      "package:npm:@eshu/core-api-extra",
					"ecosystem":       "npm",
					"registry":        "npmjs",
					"namespace":       "@eshu",
					"normalized_name": "core-api-extra",
					"visibility":      "private",
				},
			},
			{
				{
					"package_id":    "package:npm:@eshu/core-api",
					"version_count": int64(3),
				},
			},
		},
	}
	handler := &Handler{Neo4j: reader}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/package-registry/packages?ecosystem=npm&limit=1", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if got, want := len(reader.cypherCalls), 2; got != want {
		t.Fatalf("len(cypherCalls) = %d, want %d (anchor read + scoped version-count read); calls = %#v", got, want, reader.cypherCalls)
	}
	anchorCypher := reader.cypherCalls[0]
	for _, fragment := range []string{
		"MATCH (p:Package {ecosystem: $ecosystem})",
		"RETURN p.uid AS package_id",
		"p.purl AS purl",
		"p.bom_ref AS bom_ref",
		"p.package_manager AS package_manager",
		"ORDER BY p.ecosystem, p.normalized_name, p.uid",
		"LIMIT $limit",
	} {
		if !strings.Contains(anchorCypher, fragment) {
			t.Fatalf("anchor cypher = %q, want fragment %q", anchorCypher, fragment)
		}
	}
	for _, forbidden := range []string{
		"OPTIONAL MATCH",
		"count(v)",
		"WITH p, count(v)",
	} {
		if strings.Contains(anchorCypher, forbidden) {
			t.Fatalf("anchor cypher = %q, must not contain %q: NornicDB's OPTIONAL MATCH + count(v) silently drops every zero-version package instead of returning version_count 0 (docs/public/reference/nornicdb-pitfalls.md)", anchorCypher, forbidden)
		}
	}
	if _, ok := reader.paramsCalls[0]["name"]; ok {
		t.Fatalf("params[name] = %#v, want absent for ecosystem-only scan", reader.paramsCalls[0]["name"])
	}
	if got, want := reader.paramsCalls[0]["limit"], 2; got != want {
		t.Fatalf("params[limit] = %#v, want %#v", got, want)
	}

	countCypher := reader.cypherCalls[1]
	for _, fragment := range []string{
		"MATCH (v:PackageVersion) WHERE v.package_id IN $package_ids",
		"WITH v.package_id AS package_id, count(v) AS version_count",
		"WHERE package_id IS NOT NULL",
		"RETURN package_id, version_count",
	} {
		if !strings.Contains(countCypher, fragment) {
			t.Fatalf("count cypher = %q, want fragment %q", countCypher, fragment)
		}
	}
	countIDs, _ := reader.paramsCalls[1]["package_ids"].([]string)
	if got, want := countIDs, []string{"package:npm:@eshu/core-api"}; !equalStringSlices(got, want) {
		t.Fatalf("count params[package_ids] = %#v, want %#v (only the truncated page's package, not the dropped extra)", got, want)
	}

	var resp struct {
		Packages  []PackageResult `json:"packages"`
		Count     int             `json:"count"`
		Limit     int             `json:"limit"`
		Truncated bool            `json:"truncated"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if got, want := len(resp.Packages), 1; got != want {
		t.Fatalf("len(packages) = %d, want %d", got, want)
	}
	if got, want := resp.Packages[0].PackageID, "package:npm:@eshu/core-api"; got != want {
		t.Fatalf("package_id = %q, want %q", got, want)
	}
	if got, want := resp.Packages[0].PURL, "pkg:npm/%40eshu/core-api"; got != want {
		t.Fatalf("purl = %q, want %q", got, want)
	}
	if got, want := resp.Packages[0].BOMRef, "pkg:npm/%40eshu/core-api"; got != want {
		t.Fatalf("bom_ref = %q, want %q", got, want)
	}
	if got, want := resp.Packages[0].PackageManager, "npm"; got != want {
		t.Fatalf("package_manager = %q, want %q", got, want)
	}
	if got, want := resp.Packages[0].SourcePath, "package.json"; got != want {
		t.Fatalf("source_path = %q, want %q", got, want)
	}
	if got, want := resp.Packages[0].SourceSpecificID, "npm:@eshu/core-api"; got != want {
		t.Fatalf("source_specific_id = %q, want %q", got, want)
	}
	if got, want := resp.Packages[0].VersionCount, 3; got != want {
		t.Fatalf("version_count = %d, want %d (from the scoped count read, not the anchor row)", got, want)
	}
	if !resp.Truncated {
		t.Fatal("truncated = false, want true")
	}
}

// TestPackageRegistryListPackagesReturns500WhenVersionCountReadFails covers the
// failure path of the second (version-count) round trip that this handler
// added. A backend error resolving HAS_VERSION counts must surface as a 500,
// not be swallowed into a page with silently-wrong (zero) counts.
func TestPackageRegistryListPackagesReturns500WhenVersionCountReadFails(t *testing.T) {
	t.Parallel()

	reader := &recordingPackageRegistryGraphReader{
		runRowsQueue: [][]map[string]any{
			{
				{
					"package_id":      "package:npm:@eshu/core-api",
					"ecosystem":       "npm",
					"normalized_name": "core-api",
				},
			},
		},
		// Anchor read (call 1) succeeds; the version-count read (call 2) fails.
		errByCall: map[int]error{2: errors.New("nornicdb: version-count read failed")},
	}
	handler := &Handler{Neo4j: reader}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/package-registry/packages?ecosystem=npm&limit=10", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusInternalServerError; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if got, want := len(reader.cypherCalls), 2; got != want {
		t.Fatalf("len(cypherCalls) = %d, want %d (anchor read + failed version-count read)", got, want)
	}
	if strings.Contains(w.Body.String(), "nornicdb") || !strings.Contains(w.Body.String(), packageRegistryPackageVersionCountsFailedMessage) {
		t.Fatalf("body = %s, want the fixed %q without the backend error text (#7674)",
			w.Body.String(), packageRegistryPackageVersionCountsFailedMessage)
	}
}

func TestPackageRegistryListVersionsRequiresPackageScopeAndLimit(t *testing.T) {
	t.Parallel()

	handler := &Handler{Neo4j: &recordingPackageRegistryGraphReader{}}
	mux := http.NewServeMux()
	handler.Mount(mux)

	for _, target := range []string{
		"/api/v0/package-registry/versions?limit=10",
		"/api/v0/package-registry/versions?package_id=package:npm:@eshu/core-api",
	} {
		target := target
		t.Run(target, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, target, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			if got, want := w.Code, http.StatusBadRequest; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
			}
		})
	}
}

func TestPackageRegistryListVersionsUsesPackageUIDAnchor(t *testing.T) {
	t.Parallel()

	reader := &recordingPackageRegistryGraphReader{
		runRows: []map[string]any{
			{
				"version_id":      "package:npm:@eshu/core-api@1.0.0",
				"package_id":      "package:npm:@eshu/core-api",
				"version":         "1.0.0",
				"purl":            "pkg:npm/%40eshu/core-api@1.0.0",
				"bom_ref":         "pkg:npm/%40eshu/core-api@1.0.0",
				"package_manager": "npm",
				"published_at":    time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
				"is_yanked":       false,
				"is_unlisted":     false,
				"is_deprecated":   false,
			},
		},
	}
	handler := &Handler{Neo4j: reader}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/package-registry/versions?package_id=package:npm:@eshu/core-api&limit=10",
		nil,
	)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	for _, fragment := range []string{
		"MATCH (p:Package {uid: $package_id})-[:HAS_VERSION]->(v:PackageVersion)",
		"v.purl AS purl",
		"v.bom_ref AS bom_ref",
		"v.package_manager AS package_manager",
		"ORDER BY v.version, v.uid",
		"LIMIT $limit",
	} {
		if !strings.Contains(reader.lastCypher, fragment) {
			t.Fatalf("cypher = %q, want fragment %q", reader.lastCypher, fragment)
		}
	}
	if got, want := reader.lastParams["limit"], 11; got != want {
		t.Fatalf("params[limit] = %#v, want %#v", got, want)
	}

	var resp struct {
		Versions []VersionResult `json:"versions"`
		Count    int             `json:"count"`
		Limit    int             `json:"limit"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if got, want := resp.Count, 1; got != want {
		t.Fatalf("count = %d, want %d", got, want)
	}
	if got, want := resp.Versions[0].VersionID, "package:npm:@eshu/core-api@1.0.0"; got != want {
		t.Fatalf("version_id = %q, want %q", got, want)
	}
	if got, want := resp.Versions[0].PURL, "pkg:npm/%40eshu/core-api@1.0.0"; got != want {
		t.Fatalf("purl = %q, want %q", got, want)
	}
	if got, want := resp.Versions[0].BOMRef, "pkg:npm/%40eshu/core-api@1.0.0"; got != want {
		t.Fatalf("bom_ref = %q, want %q", got, want)
	}
	if got, want := resp.Versions[0].PackageManager, "npm"; got != want {
		t.Fatalf("package_manager = %q, want %q", got, want)
	}
	if got, want := resp.Versions[0].PublishedAt, "2026-05-01T00:00:00Z"; got != want {
		t.Fatalf("published_at = %q, want %q", got, want)
	}
}

func TestPackageRegistryCursorPaginationAndMetadata(t *testing.T) {
	t.Parallel()

	t.Run("packages cursor pagination and metadata", func(t *testing.T) {
		t.Parallel()

		reader := &recordingPackageRegistryGraphReader{
			runRowsQueue: [][]map[string]any{
				{
					{"package_id": "pkg:npm:alpha", "ecosystem": "npm", "normalized_name": "alpha"},
					{"package_id": "pkg:npm:beta", "ecosystem": "npm", "normalized_name": "beta"},
				},
				{},
				{
					{"package_id": "pkg:npm:beta", "ecosystem": "npm", "normalized_name": "beta"},
				},
				{},
			},
		}
		handler := &Handler{Neo4j: reader}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req1 := httptest.NewRequest(http.MethodGet, "/api/v0/package-registry/packages?ecosystem=npm&limit=1", nil)
		w1 := httptest.NewRecorder()
		mux.ServeHTTP(w1, req1)
		if w1.Code != http.StatusOK {
			t.Fatalf("page 1 status = %d, body = %s", w1.Code, w1.Body.String())
		}
		var page1 struct {
			Packages   []PackageResult `json:"packages"`
			Truncated  bool            `json:"truncated"`
			NextCursor string          `json:"next_cursor"`
			Pagination struct {
				Mode        string         `json:"mode"`
				Returned    int            `json:"returned"`
				Limit       int            `json:"limit"`
				TotalCount  int            `json:"total_count"`
				Accuracy    string         `json:"total_count_accuracy"`
				CurrentPage int            `json:"current_page"`
				HasMore     bool           `json:"has_more"`
				NextArgs    map[string]any `json:"next_args"`
			} `json:"pagination"`
		}
		if err := json.Unmarshal(w1.Body.Bytes(), &page1); err != nil {
			t.Fatalf("unmarshal page 1: %v", err)
		}
		if !page1.Truncated || page1.NextCursor == "" {
			t.Fatalf("page 1 truncated=%v next_cursor=%q, want true and non-empty", page1.Truncated, page1.NextCursor)
		}
		if page1.Pagination.Mode != "cursor" || !page1.Pagination.HasMore || page1.Pagination.CurrentPage != 1 || page1.Pagination.Accuracy != "lower_bound" {
			t.Fatalf("page 1 pagination = %+v", page1.Pagination)
		}
		if got, _ := page1.Pagination.NextArgs["cursor"].(string); got != page1.NextCursor {
			t.Fatalf("page 1 pagination.next_args[cursor] = %q, want %q", got, page1.NextCursor)
		}

		// Mismatched ecosystem filter with cursor must 400.
		badReq := httptest.NewRequest(http.MethodGet, "/api/v0/package-registry/packages?ecosystem=pypi&limit=1&cursor="+page1.NextCursor, nil)
		badW := httptest.NewRecorder()
		mux.ServeHTTP(badW, badReq)
		if badW.Code != http.StatusBadRequest {
			t.Fatalf("mismatched cursor status = %d, want 400; body = %s", badW.Code, badW.Body.String())
		}

		// Page 2 with matching cursor.
		req2 := httptest.NewRequest(http.MethodGet, "/api/v0/package-registry/packages?ecosystem=npm&limit=1&cursor="+page1.NextCursor, nil)
		w2 := httptest.NewRecorder()
		mux.ServeHTTP(w2, req2)
		if w2.Code != http.StatusOK {
			t.Fatalf("page 2 status = %d, body = %s", w2.Code, w2.Body.String())
		}
		var page2 struct {
			Packages   []PackageResult `json:"packages"`
			Truncated  bool            `json:"truncated"`
			NextCursor string          `json:"next_cursor"`
			Pagination struct {
				Mode        string `json:"mode"`
				CurrentPage int    `json:"current_page"`
				HasMore     bool   `json:"has_more"`
			} `json:"pagination"`
		}
		if err := json.Unmarshal(w2.Body.Bytes(), &page2); err != nil {
			t.Fatalf("unmarshal page 2: %v", err)
		}
		if page2.Truncated || page2.NextCursor != "" || page2.Pagination.HasMore || page2.Pagination.CurrentPage != 0 {
			t.Fatalf("page 2 = %+v", page2)
		}
	})

	t.Run("versions cursor pagination and metadata", func(t *testing.T) {
		t.Parallel()

		reader := &recordingPackageRegistryGraphReader{
			runRowsQueue: [][]map[string]any{
				{
					{"version_id": "v1", "package_id": "pkg:1", "version": "1.0.0"},
					{"version_id": "v2", "package_id": "pkg:1", "version": "2.0.0"},
				},
				{
					{"version_id": "v2", "package_id": "pkg:1", "version": "2.0.0"},
				},
			},
		}
		handler := &Handler{Neo4j: reader}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req1 := httptest.NewRequest(http.MethodGet, "/api/v0/package-registry/versions?package_id=pkg:1&limit=1", nil)
		w1 := httptest.NewRecorder()
		mux.ServeHTTP(w1, req1)
		if w1.Code != http.StatusOK {
			t.Fatalf("versions page 1 status = %d, body = %s", w1.Code, w1.Body.String())
		}
		var page1 struct {
			NextCursor string `json:"next_cursor"`
			Pagination struct {
				Mode     string         `json:"mode"`
				HasMore  bool           `json:"has_more"`
				NextArgs map[string]any `json:"next_args"`
			} `json:"pagination"`
		}
		if err := json.Unmarshal(w1.Body.Bytes(), &page1); err != nil {
			t.Fatalf("unmarshal versions page 1: %v", err)
		}
		if page1.NextCursor == "" || !page1.Pagination.HasMore {
			t.Fatalf("versions page 1 = %+v", page1)
		}

		req2 := httptest.NewRequest(http.MethodGet, "/api/v0/package-registry/versions?package_id=pkg:1&limit=1&cursor="+page1.NextCursor, nil)
		w2 := httptest.NewRecorder()
		mux.ServeHTTP(w2, req2)
		if w2.Code != http.StatusOK {
			t.Fatalf("versions page 2 status = %d, body = %s", w2.Code, w2.Body.String())
		}
	})
}
