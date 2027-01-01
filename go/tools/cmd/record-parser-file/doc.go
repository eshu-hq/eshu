// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command record-parser-file records one source file through a pinned
// eshu-parser binary helper and writes a portable JSON fixture.
//
// The fixture wraps the parser payload in the same producer-binding envelope
// used by go/internal/testutil/recorded, with parser_version and
// parser_commit in place of a satellite version. Absolute parse-root paths
// are rewritten to {{REPO_ROOT}} so committed fixtures stay machine-portable.
//
// Usage:
//
//	record-parser-file -parser-bin <eshu-parse-one> -path <relative> -source <file> -out <fixture.json>
package main
