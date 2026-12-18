// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package querycontract

import "context"

// PagedContentSearcher is implemented by content stores that can push offset
// and multi-repo scope into SQL instead of paginating in handler memory.
//
// It lives in querycontract (rather than beside its callers) so the
// contentread handler family (#6060 lane B1) can assert it from another
// package: Go qualifies an unexported method name by its declaring package
// for interface satisfaction, and the request type the old root-local
// interface took is likewise unexported, so a root-local interface could
// never be satisfied across the package boundary -- only silently missed,
// falling back to the slower per-request search loop. Decomposed primitive
// parameters keep every signature element exported, so root's ContentReader
// still satisfies this interface while living in a different package than
// the handlers that assert it.
//
// Exactly one of repoID / repoIDs selects the scope: a non-empty repoID
// searches one repository, a non-empty repoIDs searches that explicit set,
// and both empty searches all indexed repositories. limit carries the
// caller's probe row (request limit + 1); offset is the zero-based SQL
// offset.
type PagedContentSearcher interface {
	SearchFiles(ctx context.Context, repoID string, repoIDs []string, pattern string, limit, offset int) ([]FileContent, error)
	SearchEntities(ctx context.Context, repoID string, repoIDs []string, pattern string, limit, offset int) ([]EntityContent, error)
}

// Partial-search reasons carried in SearchPartial.Reason and in the truth
// envelope's reason when a budgeted search ends before it can prove the page.
const (
	// SearchPartialCandidateBudgetExceeded means the work budget ran out before
	// the page was complete and no statement overran its own timeout by more
	// than SearchLargeDocumentOverrunMS.
	SearchPartialCandidateBudgetExceeded = "candidate_budget_exceeded"
	// SearchPartialBudgetExceededOnLargeDocument means a cancelled statement
	// ran past its timeout by more than SearchLargeDocumentOverrunMS: one
	// candidate's recheck cannot be interrupted, so a large document is the
	// likely cause.
	SearchPartialBudgetExceededOnLargeDocument = "budget_exceeded_on_large_document"
	// SearchPartialPatternHasNoTrigram means the pattern contains no
	// three-character alphanumeric run, so pg_trgm can extract no trigram
	// and the search's trigram tail cannot run as a bounded bitmap scan.
	// The walk skipped the tail and spent the whole budget in key order;
	// the answer is bounded by that stated limit, not by a cancelled
	// sequential scan (#8002).
	SearchPartialPatternHasNoTrigram = "pattern_has_no_trigram"
	// SearchLargeDocumentOverrunMS is the measured overrun above which a
	// partial result names a large document as the cause.
	SearchLargeDocumentOverrunMS = 100
	// SearchPartialHint tells the caller how to turn a partial result into an
	// exact one.
	SearchPartialHint = "add repo_id (repo_ids in the MCP tool) to scope the search"
	// SearchPartialNoProgressHint replaces the hint when the call completed no
	// window: resuming from its cursor repeats the same request.
	SearchPartialNoProgressHint = "this call scanned no rows inside the budget, so resuming from this cursor repeats the same request and will not progress: add repo_id (repo_ids in the MCP tool) to scope the search, or ask the operator to raise the server setting ESHU_CONTENT_SEARCH_BUDGET_MS"
)

// SearchCursor names the last key a budgeted search visited. A file search
// orders by repo_id then relative_path and leaves the entity parts zero; an
// entity search orders by repo_id, relative_path, start_line, then entity_id,
// because several entities share one file. A search resumed from it starts
// strictly after it.
type SearchCursor struct {
	RepoID       string `json:"repo_id"`
	RelativePath string `json:"relative_path"`
	// StartLine and EntityID extend the cursor to one entity. They are zero on
	// a file-search cursor and stay zero on the wire there (omitempty), so the
	// file-search shape is unchanged.
	StartLine int    `json:"start_line,omitempty"`
	EntityID  string `json:"entity_id,omitempty"`
}

// IsZero reports whether the cursor names no key, which starts a search at the
// first row.
func (c SearchCursor) IsZero() bool {
	return c.RepoID == "" && c.RelativePath == "" && c.StartLine == 0 && c.EntityID == ""
}

