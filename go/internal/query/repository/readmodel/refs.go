// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
)

// Ref is one source-backed repository branch/ref head. It is an
// alias onto querycontract so the shared ContentStore double can name it from
// outside this package (#6060).
type Ref = repository.RepositoryRef

type repositoryRefLister interface {
	ListRepositoryRefs(context.Context, string) ([]repository.RepositoryRef, error)
}

// Refs lists every source-backed branch/tag ref store has recorded for
// repoID, unpaged: callers that need the true default branch or a scan by
// ref name/SHA (RefsDefaultBranch, ValidateSelectedRepositoryRef) need the
// full list, not a page of it. It returns (nil, nil), not an error, when
// store is nil or does not implement repositoryRefLister.
func Refs(ctx context.Context, store querycontract.ContentStore, repoID string) ([]repository.RepositoryRef, error) {
	if store == nil {
		return nil, nil
	}
	lister, ok := store.(repositoryRefLister)
	if !ok {
		return nil, nil
	}
	return lister.ListRepositoryRefs(ctx, repoID)
}

// RefsDefaultBranch returns the trimmed name of the ref in refs marked
// Default, or "" when refs carries no default (an empty or all-tag list).
// It scans by the Default flag, not position, so callers may reorder refs
// (for paging, for example) without affecting the result.
func RefsDefaultBranch(refs []repository.RepositoryRef) string {
	for _, ref := range refs {
		if ref.Default {
			return strings.TrimSpace(ref.Name)
		}
	}
	return ""
}

// RefEntry builds the wire entry for one repository ref.
// includeDefault controls whether the is_default field appears;
// branches always include it (legacy contract), tags never include it.
func RefEntry(ref repository.RepositoryRef, includeDefault bool) map[string]any {
	entry := map[string]any{
		"name":     ref.Name,
		"kind":     ref.Kind,
		"head_sha": ref.HeadSHA,
	}
	if includeDefault {
		entry["is_default"] = ref.Default
	}
	if !ref.ObservedAt.IsZero() {
		entry["observed_at"] = querycontract.FormatCoverageTimestamp(ref.ObservedAt)
	}
	if !ref.IndexedAt.IsZero() {
		entry["last_indexed_at"] = querycontract.FormatCoverageTimestamp(ref.IndexedAt)
	}
	return entry
}

// Ref conflict codes extend the query error vocabulary
// (querycontract.ErrorCode) for the repository routes that accept a ref
// selector. Both answer HTTP 409 and are distinct from the ambiguous selector
// code, so a caller branches on the code alone (#12492).
const (
	// RefNotIndexedCode: the selector names a captured source ref, but its
	// head is not the commit the content store holds. This is the state of a
	// branch whose head moved ahead of the indexed snapshot.
	RefNotIndexedCode querycontract.ErrorCode = "ref_not_indexed"
	// RefMetadataUnavailableCode: the repository has no captured source refs,
	// so the selector cannot be checked against the indexed commit.
	RefMetadataUnavailableCode querycontract.ErrorCode = "ref_metadata_unavailable"
)

// RefConflictCodes returns the ref conflict codes in a fixed order. The
// OpenAPI RepositoryRefConflictError schema enumerates exactly these.
func RefConflictCodes() []querycontract.ErrorCode {
	return []querycontract.ErrorCode{RefNotIndexedCode, RefMetadataUnavailableCode}
}

// Fixed caller-facing messages for a rejected ref selector.
const (
	refNotIndexedMessage          = "selected ref is not indexed"
	refMetadataUnavailableMessage = "repository branch metadata unavailable; selected ref cannot be verified"
	refNotFoundMessage            = "ref not found"
)

