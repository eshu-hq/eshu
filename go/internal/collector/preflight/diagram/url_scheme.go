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
// Only the media type (the part before the first ';' or ',') decides
// whether a header is active, so the scan never reads the parameters of
// an inert media type: a later data: token after that ';' is always
// found. Draw.io and Excalidraw sources routinely embed inert raster
// images as data:image/png or data:image/jpeg strings in free text and
// attributes, so the text scan flags only active-capable media types;
// reference attributes stay stricter and reject every data: scheme in
// classifyReference.
//
// The scan is a single forward pass: the search offset only moves
// forward past each candidate's own "data:" prefix, and scanning resumes
// after that header (or at the byte that disqualified it), so
// delimiter-free input such as a long run of repeated "data:" labels
// costs O(N), never O(N^2).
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
			// not a URL header ("data: value"). Consume a space/tab
			// run directly so the lookahead bytes are not rescanned.
			offset = headerStart
			for offset < len(lower) && (lower[offset] == ' ' || lower[offset] == '\t') {
				offset++
			}
			continue
		}
		resume, active := scanDataURLHeader(lower, headerStart)
		if active {
			return true
		}
		offset = resume
	}
	return false
}

// scanDataURLHeader scans one data: header starting at start in two
// phases and reports whether it is a complete active-content data URL.
// Phase 1 reads only the media type, up to the first ',', ';', or token
// terminator (':' included, since a MIME type/subtype never contains
// one); spaces or tabs directly before a ';' or ',' still belong to the
// header ("data:text/html ;base64,..."). On ',' the media type alone
// decides. On ';' an inert media type stops the scan at once, so its
// parameters are never read and a later data: token is always found,
// while an active media type falls through to phase 2. The returned
// resume offset is always at or past start, so the outer search
// advances past this candidate on every iteration.
func scanDataURLHeader(lower string, start int) (resume int, active bool) {
	for i := start; i < len(lower); i++ {
		switch c := lower[i]; c {
		case ',':
			return i + 1, isActiveDataMediaType(lower[start:i])
		case ';':
			if !isActiveDataMediaType(lower[start:i]) {
				return i + 1, false
			}
			return scanActiveDataParams(lower, i+1)
		case ' ', '\t':
			// The whitespace belongs to the header only when a ';'
			// or the payload comma follows it; a word after the
			// space is prose and ends the token. Return j so the
			// lookahead run is consumed, never rescanned.
			j := i
			for j < len(lower) && (lower[j] == ' ' || lower[j] == '\t') {
				j++
			}
			if j < len(lower) && lower[j] == ';' {
				if !isActiveDataMediaType(lower[start:i]) {
					return j + 1, false
				}
				return scanActiveDataParams(lower, j+1)
			}
			if j < len(lower) && lower[j] == ',' {
				return j + 1, isActiveDataMediaType(lower[start:i])
			}
			return j, false
		case ':':
			// This ':' may be the colon of a nested "data:" token
			// whose letters were just scanned as media-type bytes
			// ("data:foo=data:text/html,..."); resume at that
			// token so it is examined on its own. Any match starts
			// at or after start, so the offset still moves forward.
			if i-4 >= start && lower[i-4:i] == "data" {
				return i - 4, false
			}
			return i, false
		case '<', '>', '(', ')', '[', ']', '{', '}', '\'', '"':
			return i, false
		default:
			if c < 0x20 || c == 0x7f {
				return i, false
			}
		}
	}
	return len(lower), false
}

// scanActiveDataParams scans the parameter section of a header whose
// media type is already known active, looking for the payload comma.
// Per the Fetch Standard, a data: URL splits on the first ',' regardless
// of quotes, so a quoted (or unclosed-quote) parameter value never
// suppresses that comma; parameter whitespace such as "; charset=utf-8"
// stays in the header. A hard terminator or end of input before any ','
// means [start, stop) held no comma, so no complete data URL can start
// inside it and resuming at stop stays O(N).
func scanActiveDataParams(lower string, start int) (resume int, active bool) {
	for i := start; i < len(lower); i++ {
		switch c := lower[i]; c {
		case ',':
			return i + 1, true
		case '<', '>':
			return i, false
		default:
			if c < 0x20 || c == 0x7f {
				return i, false
			}
		}
	}
	return len(lower), false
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
	// The wildcard fallback applies only to a real MIME type/subtype:
	// a slash-less label such as "html_report" or "script_step" is
	// prose, not a media type.
	if !strings.Contains(mediaType, "/") {
		return false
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