// SearchPartial is the explicit incomplete-answer marker a budgeted search
// returns instead of an error when its work budget runs out. It travels in the
// response body next to truncated=true; it never replaces the rows found.
type SearchPartial struct {
	// Reason is SearchPartialCandidateBudgetExceeded,
	// SearchPartialBudgetExceededOnLargeDocument, or
	// SearchPartialPatternHasNoTrigram.
	Reason string `json:"reason"`
	// RowsScannedInOrder counts the rows this call visited in key order, up to
	// and including Cursor; a resumed call counts from its request cursor.
	RowsScannedInOrder int `json:"rows_scanned_in_order"`
	// RowsMatched counts the matching rows found so far in key order, before
	// the request offset is applied. A client that resumes from Cursor sends
	// offset max(0, offset - RowsMatched).
	RowsMatched int `json:"rows_matched"`
	// Cursor is the last visited key; empty when no step completed.
	Cursor SearchCursor `json:"cursor"`
	// BudgetMS is the requested work budget.
	BudgetMS int64 `json:"budget_ms"`
	// ElapsedMS is the SQL wall time the server measured.
	ElapsedMS int64 `json:"elapsed_ms"`
	// OverrunMS is how far a cancelled statement ran past its own timeout; 0
	// when none did.
	OverrunMS int64 `json:"overrun_ms"`
	// Progressed is true when this call advanced the cursor past the request
	// cursor (it completed at least one window). False means the call scanned
	// nothing inside its budget: resuming from Cursor repeats the identical
	// request, so a client must stop, scope the search with repo_id, or ask
	// the operator for a larger server budget instead of resuming.
	Progressed bool `json:"progressed"`
	// Hint tells the caller how to get an exact answer.
	Hint string `json:"hint"`
}

// In-band labels for FileSearchPage.DocumentsNotSearched (#10611). The
// integer is unchanged; the label tells a wire reader what the number means:
// exact when every document was read or proven absent, partial when the
// number names unread documents, unknown when the count itself was cancelled
// and the number of unread documents is unknown, never zero.
const (
	// DocumentsNotSearchedExact marks a complete answer: nothing went unsearched.
	DocumentsNotSearchedExact = "exact"
	// DocumentsNotSearchedPartial marks a positive unread count.
	DocumentsNotSearchedPartial = "partial"
	// DocumentsNotSearchedUnknown marks the cancelled-count sentinel: the
	// number of unread documents is unknown, not zero.
	DocumentsNotSearchedUnknown = "unknown"
)

// DocumentsNotSearchedUnknownValue is the wire integer the unknown label
// derives from. It is the single definition of the sentinel: the unscoped
// walk aliases it, so the two cannot drift apart.
const DocumentsNotSearchedUnknownValue = int64(-1)

// DocumentsNotSearchedState derives the in-band label for a
// FileSearchPage.DocumentsNotSearched value: unknown for the cancelled-count
// sentinel, exact for zero, partial for a positive count. It reports false
// for any other value — only -1 is a documented negative, so a new sentinel
// must extend this function (and its guard test) instead of silently reading
// as one of the closed states.
func DocumentsNotSearchedState(notSearched int64) (string, bool) {
	switch {
	case notSearched == DocumentsNotSearchedUnknownValue:
		return DocumentsNotSearchedUnknown, true
	case notSearched == 0:
		return DocumentsNotSearchedExact, true
	case notSearched > 0:
		return DocumentsNotSearchedPartial, true
	default:
		return "", false
	}
}

// FileSearchPage is one page of an unscoped file-content search. Files holds
// the page rows in repo_id, relative_path order. More reports, for a complete
// answer, that a row exists past the page. Partial is non-nil when the budget
// ended the search first; the page is then a prefix of the exact answer.
// DocumentsNotSearched counts the documents no completed statement read: the
// rows strictly after the resume cursor on a partial page, zero on a complete
// one (#7975). A cancelled tail may have tested some of them before the
// server cut it short, but none contributed a row to the answer. -1 means the
// count statement itself was cancelled and the number is unknown, never zero;
// DocumentsNotSearchedState labels the value in-band on the wire.
type FileSearchPage struct {
	Files                []FileContent
	More                 bool
	Partial              *SearchPartial
	DocumentsNotSearched int64
}

