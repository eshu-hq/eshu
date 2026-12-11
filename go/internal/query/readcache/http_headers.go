// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readcache

import (
	"bufio"
	"bytes"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

var varyTokens = []string{"Authorization", "Cookie", "Accept"}

// standardHopByHop lists RFC 9110 hop-by-hop headers that must never be
// retained in cached entries.
var standardHopByHop = map[string]struct{}{
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailer":             {},
	"transfer-encoding":   {},
	"upgrade":             {},
}

func allowlistedHeaders(src http.Header) http.Header {
	if len(src) == 0 {
		return nil
	}
	hopByHop := connectionHopByHop(src)
	out := make(http.Header)
	for k, vals := range src {
		lower := strings.ToLower(k)
		if _, isHop := standardHopByHop[lower]; isHop {
			continue
		}
		if _, isConnHop := hopByHop[lower]; isConnHop {
			continue
		}
		if lower == "content-type" || strings.HasPrefix(lower, "x-eshu-") {
			for _, v := range vals {
				out.Add(k, v)
			}
		}
	}
	return out
}

func connectionHopByHop(h http.Header) map[string]struct{} {
	vals := h.Values("Connection")
	if len(vals) == 0 {
		return nil
	}
	out := make(map[string]struct{})
	for _, raw := range vals {
		for _, tok := range strings.Split(raw, ",") {
			if name := strings.ToLower(strings.TrimSpace(tok)); name != "" {
				out[name] = struct{}{}
			}
		}
	}
	return out
}

func writeCachedOK(
	w http.ResponseWriter,
	headers http.Header,
	body []byte,
	etag string,
	age int,
	includeAge bool,
) {
	copyHeaders(w.Header(), headers)
	// Use private, no-cache with ETag so browsers revalidate on every read
	// (serving cheap 304 Not Modified on warm server cache hits) without
	// bypassing server-side family purges on mutations (#12490).
	w.Header().Set("Cache-Control", "private, no-cache")
	appendVary(w.Header(), varyTokens...)
	w.Header().Set("ETag", etag)
	if includeAge {
		w.Header().Set("Age", strconv.Itoa(age))
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func writeFreshCacheableOK(
	w http.ResponseWriter,
	headers http.Header,
	body []byte,
	etag string,
	reqNoStore bool,
) {
	copyHeaders(w.Header(), headers)
	if !reqNoStore {
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	appendVary(w.Header(), varyTokens...)
	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func writeNotModified(
	w http.ResponseWriter,
	headers http.Header,
	etag string,
	age int,
	includeAge bool,
) {
	for k, vals := range headers {
		if strings.HasPrefix(strings.ToLower(k), "x-eshu-") {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	appendVary(w.Header(), varyTokens...)
	w.Header().Set("ETag", etag)
	if includeAge {
		w.Header().Set("Age", strconv.Itoa(age))
	}
	w.WriteHeader(http.StatusNotModified)
}

func writeUncacheable(w http.ResponseWriter, r *http.Request, resp *capturedResponse) {
	if resp == nil {
		tracing.WriteServerFailure(
			w, r, errors.New("readcache missing captured response"),
			http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError),
		)
		return
	}
	tracing.ReplayCapturedResponse(w, r, &tracing.CapturedResponse{
		Status: resp.status,
		Header: resp.header,
		Body:   resp.body,
	})
}

func copyHeaders(dst, src http.Header) {
	for k, vals := range src {
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func appendVary(h http.Header, tokens ...string) {
	existing := h.Values("Vary")
	seen := make(map[string]struct{}, len(tokens)+len(existing))
	ordered := make([]string, 0, len(tokens)+len(existing))
	for _, raw := range existing {
		for _, part := range strings.Split(raw, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			if trimmed == "*" {
				h.Set("Vary", "*")
				return
			}
			lower := strings.ToLower(trimmed)
			if _, ok := seen[lower]; ok {
				continue
			}
			seen[lower] = struct{}{}
			ordered = append(ordered, trimmed)
		}
	}
	for _, tok := range tokens {
		lower := strings.ToLower(tok)
		if _, ok := seen[lower]; ok {
			continue
		}
		seen[lower] = struct{}{}
		ordered = append(ordered, tok)
	}
	h.Set("Vary", strings.Join(ordered, ", "))
}

type cacheControlDirectives struct {
	noCache bool
	noStore bool
}

func parseCacheControl(values []string) cacheControlDirectives {
	var d cacheControlDirectives
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			tok := strings.TrimSpace(part)
			if tok == "" {
				continue
			}
			name, _, _ := strings.Cut(tok, "=")
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "no-cache":
				d.noCache = true
			case "no-store":
				d.noStore = true
			}
		}
	}
	return d
}

func hasPragmaNoCache(values []string) bool {
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			name, _, _ := strings.Cut(strings.TrimSpace(part), "=")
			if strings.EqualFold(strings.TrimSpace(name), "no-cache") {
				return true
			}
		}
	}
	return false
}

// ifNoneMatchMatches implements RFC 9110 weak ETag comparison.
func ifNoneMatchMatches(values []string, currentETag string) bool {
	if currentETag == "" || len(values) == 0 {
		return false
	}
	wantOpaque := stripWeakPrefix(currentETag)
	for _, raw := range values {
		for _, candidate := range splitEntityTags(raw) {
			if candidate == "*" {
				return true
			}
			if stripWeakPrefix(candidate) == wantOpaque {
				return true
			}
		}
	}
	return false
}

func stripWeakPrefix(tag string) string {
	tag = strings.TrimSpace(tag)
	if strings.HasPrefix(tag, "W/") || strings.HasPrefix(tag, "w/") {
		return strings.TrimSpace(tag[2:])
	}
	return tag
}

func splitEntityTags(header string) []string {
	var out []string
	var cur strings.Builder
	inQuotes := false
	escaped := false
	for i := 0; i < len(header); i++ {
		ch := header[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && inQuotes {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if ch == '"' {
			inQuotes = !inQuotes
			cur.WriteByte(ch)
			continue
		}
		if ch == ',' && !inQuotes {
			if tok := strings.TrimSpace(cur.String()); tok != "" {
				out = append(out, tok)
			}
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	if tok := strings.TrimSpace(cur.String()); tok != "" {
		out = append(out, tok)
	}
	return out
}

type responseBuffer struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
	hijacked    bool
}

func newResponseBuffer() *responseBuffer {
	return &responseBuffer{
		header: make(http.Header),
		status: http.StatusOK,
	}
}

func (b *responseBuffer) Header() http.Header {
	return b.header
}

func (b *responseBuffer) WriteHeader(status int) {
	if b.wroteHeader {
		return
	}
	b.status = status
	b.wroteHeader = true
}

func (b *responseBuffer) Write(p []byte) (int, error) {
	if !b.wroteHeader {
		b.wroteHeader = true
	}
	return b.body.Write(p)
}

func (b *responseBuffer) Flush() {}

func (b *responseBuffer) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	b.hijacked = true
	return nil, nil, http.ErrNotSupported
}

type statusSpyResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusSpyResponseWriter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.status = status
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusSpyResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusSpyResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *statusSpyResponseWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *statusSpyResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hijacker, ok := w.ResponseWriter.(http.Hijacker); ok {
		return hijacker.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}
