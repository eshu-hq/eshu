// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package contentpolicy holds the generated default content-store path
// pattern and its SHA-256 digest used by pure-Go Eshu core binaries (such as
// cmd/reducer) without importing internal/parser or tree-sitter.
//
// The pattern mirrors eshu-parser's Registry.ContentStorePathPattern() and its
// SHA-256 digest is verified at startup against the external eshu-collector-git
// satellite (`version --json`) by internal/collector/gitsatellite.
package contentpolicy
