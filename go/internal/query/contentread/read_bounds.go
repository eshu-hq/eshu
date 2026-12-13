// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentread

import (
	"strings"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// Single-item content-read bounds protecting HTTP and MCP callers from
// unbounded file, line-range, and entity payloads.
const (
	// ContentFileReadDefaultMaxBytes is the default byte window for
	// POST /api/v0/content/files/read when max_bytes is omitted (64 KiB).
	ContentFileReadDefaultMaxBytes = 64 * 1024
	// ContentFileReadMaxBytes is the maximum byte window accepted by
	// POST /api/v0/content/files/read (1 MiB).
	ContentFileReadMaxBytes = 1024 * 1024
	// ContentFileLinesMaxSpan is the maximum number of lines returned by one
	// POST /api/v0/content/files/lines request.
	ContentFileLinesMaxSpan = 500
	// ContentEntitySourceMaxBytes caps source_cache returned by
	// POST /api/v0/content/entities/read (64 KiB).
	ContentEntitySourceMaxBytes = 64 * 1024
)

type fileContentReadResponse struct {
	querycontract.FileContent
	TotalBytes     int                  `json:"total_bytes,omitempty"`
	ByteOffset     int                  `json:"byte_offset,omitempty"`
	MaxBytes       int                  `json:"max_bytes,omitempty"`
	Truncated      bool                 `json:"truncated,omitempty"`
	NextByteOffset *int                 `json:"next_byte_offset,omitempty"`
	Pagination     *pagination.Metadata `json:"pagination,omitempty"`
}

type fileLinesReadResponse struct {
	querycontract.FileContent
	Truncated     bool `json:"truncated,omitempty"`
	NextStartLine *int `json:"next_start_line,omitempty"`
}

type entityContentReadResponse struct {
	querycontract.EntityContent
	SourceTruncated  bool `json:"source_truncated,omitempty"`
	SourceTotalBytes int  `json:"source_total_bytes,omitempty"`
	SourceMaxBytes   int  `json:"source_max_bytes,omitempty"`
}

// isValidUTF8Offset reports whether offset falls on a UTF-8 rune boundary in s
// (or at/past EOF). Non-UTF-8 byte payloads are always accepted so raw binary
// content stays readable.
func isValidUTF8Offset(s string, offset int) bool {
	if offset <= 0 || offset >= len(s) {
		return true
	}
	if utf8.RuneStart(s[offset]) {
		return true
	}
	return !utf8.ValidString(s)
}

// clipUTF8Window slices s[start:end] without splitting a multi-byte UTF-8 rune.
// When start falls inside a UTF-8 rune it backs up to the rune start; when end
// falls inside a rune and backing up reaches start (e.g. maxBytes is 1..3 on a
// wider rune), it extends end to the end of that rune so valid UTF-8 is never
// split into U+FFFD while still guaranteeing forward progress.
func clipUTF8Window(s string, start, maxBytes int) (window string, end int) {
	if start >= len(s) || maxBytes <= 0 {
		return "", min(start, len(s))
	}
	if start > 0 && !utf8.RuneStart(s[start]) && utf8.ValidString(s) {
		for start > 0 && !utf8.RuneStart(s[start]) {
			start--
		}
	}
	end = min(start+maxBytes, len(s))
	if end < len(s) && !utf8.RuneStart(s[end]) {
		adjusted := end
		for adjusted > start && !utf8.RuneStart(s[adjusted]) {
			adjusted--
		}
		if adjusted > start {
			end = adjusted
		} else {
			_, size := utf8.DecodeRuneInString(s[start:])
			end = min(start+size, len(s))
		}
	}
	return s[start:end], end
}

func boundFileContentRead(fc querycontract.FileContent, byteOffset, maxBytes int) fileContentReadResponse {
	totalBytes := len(fc.Content)
	if byteOffset == 0 && totalBytes <= maxBytes {
		return fileContentReadResponse{FileContent: fc}
	}

	window, end := clipUTF8Window(fc.Content, byteOffset, maxBytes)
	truncated := end < totalBytes
	fc.Content = window

	var nextByteOffset *int
	var nextArgs map[string]any
	if truncated && len(window) > 0 {
		next := end
		nextByteOffset = &next
		nextArgs = map[string]any{
			"byte_offset": end,
			"max_bytes":   maxBytes,
		}
	}
	pg := pagination.OffsetExact(len(window), maxBytes, byteOffset, totalBytes, truncated, "")
	pg.NextArgs = nextArgs

	return fileContentReadResponse{
		FileContent:    fc,
		TotalBytes:     totalBytes,
		ByteOffset:     byteOffset,
		MaxBytes:       maxBytes,
		Truncated:      truncated,
		NextByteOffset: nextByteOffset,
		Pagination:     &pg,
	}
}

func resolveFileLinesWindow(startLine, endLine int) (reqStart, reqEnd, effectiveStart int, clamped bool) {
	effectiveStart = startLine
	if effectiveStart < 1 {
		effectiveStart = 1
	}
	// Preserve explicit inverted ranges (e.g. start=5, end=2) unchanged so the
	// store returns an empty slice without fabricating truncation.
	if endLine > 0 && endLine < effectiveStart {
		return startLine, endLine, effectiveStart, false
	}
	if endLine <= 0 || endLine-effectiveStart+1 > ContentFileLinesMaxSpan {
		clampedEnd := effectiveStart + ContentFileLinesMaxSpan - 1
		// Request one lookahead line so we can tell exact truncation from EOF.
		return effectiveStart, clampedEnd + 1, effectiveStart, true
	}
	return startLine, endLine, effectiveStart, false
}

func splitFileLines(content string) []string {
	if content == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
}

func boundFileLinesRead(fc querycontract.FileContent, effectiveStart int, clamped bool) fileLinesReadResponse {
	if !clamped {
		return fileLinesReadResponse{FileContent: fc}
	}
	lines := splitFileLines(fc.Content)
	if fc.LineCount > ContentFileLinesMaxSpan || len(lines) > ContentFileLinesMaxSpan {
		if len(lines) > ContentFileLinesMaxSpan {
			lines = lines[:ContentFileLinesMaxSpan]
			fc.Content = strings.Join(lines, "\n")
		}
		fc.LineCount = ContentFileLinesMaxSpan
		next := effectiveStart + ContentFileLinesMaxSpan
		return fileLinesReadResponse{
			FileContent:   fc,
			Truncated:     true,
			NextStartLine: &next,
		}
	}
	return fileLinesReadResponse{FileContent: fc}
}

func boundEntityContentRead(ec querycontract.EntityContent) entityContentReadResponse {
	totalBytes := len(ec.SourceCache)
	if totalBytes <= ContentEntitySourceMaxBytes {
		return entityContentReadResponse{EntityContent: ec}
	}
	clipped, _ := clipUTF8Window(ec.SourceCache, 0, ContentEntitySourceMaxBytes)
	ec.SourceCache = clipped
	return entityContentReadResponse{
		EntityContent:    ec,
		SourceTruncated:  true,
		SourceTotalBytes: totalBytes,
		SourceMaxBytes:   ContentEntitySourceMaxBytes,
	}
}