// RefVerdict is ValidateSelectedRepositoryRef's answer for one ref selector.
// The zero value means the selector is served from the indexed commit.
type RefVerdict struct {
	// Status is 0 when the selector is accepted, otherwise the HTTP status
	// to answer: 404 for a ref no captured source ref names, 409 for a
	// conflict.
	Status int
	// Code is the stable conflict code; it is empty unless Status is 409.
	Code querycontract.ErrorCode
	// Message is the fixed caller-facing text for a rejected selector.
	Message string
	// RequestedRef is the trimmed selector the caller sent.
	RequestedRef string
	// RequestedRefHeadSHA is the head commit of the captured source ref the
	// selector matched; it is empty when no ref matched.
	RequestedRefHeadSHA string
	// IndexedRef is the commit the content store holds, the one a read
	// without a ref selector serves. It is empty when the content store
	// recorded no commit.
	IndexedRef string
}

// Rejected reports whether the selector cannot be served and the caller must
// answer Status instead of the read.
func (v RefVerdict) Rejected() bool {
	return v.Status != 0
}

// ConflictDetails renders the structured packet a 409 answer carries:
// requested_ref and indexed_ref always, and requested_ref_head_sha when the
// selector matched a captured source ref with a recorded head. Repeating the
// request without a ref selector serves the commit indexed_ref names.
func (v RefVerdict) ConflictDetails() map[string]any {
	details := map[string]any{
		"requested_ref": v.RequestedRef,
		"indexed_ref":   v.IndexedRef,
	}
	if v.RequestedRefHeadSHA != "" {
		details["requested_ref_head_sha"] = v.RequestedRefHeadSHA
	}
	return details
}

// ValidateSelectedRepositoryRef checks that requestedRef (a branch/tag name
// or commit SHA) names a ref indexed at indexedCommit. It returns the zero
// RefVerdict when the request selects nothing (requestedRef is blank) or
// already names indexedCommit directly; a read without a ref selector is never
// rejected, so it serves the indexed snapshot even while a branch head is
// ahead of it. Otherwise it fetches store's full ref list via Refs and matches
// requestedRef against each ref's Name or HeadSHA; one match at indexedCommit
// accepts the selector. Matches that all differ from indexedCommit, or no
// match at all, are a caller-facing failure: the verdict carries a non-zero
// HTTP status (404 unmatched, 409 matched-but-stale or ref metadata
// unavailable), the conflict code, and a fixed message, with a nil error —
// the error return is reserved for the underlying Refs lookup failing.
func ValidateSelectedRepositoryRef(
	ctx context.Context,
	store querycontract.ContentStore,
	repoID string,
	requestedRef string,
	indexedCommit string,
) (RefVerdict, error) {
	requestedRef = strings.TrimSpace(requestedRef)
	if requestedRef == "" {
		return RefVerdict{}, nil
	}
	if indexedCommit != "" && requestedRef == indexedCommit {
		return RefVerdict{}, nil
	}

	refs, err := Refs(ctx, store, repoID)
	if err != nil {
		return RefVerdict{}, err
	}
	rejected := RefVerdict{RequestedRef: requestedRef, IndexedRef: indexedCommit}
	if len(refs) == 0 {
		rejected.Status = http.StatusConflict
		rejected.Code = RefMetadataUnavailableCode
		rejected.Message = refMetadataUnavailableMessage
		return rejected, nil
	}

	// A name can match more than one captured ref (a branch and a tag of the
	// same name), so every match is checked before the selector is rejected:
	// one match at the indexed commit is enough to serve it. The first stale
	// match, in the store's default-first order, names the head reported.
	matchedStale := false
	staleHeadSHA := ""
	for _, ref := range refs {
		if requestedRef != ref.Name && requestedRef != ref.HeadSHA {
			continue
		}
		if ref.HeadSHA == indexedCommit {
			return RefVerdict{}, nil
		}
		if !matchedStale {
			matchedStale = true
			staleHeadSHA = ref.HeadSHA
		}
	}
	if matchedStale {
		rejected.Status = http.StatusConflict
		rejected.Code = RefNotIndexedCode
		rejected.Message = refNotIndexedMessage
		rejected.RequestedRefHeadSHA = staleHeadSHA
		return rejected, nil
	}
	rejected.Status = http.StatusNotFound
	rejected.Message = refNotFoundMessage
	return rejected, nil
}
