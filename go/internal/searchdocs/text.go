// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package searchdocs

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

func contentHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// DocumentText returns the searchable text projected from doc. Persisted vector
// builders and search-document writers use this helper so embedding inputs and
// content hashes stay byte-identical.
func DocumentText(doc Document) string {
	parts := []string{doc.Title, doc.ContextText, doc.Path}
	parts = append(parts, doc.Labels...)
	return canonicalUTF8(strings.Join(parts, " "))
}

// DocumentContentHash returns the SHA-256 hash of DocumentText(doc).
func DocumentContentHash(doc Document) string {
	return contentHash(DocumentText(doc))
}

// TermKey returns a bounded stable key for one BM25 term in persisted indexes.
func TermKey(term string) string {
	return contentHash(term)
}
