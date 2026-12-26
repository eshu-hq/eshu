// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"fmt"
	"io"
	"strings"
)

func hasChangedFile(files []string, matcher func(string) bool) bool {
	for _, f := range files {
		if matcher(f) {
			return true
		}
	}
	return false
}

func isParserSource(p string) bool {
	if !strings.HasSuffix(p, ".go") {
		return false
	}
	if !strings.HasPrefix(p, "go/internal/parser/") {
		return false
	}
	if strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, "_bench_test.go") ||
		strings.Contains(p, "/testdata/") || strings.Contains(p, "/vendor/") ||
		strings.HasSuffix(p, "/doc.go") {
		return false
	}
	// Matches bash: go/internal/parser/*.go|go/internal/parser/*/*.go (1 or 2 levels).
	// Wait: bash case `go/internal/parser/*/*.go` matches any depth because `*`
	// matches `/` in shell `case`! So any .go under go/internal/parser/ matches.
	return true
}

func isParserTest(p string) bool {
	return strings.HasPrefix(p, "go/internal/parser/") && strings.HasSuffix(p, "_test.go")
}

func isParserDoc(p string) bool {
	if p == "docs/public/contributing-language-support.md" ||
		p == "docs/public/reference/language-query-dsl.md" ||
		p == "docs/public/reference/dead-code-language-maturity.md" {
		return true
	}
	return strings.HasPrefix(p, "docs/public/languages/") && strings.HasSuffix(p, ".md")
}

func isLanguageQuerySource(p string) bool {
	if !strings.HasPrefix(p, "go/internal/query/") || !strings.HasSuffix(p, ".go") {
		return false
	}
	rest := strings.TrimPrefix(p, "go/internal/query/")
	if !strings.Contains(rest, "language") {
		return false
	}
	if strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, "_bench_test.go") {
		return false
	}
	if strings.HasSuffix(p, "language_inventory.go") {
		return false
	}
	if strings.HasSuffix(p, "/content_reader_language.go") {
		return false
	}
	if strings.HasSuffix(p, "/code_dead_code_language_maturity.go") {
		return false
	}
	return true
}

func isLanguageQueryDoc(p string) bool {
	return p == "docs/public/reference/language-query-dsl.md"
}

func isDeadCodeMaturitySource(p string) bool {
	return p == "go/internal/query/codemodel/code_dead_code_language_maturity.go"
}

func isDeadCodeMaturityDoc(p string) bool {
	if p == "docs/public/reference/dead-code-language-maturity.md" {
		return true
	}
	return strings.HasPrefix(p, "docs/public/languages/") && strings.HasSuffix(p, ".md")
}

func isRelationshipSource(p string) bool {
	if !strings.HasPrefix(p, "go/internal/relationships/") || !strings.HasSuffix(p, ".go") {
		return false
	}
	if strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, "_bench_test.go") ||
		strings.Contains(p, "/testdata/") || strings.Contains(p, "/vendor/") ||
		strings.HasSuffix(p, "/doc.go") {
		return false
	}
	return true
}

func isRelationshipTest(p string) bool {
	return strings.HasPrefix(p, "go/internal/relationships/") && strings.HasSuffix(p, "_test.go")
}

func isRelationshipDoc(p string) bool {
	if p == "docs/public/guides/relationship-graphs.md" ||
		p == "docs/public/extend/community-extension-authoring.md" {
		return true
	}
	return strings.HasPrefix(p, "docs/public/reference/relationship-mapping") && strings.HasSuffix(p, ".md")
}

func validateDiffContracts(repoRoot, base string, files []string, stderr io.Writer) bool {
	ok := true

	hasNonComment := func(matcher func(string) bool) bool {
		for _, f := range files {
			if matcher(f) && !isCommentOnlyOrMoveDiff(repoRoot, base, f) {
				return true
			}
		}
		return false
	}

	if hasNonComment(isParserSource) {
		if !hasChangedFile(files, isParserTest) {
			_, _ = fmt.Fprintln(stderr, "verify-parser-relationship-kit: parser source changed without parser *_test.go coverage")
			ok = false
		}
		if !hasChangedFile(files, isParserDoc) {
			_, _ = fmt.Fprintln(stderr, "verify-parser-relationship-kit: parser source changed without language/support docs update")
			ok = false
		}
	}

	if hasNonComment(isLanguageQuerySource) {
		if !hasChangedFile(files, isLanguageQueryDoc) {
			_, _ = fmt.Fprintln(stderr, "verify-parser-relationship-kit: language query source changed without Language Query DSL or language page update")
			ok = false
		}
	}

	if hasChangedFile(files, isDeadCodeMaturitySource) {
		if !hasChangedFile(files, isDeadCodeMaturityDoc) {
			_, _ = fmt.Fprintln(stderr, "verify-parser-relationship-kit: dead-code maturity map changed without maturity/language docs update")
			ok = false
		}
	}

	if hasNonComment(isRelationshipSource) {
		if !hasChangedFile(files, isRelationshipTest) {
			_, _ = fmt.Fprintln(stderr, "verify-parser-relationship-kit: relationship source changed without relationship *_test.go coverage")
			ok = false
		}
		if !hasChangedFile(files, isRelationshipDoc) {
			_, _ = fmt.Fprintln(stderr, "verify-parser-relationship-kit: relationship source changed without relationship mapping docs update")
			ok = false
		}
	}

	return ok
}
