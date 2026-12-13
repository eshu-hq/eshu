// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/repository/readmodel"
)

// repositoryTreeFileLimit bounds the number of indexed files scanned when
// building a repository file tree. The tree is derived from the Postgres
// content store (content_files), so this keeps the read bounded for very large
// repositories; callers see `truncated: true` when the cap is reached.
// TreeFileLimit bounds the indexed files scanned when listing a
// repository tree. Exported for #6060 so root tree tests can name it from
// outside this package.
const TreeFileLimit = 50000

const repositoryTreeFileLimit = TreeFileLimit

// repoFileLanguageLister is the optional content-store capability that pushes the
// language predicate and the path/ref lookup into the database, so the file cap
// applies to the matching set rather than to the whole repository. The production
// ContentReader implements it; content stores that do not are served by the in-Go
// post-cap filter fallback (correct for repositories within the cap).
type repoFileLanguageLister interface {
	ListRepoFilesByLanguage(ctx context.Context, repoID string, languages []string, pathPrefix string, limit int) ([]querycontract.FileContent, error)
	RepoFilePathContext(ctx context.Context, repoID, requestPath string) (bool, string, error)
}

// repoFilePathLister scopes unfiltered tree reads to a requested directory
// before the file cap. The context read at the repository root supplies the
// indexed ref without scanning the requested subtree a second time.
type repoFilePathLister interface {
	ListRepoFilesByPath(ctx context.Context, repoID, pathPrefix string, limit int) ([]querycontract.FileContent, error)
	RepoFilePathContext(ctx context.Context, repoID, requestPath string) (bool, string, error)
}

// getRepositoryTree returns one directory level (or the full subtree with
// ?recursive=true) of a repository's indexed files, derived from the content
// store. The directory layout is reconstructed from content_files relative
// paths; no source bytes are returned here (see the content endpoint).
//
// GET /api/v0/repositories/{repo_id}/tree?ref={ref}&path={subpath}&recursive=true
// GetRepositoryTree serves the repository file tree. It forwards to getRepositoryTree; exported for
// #6060 so the cross-family graph-read sweep tests in package query can name
// it from outside this package.
func (h *Handler) GetRepositoryTree(w http.ResponseWriter, r *http.Request) {
	h.getRepositoryTree(w, r)
}