// UnscopedFileSearcher is implemented by content stores that answer a file
// search with no repository filter inside a bounded work budget, returning a
// partial page with a cursor instead of an unbounded scan. The parameters are
// decomposed primitives for the same reason as PagedContentSearcher: an
// unexported type in the signature would silently break interface
// satisfaction across packages. limit is the page size; the store reads its
// own look-ahead row. A non-empty cursor starts the search after that key.
// A zero budgetMS uses the configured default; nonzero values must be between
// 100 and 10000 milliseconds. language and pathPrefix filter the walk (#12975).
type UnscopedFileSearcher interface {
	SearchFilesUnscoped(ctx context.Context, pattern string, limit, offset int, cursorRepoID, cursorPath string, budgetMS int, language, pathPrefix string) (FileSearchPage, error)
}

// RepoContentMatchGroup is one repository bucket returned by a grouped
// file-content search (group_by="repo_id").
type RepoContentMatchGroup struct {
	RepoID     string `json:"repo_id"`
	RepoName   string `json:"repo_name,omitempty"`
	MatchCount int64  `json:"match_count"`
}

// FileSearchGroupPage is one page of a grouped file-content search ordered by
// match_count DESC, repo_id ASC. More reports whether another bucket exists
// beyond the returned slice (via limit + 1 look-ahead). Partial is non-nil
// when an unscoped grouped query exceeded its work budget before completing.
type FileSearchGroupPage struct {
	Groups               []RepoContentMatchGroup
	More                 bool
	Partial              *SearchPartial
	DocumentsNotSearched int64
}

// GroupedFileSearcher is implemented by content stores that aggregate matching
// file counts per repository (group_by="repo_id"). When repoIDs is empty the
// query searches all repositories inside budgetMS (0 uses the default). By
// default lockfiles and oversized blobs are excluded through the source-only
// partial index; includeLockfiles searches the full index (#12975).
type GroupedFileSearcher interface {
	SearchFilesGrouped(ctx context.Context, repoIDs []string, pattern string, limit, offset, budgetMS int, includeLockfiles bool, language, pathPrefix string) (FileSearchGroupPage, error)
}

// UnorderedFileSearcher is implemented by content stores that run an unscoped
// file-content search without key ordering (order="unordered"). When pattern
// extracts a trigram it uses a bounded trigram-first query with no ORDER BY;
// otherwise it safely falls back to the ordered bounded walk.
type UnorderedFileSearcher interface {
	SearchFilesUnordered(ctx context.Context, pattern string, limit, budgetMS int, includeLockfiles bool, language, pathPrefix string) (FileSearchPage, error)
}

// EntitySearchHit is one entity row of a budgeted unscoped entity search.
// Entity carries the key-ordered row with Metadata nil; MetadataRaw is the
// undecayed metadata JSONB, which the query layer decodes through its one
// metadata decode. The split keeps the decode (including its fingerprint-key
// rule) in one place instead of copying it into the walk.
type EntitySearchHit struct {
	Entity      EntityContent
	MetadataRaw []byte
}

// EntitySearchPage is one page of an unscoped entity-content search. Entities
// holds the page rows in repo_id, relative_path, start_line, entity_id order,
// with metadata decoded. More reports, for a complete answer, that a row
// exists past the page. Partial is non-nil when the budget ended the search
// first; the page is then a prefix of the exact answer.
type EntitySearchPage struct {
	Entities []EntityContent
	More     bool
	Partial  *SearchPartial
}

// UnscopedEntitySearcher is implemented by content stores that answer an
// entity search with no repository filter inside a bounded work budget,
// returning a partial page with a cursor instead of an unbounded scan. limit
// is the page size; the store reads its own look-ahead row. A non-zero cursor
// starts the search strictly after that entity key. budgetMS overrides the
// configured budget (0 uses the default); includeLockfiles searches lockfile
// rows instead of the non-lockfile partial index; unordered selects the
// trigram-first fast path with no key order and no cursor resume (#12975).
type UnscopedEntitySearcher interface {
	SearchEntitiesUnscoped(ctx context.Context, pattern string, limit, offset int, cursor SearchCursor, budgetMS int, includeLockfiles bool, unordered bool) (EntitySearchPage, error)
}
