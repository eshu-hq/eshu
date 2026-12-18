// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package unscoped

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

// SearchOptions carries the optional filters of an unscoped content search
// (#12975). The zero value is the default fast path: lockfiles and, on the
// file fast paths, files whose stored lowercase copy exceeds 256 KiB are
// excluded through the source-only partial indexes (migrations 525 and 526);
// callers disclose that exclusion in truth.omissions.
type SearchOptions struct {
	// IncludeLockfiles searches lockfile rows (and, on the file fast paths,
	// oversized blobs) through the full trigram indexes instead of the
	// source-only partial indexes.
	IncludeLockfiles bool
	// Language, when non-empty, keeps only files whose stored language
	// equals it. File searches only.
	Language string
	// PathPrefix, when non-empty, keeps only files whose relative_path
	// starts with it. File searches only.
	PathPrefix string
}

// filterArgs returns the language and path-pattern binds the file statements
// take after their pattern and limit binds. An empty language matches every
// row through the ($n = ” OR ...) guard in the statement; the path bind is
// the escaped LIKE prefix pattern, empty when no prefix was requested.
func (o SearchOptions) filterArgs() []any {
	return []any{o.Language, o.pathPattern()}
}

// pathPattern returns the LIKE pattern for PathPrefix: the literal prefix
// escaped so %, _, and \ stay ordinary characters, plus the trailing %.
func (o SearchOptions) pathPattern() string {
	if o.PathPrefix == "" {
		return ""
	}
	return querycontract.EscapeLikeLiteral(o.PathPrefix) + "%"
}
