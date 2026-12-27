// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !cgo

package localgraph

func nonGoExtractorForLanguage(_ string) string {
	return ExtractorLexical
}

// extractTreeSitterFile returns an empty AST under !cgo rather than silently
// mislabeling lexical output as tree_sitter. Production callers under !cgo
// route non-Go files to ExtractorLexical via nonGoExtractorForLanguage.
func extractTreeSitterFile(base extractedFile, _ []byte) extractedFile {
	return base
}