func (h *Handler) getRepositoryTree(w http.ResponseWriter, r *http.Request) {
	repoID, ok := h.resolveRepositoryPathSelector(w, r, "platform_impact.context_overview")
	if !ok {
		return
	}

	limit, ok := querycontract.ParseBoundedLimit(w, r, readmodel.TreePageDefaultLimit, readmodel.TreePageMaxLimit)
	if !ok {
		return
	}
	var cursor *readmodel.TreePageCursor
	if raw := querycontract.QueryParam(r, "cursor"); raw != "" {
		decoded, err := readmodel.DecodeRepositoryTreePageCursor(raw, repoID)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("invalid cursor: %v", err))
			return
		}
		cursor = &decoded
	}

	ctx := r.Context()
	repoRef, _, err := h.repositoryStatsRepositoryRef(ctx, repoID)
	if err != nil {
		writeReadFailure(w, r, err, "platform_impact.context_overview", repositoryTreeLookupFailedMessage)
		return
	}
	if repoRef == nil {
		querycontract.WriteError(w, http.StatusNotFound, "repository not found")
		return
	}

	requestPath := normalizeTreePath(r.URL.Query().Get("path"))
	requestedRef := strings.TrimSpace(r.URL.Query().Get("ref"))
	recursive, _ := strconv.ParseBool(r.URL.Query().Get("recursive"))
	languageRaw := r.URL.Query().Get("language")
	languageList := repositoryTreeLanguageList(languageRaw)

	var (
		files        []querycontract.FileContent
		indexedRef   string
		truncated    bool
		matched      bool
		matchedKnown bool
		// languageFilter applies the in-Go filter only on the fallback path; the
		// pushed-down path filters in SQL and passes nil to the builder.
		languageFilter = repositoryTreeLanguageFilter(languageRaw)
	)

	if lister, ok := h.Content.(repoFileLanguageLister); ok && len(languageList) > 0 {
		// Pushed-down path: the language predicate and path/ref lookup run in the
		// content store, so the file cap applies to the matching set (correct for
		// repositories above the cap). Path existence is resolved unfiltered so a
		// real directory with zero matching-language files is an empty 200, not a
		// 404.
		exists, ref, ctxErr := lister.RepoFilePathContext(ctx, repoID, requestPath)
		if ctxErr != nil {
			writeReadFailure(w, r, ctxErr, "platform_impact.context_overview", repositoryTreePathContextFailedMessage)
			return
		}
		indexedRef = ref
		matched = requestPath == "" || exists
		matchedKnown = true
		files, err = lister.ListRepoFilesByLanguage(ctx, repoID, languageList, requestPath, repositoryTreeFileLimit+1)
		if err != nil {
			writeReadFailure(w, r, err, "platform_impact.context_overview", repositoryTreeLanguageFilesFailedMessage)
			return
		}
		languageFilter = nil
	} else if lister, ok := h.Content.(repoFilePathLister); ok && requestPath != "" && len(languageList) == 0 {
		_, indexedRef, err = lister.RepoFilePathContext(ctx, repoID, "")
		if err != nil {
			writeReadFailure(w, r, err, "platform_impact.context_overview", repositoryTreePathContextFailedMessage)
			return
		}
		files, err = lister.ListRepoFilesByPath(ctx, repoID, requestPath, repositoryTreeFileLimit+1)
		if err != nil {
			writeReadFailure(w, r, err, "platform_impact.context_overview", repositoryTreePathFilesFailedMessage)
			return
		}
		// The scoped read includes descendants only. An exact file path has no
		// children and returns 404, including for language-filtered requests.
		matched = len(files) > 0
		matchedKnown = true
	} else if h.Content != nil {
		files, err = h.Content.ListRepoFiles(ctx, repoID, repositoryTreeFileLimit+1)
		if err != nil {
			writeReadFailure(w, r, err, "platform_impact.context_overview", repositoryTreeFilesFailedMessage)
			return
		}
		indexedRef = repositoryTreeRef(files)
	}

	refVerdict, err := readmodel.ValidateSelectedRepositoryRef(ctx, h.Content, repoID, requestedRef, indexedRef)
	if err != nil {
		writeReadFailure(w, r, err, "platform_impact.context_overview", repositoryTreeRefsFailedMessage)
		return
	}
	if refVerdict.Rejected() {
		writeRefVerdict(w, r, refVerdict, "platform_impact.context_overview")
		return
	}
	sourceTruncated := len(files) > repositoryTreeFileLimit
	if sourceTruncated {
		files = files[:repositoryTreeFileLimit]
	}

	entries, builtMatched := buildRepositoryTree(files, requestPath, recursive, languageFilter)
	if !matchedKnown {
		matched = builtMatched
	}
	if requestPath != "" && !matched {
		querycontract.WriteError(w, http.StatusNotFound, "path not found")
		return
	}

	window, pageTruncated, nextCursor := readmodel.TreePageWindow(repoID, entries, cursor, limit)
	truncated = sourceTruncated || pageTruncated
	var nextArgs map[string]any
	if pageTruncated && nextCursor != "" {
		nextArgs = map[string]any{"cursor": nextCursor}
	}
	var paginationMeta pagination.Metadata
	if sourceTruncated {
		paginationMeta = pagination.CursorLowerBoundScan(len(window), limit, cursor != nil, truncated, pageTruncated, nextArgs, "")
		if cursor == nil {
			paginationMeta = paginationMeta.WithMinTotalCount(len(entries))
		}
	} else {
		paginationMeta = pagination.CursorExact(len(window), limit, len(entries), cursor != nil, pageTruncated, nextArgs, "")
	}

	response := map[string]any{
		"ref":        indexedRef,
		"path":       requestPath,
		"entries":    window,
		"count":      len(window),
		"limit":      limit,
		"truncated":  truncated,
		"pagination": paginationMeta,
	}
	if nextCursor != "" {
		response["next_cursor"] = nextCursor
	}

	querycontract.WriteSuccess(
		w,
		r,
		http.StatusOK,
		response,
		querycontract.BuildTruthEnvelope(
			h.profile(),
			"platform_impact.context_overview",
			querycontract.TruthBasisContentIndex,
			"reconstructed from bounded content-index file listing; directory layout reflects indexed paths only",
		),
	)
}

// normalizeTreePath trims surrounding whitespace and slashes so an empty,
// "/", or "cmd/app/" path all resolve to a consistent internal form.
func normalizeTreePath(raw string) string {
	return strings.Trim(strings.TrimSpace(raw), "/")
}

// repositoryTreeLanguageFilter builds the language-match set for a ?language=
// query param, or nil when the param is empty (no filtering). It reuses
// repositoryLanguageFamily so the alias expansion matches the by-language
// inventory endpoint (e.g. ?language=typescript also matches tsx, ?language=
// terraform also matches hcl/tfvars). Values are lowercased for a
// case-insensitive match against the stored file language.
func repositoryTreeLanguageFilter(raw string) map[string]bool {
	list := repositoryTreeLanguageList(raw)
	if list == nil {
		return nil
	}
	set := make(map[string]bool, len(list))
	for _, lang := range list {
		set[lang] = true
	}
	return set
}

