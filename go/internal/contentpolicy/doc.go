// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package contentpolicy holds the generated default content-store path
// pattern and its SHA-256 digest used by pure-Go Eshu core binaries (such as
// cmd/reducer) without importing internal/parser or tree-sitter.
//
// The pattern mirrors parser.DefaultRegistry().ContentStorePathPattern() and
// is pinned against drift by TestDefaultContentStorePathPatternMatchesGenerated
// in go/internal/parser/registry_content_store_paths_test.go.
package contentpolicy
