// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package diagram

import (
	"html"
	"strings"
	"unicode"
)

// asciiTabNewlineRemover deletes the ASCII tab, LF, and CR bytes that WHATWG
// URL parsing removes from a URL before scheme matching.
var asciiTabNewlineRemover = strings.NewReplacer("\t", "", "\n", "", "\r", "")

// normalizeReference prepares one href/src/data reference value for the
// active-content scheme check. XML/HTML character references are decoded
// first (&#x09; is a tab inside an XML attribute value), leading and
// trailing C0 controls (<= 0x20) and Unicode whitespace are trimmed, and
// internal ASCII tab/LF/CR bytes are removed, mirroring WHATWG URL parsing
// so "java\tscript:" and "\x01javascript:" cannot slip past the prefix check.
func normalizeReference(value string) string {
	decoded := html.UnescapeString(value)
	trimmed := strings.TrimFunc(decoded, func(r rune) bool {
		return r <= 0x20 || unicode.IsSpace(r)
	})
	return strings.ToLower(asciiTabNewlineRemover.Replace(trimmed))
}

// normalizeSchemeText prepares free text for inline scheme detection:
// character references are decoded (before lower-casing, so case-sensitive
// named references such as &Tab; survive), ASCII tab/LF/CR bytes are
// removed, and the result is lower-cased, so entity- or tab-split schemes
// in diagram text (for example "da&#x0a;ta:" in a PlantUML note) are still
// recognized. XML attribute values reach scanText already entity-decoded
// by encoding/xml, so this mainly covers JSON and text-diagram lines.
func normalizeSchemeText(text string) string {
	return strings.ToLower(asciiTabNewlineRemover.Replace(html.UnescapeString(text)))
}

// classifyReference classifies one href/src/data reference value. Callers may
// pass untrimmed attribute values, so control bytes, character references,
// whitespace, and case are normalized here before the scheme check. The
// explicit HasPrefix checks for all three active-content schemes keep CodeQL
// go/incomplete-url-scheme-check satisfied.
func (r *recorder) classifyReference(value string) {
	lower := normalizeReference(value)
	if strings.HasPrefix(lower, "javascript:") ||
		strings.HasPrefix(lower, "data:") ||
		strings.HasPrefix(lower, "vbscript:") {
		r.activeContent()
		return
	}
	if hasExternalReference(lower) {
		r.externalReference()
	}
}

// hasActiveDataURL reports whether lower-cased diagram text contains a
// data: URL whose media type can carry active content, as opposed to a
// benign "data:" label or an embedded raster image. A data URL starts its
// own token, so "metadata:" does not match, and it has no whitespace
// immediately after the colon, so a label like "data: value" does not match.
// The metadata header is parsed per RFC 2397 ([mediaType] *(; parameter)
// up to the first payload comma): whitespace after ';' and quoted
// parameter values such as charset="utf-8" stay part of the header.
// Draw.io and Excalidraw sources routinely embed inert raster images as
// data:image/png or data:image/jpeg strings in free text and attributes, so
// the text scan flags only active-capable media types; reference attributes
// stay stricter and reject every data: scheme in classifyReference.
//
// The scan is a single forward pass: the search offset only moves forward,
// each candidate header is scanned once, and scanning resumes after that
// header (or after the byte that disqualified it), so delimiter-free input
// such as a long run of repeated "data:" labels costs O(N), never O(N^2).
func hasActiveDataURL(lower string) bool {
	for offset := 0; offset < len(lower); {
		rel := strings.Index(lower[offset:], "data:")
		if rel < 0 {
			return false
		}
		index := offset + rel
		headerStart := index + len("data:")
		if index > 0 && isSchemeChar(lower[index-1]) {
			offset = headerStart
			continue
		}
		if headerStart >= len(lower) {
			return false
		}
		if c := lower[headerStart]; c <= ' ' {
			// Whitespace or a control right after the colon is prose,
			// not a URL header ("data: value").
			offset = headerStart
			continue
		}
		resume, comma := scanDataURLHeader(lower, headerStart)
		if comma >= 0 && isActiveDataMediaType(lower[headerStart:comma]) {
			return true
		}
		offset = resume
	}
	return false
}

// scanDataURLHeader scans one RFC 2397 data: metadata header starting at
// start. It returns the offset where the caller should resume searching and
// the index of the payload comma, or -1 when a token terminator (or end of
// input) came first. Whitespace is part of the header in the parameter
// section (after the first ';') or directly before a ';'/payload comma,
// and a '"' opens a quoted parameter value only directly after '=';
// commas inside such a quoted value do not end the header. Every byte
// from start to the resume offset is examined once.
func scanDataURLHeader(lower string, start int) (resume int, comma int) {
	seenSemi := false
	afterEquals := false
	inQuote := false
	for i := start; i < len(lower); i++ {
		c := lower[i]
		if inQuote {
			switch c {
			case '\\':
				i++ // quoted-pair: skip the escaped byte
			case '"':
				inQuote = false
			}
			continue
		}
		switch c {
		case ',':
			return i + 1, i
		case ';':
			seenSemi = true
			afterEquals = false
		case '=':
			if seenSemi {
				afterEquals = true
			}
		case '"':
			if !afterEquals {
				return i, -1
			}
			inQuote = true
			afterEquals = false
		case ' ', '\t':
			if !seenSemi {
				// Whitespace before the parameter section belongs to
				// the header only when a ';' or the payload comma
				// follows it ("data:text/html ;base64,..."); a word
				// after the space is prose and ends the token. The
				// lookahead bytes are consumed, never rescanned.
				j := i
				for j < len(lower) && (lower[j] == ' ' || lower[j] == '\t') {
					j++
				}
				if j < len(lower) && lower[j] == ';' {
					i = j - 1 // loop increment lands on the ';'
					continue
				}
				if j < len(lower) && lower[j] == ',' {
					return j + 1, j
				}
				return i, -1
			}
			// Parameter-section whitespace (for example "; charset=")
			// stays in the header; afterEquals survives "= \"...\"".
		case '<', '>', '(', ')', '[', ']', '{', '}', '\'':
			return i, -1
		default:
			if c < 0x20 || c == 0x7f {
				return i, -1
			}
			afterEquals = false
		}
	}
	return len(lower), -1
}

// isActiveDataMediaType reports whether the metadata header of a data URL
// (the part before the payload comma) names a media type that can carry
// script or markup. An empty header ("data:," or "data:;base64,") is
// treated as active on purpose: RFC 2397 defaults it to
// text/plain;charset=US-ASCII, but this metadata-only guard fails closed
// instead of relying on every downstream consumer applying that default
// without content sniffing. An explicitly named inert type such as
// text/plain or image/png stays benign in the text scan.
func isActiveDataMediaType(header string) bool {
	mediaType := header
	if end := strings.IndexByte(mediaType, ';'); end >= 0 {
		mediaType = mediaType[:end]
	}
	mediaType = strings.Trim(mediaType, " \t")
	switch mediaType {
	case "", "text/html", "image/svg+xml", "application/xhtml+xml",
		"application/xml", "text/xml", "text/javascript",
		"application/javascript", "text/ecmascript", "application/ecmascript":
		return true
	}
	return strings.HasSuffix(mediaType, "+xml") ||
		strings.Contains(mediaType, "script") ||
		strings.Contains(mediaType, "html")
}

// isSchemeChar reports whether c can appear in a URL scheme, which means a
// following "data:" is the tail of a longer word rather than a scheme.
func isSchemeChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.'
}