// repositoryTreeLanguageList returns the alias-expanded, lowercased language
// family for a ?language= param, or nil when the param is empty. It is the
// single expansion both the in-Go filter (repositoryTreeLanguageFilter) and the
// pushed-down SQL predicate (ListRepoFilesByLanguage) consume, so the two paths
// match the by-language inventory endpoint identically (e.g. typescript also
// matches tsx; terraform also matches hcl/tfvars).
func repositoryTreeLanguageList(raw string) []string {
	family := repositoryLanguageFamily(raw)
	if len(family) == 0 {
		return nil
	}
	list := make([]string, 0, len(family))
	for _, lang := range family {
		list = append(list, strings.ToLower(strings.TrimSpace(lang)))
	}
	return list
}

// repositoryTreeRef returns the indexed commit SHA shared by the listed files.
// Only one commit SHA is recorded per indexed file today, so this is the single
// ref the tree was built from; it is empty when no files carry a SHA.
func repositoryTreeRef(files []querycontract.FileContent) string {
	for _, file := range files {
		if file.CommitSHA != "" {
			return file.CommitSHA
		}
	}
	return ""
}

// buildRepositoryTree reconstructs directory and file entries under requestPath
// from the flat content-store file list. It returns the entries plus whether
// requestPath actually matched any indexed file, so the caller can distinguish
// an unknown path (404) from the repository root.
//
// child_count on a directory entry is the number of descendant files under that
// directory subtree, in both single-level and recursive modes.
//
// languageFilter, when non-nil, restricts the returned files (and the directory
// child_counts) to files whose language is in the set. It is applied AFTER the
// path-prefix match so that `matched` still reflects path existence: filtering a
// real directory down to zero language matches yields an empty listing, not a 404.
func buildRepositoryTree(files []querycontract.FileContent, requestPath string, recursive bool, languageFilter map[string]bool) ([]map[string]any, bool) {
	prefix := ""
	if requestPath != "" {
		prefix = requestPath + "/"
	}

	dirCounts := map[string]int{}
	fileEntries := make([]map[string]any, 0)
	matched := requestPath == ""

	for _, file := range files {
		relativePath := file.RelativePath
		if prefix != "" && !strings.HasPrefix(relativePath, prefix) {
			continue
		}
		matched = true
		if languageFilter != nil && !languageFilter[strings.ToLower(strings.TrimSpace(file.Language))] {
			continue
		}
		remainder := strings.TrimPrefix(relativePath, prefix)
		if remainder == "" {
			continue
		}

		segments := strings.Split(remainder, "/")
		if len(segments) == 1 {
			fileEntries = append(fileEntries, repositoryTreeFileEntry(file, segments[0], relativePath))
			continue
		}

		if recursive {
			fileEntries = append(fileEntries, repositoryTreeFileEntry(file, segments[len(segments)-1], relativePath))
			// Count this file against every ancestor directory in the subtree.
			for depth := 1; depth < len(segments); depth++ {
				dirCounts[joinTreePath(requestPath, strings.Join(segments[:depth], "/"))]++
			}
			continue
		}
		// Single level: collapse everything below the first segment into a dir.
		dirCounts[joinTreePath(requestPath, segments[0])]++
	}

	dirEntries := make([]map[string]any, 0, len(dirCounts))
	for dirPath, count := range dirCounts {
		dirEntries = append(dirEntries, map[string]any{
			"name":        treeBaseName(dirPath),
			"type":        "dir",
			"path":        dirPath,
			"child_count": count,
		})
	}

	entries := append(dirEntries, fileEntries...)
	sortRepositoryTreeEntries(entries)
	return entries, matched
}

// repositoryTreeFileEntry builds one file entry, attaching size (line count)
// and language when the content store recorded them.
func repositoryTreeFileEntry(file querycontract.FileContent, name, relativePath string) map[string]any {
	entry := map[string]any{
		"name": name,
		"type": "file",
		"path": relativePath,
	}
	if file.LineCount > 0 {
		entry["size"] = file.LineCount
	}
	if file.Language != "" {
		entry["language"] = file.Language
	}
	return entry
}

// joinTreePath joins a base directory and a relative remainder, treating an
// empty base as the repository root.
func joinTreePath(base, remainder string) string {
	if base == "" {
		return remainder
	}
	return base + "/" + remainder
}

// treeBaseName returns the final path segment used as an entry's display name.
func treeBaseName(path string) string {
	if idx := strings.LastIndex(path, "/"); idx >= 0 {
		return path[idx+1:]
	}
	return path
}

// sortRepositoryTreeEntries orders directories before files, then by path, so
// the listing is deterministic for the UI and tests.
func sortRepositoryTreeEntries(entries []map[string]any) {
	sort.SliceStable(entries, func(i, j int) bool {
		left, right := entries[i], entries[j]
		leftDir := left["type"] == "dir"
		rightDir := right["type"] == "dir"
		if leftDir != rightDir {
			return leftDir
		}
		return querycontract.StringVal(left, "path") < querycontract.StringVal(right, "path")
	})
}
