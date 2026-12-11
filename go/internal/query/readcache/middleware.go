// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readcache

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Middleware wraps next with scope-safe singleflight coalescing and bounded
// short-TTL read caching for routes registered on mux in the four allowlisted
// families. When cache is nil or disabled, Middleware returns next unchanged
// (pure pass-through).
func Middleware(mux *http.ServeMux, next http.Handler, cache *Cache) http.Handler {
	if next == nil {
		return http.NotFoundHandler()
	}
	if mux == nil || cache == nil || !cache.cfg.Enabled {
		return next
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isSupplyChainSuppressionMutation(mux, r) {
			spy := &statusSpyResponseWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(spy, r)
			if spy.status >= http.StatusOK && spy.status < http.StatusMultipleChoices {
				cache.PurgeFamily(r.Context(), FamilySupplyChain)
			}
			return
		}

		family, pattern, ok := ClassifyRoute(mux, r)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}

		cache.serveEligible(w, r, next, family, pattern)
	})
}

func (c *Cache) serveEligible(
	w http.ResponseWriter,
	r *http.Request,
	next http.Handler,
	family Family,
	pattern string,
) {
	spanCtx, span := otel.Tracer(telemetry.DefaultSignalName).Start(
		r.Context(),
		telemetry.SpanQueryReadCache,
		trace.WithAttributes(attribute.String("eshu.read_cache.family", string(family))),
	)
	defer span.End()

	recordOutcome := func(outcome string) {
		span.SetAttributes(attribute.String("eshu.read_cache.outcome", outcome))
		c.instruments.RecordQueryReadCacheRequest(spanCtx, string(family), outcome)
	}

	reqCC := parseCacheControl(r.Header.Values("Cache-Control"))
	reqNoStore := reqCC.noStore
	reqNoCache := reqCC.noCache
	if len(r.Header.Values("Cache-Control")) == 0 && hasPragmaNoCache(r.Header.Values("Pragma")) {
		reqNoCache = true
	}

	key := BuildCacheKey(r, pattern)

	// Fast path: cache lookup unless caller requested bypass.
	if !reqNoCache && !reqNoStore && c.cfg.TTL > 0 {
		if entry, ok := c.store.get(spanCtx, key); ok {
			now := c.now()
			age := secondsClamped(now.Sub(entry.storedAt))

			if ifNoneMatchMatches(r.Header.Values("If-None-Match"), entry.etag) {
				recordOutcome(telemetry.QueryReadCacheOutcomeNotModified)
				writeNotModified(w, entry.headers, entry.etag, age, true)
				return
			}

			recordOutcome(telemetry.QueryReadCacheOutcomeHit)
			writeCachedOK(w, entry.headers, entry.body, entry.etag, age, true)
			return
		}
	}

	bypassJoin := reqNoCache || reqNoStore
	skipStore := reqNoStore || c.cfg.TTL <= 0
	startEpoch := c.familyEpoch(family)

	res, role, canceled := c.flights.do(
		spanCtx,
		flightKey{key: key, epoch: startEpoch},
		bypassJoin,
		c.cfg.BackendFetchTimeout,
		func(fetchCtx context.Context) *flightResult {
			return c.executeBackendFetch(fetchCtx, r, next, key, family, startEpoch, reqNoStore, skipStore)
		},
	)

	if canceled {
		recordOutcome(telemetry.QueryReadCacheOutcomeCanceled)
		err := r.Context().Err()
		if err == nil {
			err = context.Canceled
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "request canceled")
		return
	}

	if res == nil || res.panicked {
		if res != nil && res.panicVal == http.ErrAbortHandler {
			panic(http.ErrAbortHandler)
		}
		recordOutcome(telemetry.QueryReadCacheOutcomeError)
		var panicErr error
		if res != nil {
			slog.Error("readcache recovered downstream handler panic",
				"family", string(family),
				"pattern", pattern,
				"panic", res.panicVal,
				"stack", string(res.panicStk),
			)
			panicErr = fmt.Errorf("downstream handler panic: %v", res.panicVal)
		} else {
			panicErr = errors.New("readcache flight returned nil result")
		}
		tracing.WriteServerFailure(w, r, panicErr, http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
		return
	}

	outcome := telemetry.QueryReadCacheOutcomeMiss
	if bypassJoin {
		outcome = telemetry.QueryReadCacheOutcomeBypass
	} else if role == flightRoleJoiner {
		outcome = telemetry.QueryReadCacheOutcomeCoalesced
	}

	if res.cacheable {
		if !reqNoCache && !reqNoStore && ifNoneMatchMatches(r.Header.Values("If-None-Match"), res.etag) {
			recordOutcome(telemetry.QueryReadCacheOutcomeNotModified)
			writeNotModified(w, allowlistedHeaders(res.resp.header), res.etag, 0, false)
			return
		}
		recordOutcome(outcome)
		writeFreshCacheableOK(w, res.resp.header, res.resp.body, res.etag, reqNoStore)
		return
	}

	recordOutcome(outcome)
	writeUncacheable(w, r, res.resp)
}

func (c *Cache) executeBackendFetch(
	fetchCtx context.Context,
	origReq *http.Request,
	next http.Handler,
	key CacheKey,
	family Family,
	startEpoch uint64,
	reqNoStore bool,
	skipStore bool,
) *flightResult {
	buf := newResponseBuffer()
	fetchReq := origReq.Clone(fetchCtx)
	next.ServeHTTP(buf, fetchReq)

	resp := &capturedResponse{
		status:   buf.status,
		header:   buf.header,
		body:     buf.body.Bytes(),
		hijacked: buf.hijacked,
	}

	result := &flightResult{resp: resp}
	if reqNoStore || !c.isCacheableResponse(fetchCtx, resp) {
		return result
	}

	now := c.now()
	sum := sha256.Sum256(resp.body)
	etag := fmt.Sprintf("W/\"%x\"", sum[:16])

	result.cacheable = true
	result.etag = etag
	result.storedAt = now
	if c.cfg.TTL > 0 {
		result.expiresAt = now.Add(c.cfg.TTL)
	}

	if !skipStore {
		c.store.setIfEpoch(fetchCtx, &cachedEntry{
			key:       key,
			family:    family,
			body:      resp.body,
			headers:   allowlistedHeaders(resp.header),
			etag:      etag,
			storedAt:  now,
			expiresAt: result.expiresAt,
			sizeBytes: int64(len(resp.body)),
		}, startEpoch)
	}
	return result
}

func (c *Cache) isCacheableResponse(fetchCtx context.Context, resp *capturedResponse) bool {
	if resp == nil || resp.hijacked || fetchCtx.Err() != nil {
		return false
	}
	if resp.status != http.StatusOK {
		return false
	}
	if len(resp.body) > c.cfg.MaxEntryBytes || int64(len(resp.body)) > c.cfg.MaxBytes {
		return false
	}
	if len(resp.header.Values("Set-Cookie")) > 0 {
		return false
	}
	if parseCacheControl(resp.header.Values("Cache-Control")).noStore {
		return false
	}
	return isJSONMediaType(resp.header.Get("Content-Type"))
}

func isJSONMediaType(contentType string) bool {
	if strings.TrimSpace(contentType) == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	mediaType = strings.ToLower(mediaType)
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

func secondsClamped(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int(d / time.Second)
}
