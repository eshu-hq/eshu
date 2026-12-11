// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readcache

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"net/http"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Family identifies one closed allowlisted route family served by the read cache.
type Family string

// Closed route family values matching telemetry.QueryReadCacheFamily*.
const (
	FamilySecurity       Family = telemetry.QueryReadCacheFamilySecurity
	FamilyCloudResources Family = telemetry.QueryReadCacheFamilyCloudResources
	FamilySupplyChain    Family = telemetry.QueryReadCacheFamilySupplyChain
	FamilyStatus         Family = telemetry.QueryReadCacheFamilyStatus
)

var allFamilies = [...]Family{
	FamilySecurity,
	FamilyCloudResources,
	FamilySupplyChain,
	FamilyStatus,
}

// CacheKey is the canonical SHA-256 digest identifying one auth-scoped,
// route-scoped, query-canonicalized response slot.
type CacheKey [sha256.Size]byte

const (
	cacheKeyVersionTag            = "eshu.query.readcache.v1"
	supplyChainSuppressionsRoute  = "/api/v0/supply-chain/impact/suppressions"
	eventStreamMediaTypeSubstring = "text/event-stream"
)

// ClassifyRoute resolves r against mux and reports whether the request matches
// a registered GET pattern in one of the four closed read-cache families and
// does not negotiate Server-Sent Events (text/event-stream).
func ClassifyRoute(mux *http.ServeMux, r *http.Request) (Family, string, bool) {
	if mux == nil || r == nil || r.Method != http.MethodGet {
		return "", "", false
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), eventStreamMediaTypeSubstring) {
		return "", "", false
	}
	_, pattern := mux.Handler(r)
	if pattern == "" {
		return "", "", false
	}
	routePath, ok := patternPathForMethod(pattern, http.MethodGet)
	if !ok {
		return "", "", false
	}
	family, ok := classifyRoutePath(routePath)
	if !ok {
		return "", "", false
	}
	return family, pattern, true
}

// isSupplyChainSuppressionMutation reports whether r matches the registered
// POST /api/v0/supply-chain/impact/suppressions mutation route on mux.
func isSupplyChainSuppressionMutation(mux *http.ServeMux, r *http.Request) bool {
	if mux == nil || r == nil || r.Method != http.MethodPost {
		return false
	}
	_, pattern := mux.Handler(r)
	if pattern == "" {
		return false
	}
	routePath, ok := patternPathForMethod(pattern, http.MethodPost)
	return ok && routePath == supplyChainSuppressionsRoute
}

// patternPathForMethod extracts the path component of a Go 1.22+ ServeMux
// pattern when its method prefix is either absent or equals wantMethod.
func patternPathForMethod(pattern, wantMethod string) (string, bool) {
	if method, rest, hasSpace := strings.Cut(pattern, " "); hasSpace {
		if method != wantMethod {
			return "", false
		}
		return strings.TrimSpace(rest), true
	}
	return pattern, true
}

// classifyRoutePath maps a registered route pattern path to its closed Family.
func classifyRoutePath(routePath string) (Family, bool) {
	switch {
	case strings.HasPrefix(routePath, "/api/v0/security/"):
		return FamilySecurity, true
	case routePath == "/api/v0/cloud/resources" || strings.HasPrefix(routePath, "/api/v0/cloud/resources/"):
		return FamilyCloudResources, true
	case strings.HasPrefix(routePath, "/api/v0/supply-chain/"):
		return FamilySupplyChain, true
	case strings.HasPrefix(routePath, "/api/v0/status/"),
		routePath == "/api/v0/collectors",
		routePath == "/api/v0/ingesters",
		strings.HasPrefix(routePath, "/api/v0/ingesters/"),
		routePath == "/api/v0/index-status",
		routePath == "/api/v0/collector-readiness":
		return FamilyStatus, true
	default:
		return "", false
	}
}

// BuildCacheKey computes a collision-resistant, length-prefixed SHA-256 key
// covering every auth-context field consulted by downstream authorization,
// the matched mux pattern, escaped path, canonicalized query parameters, and
// response envelope negotiation.
func BuildCacheKey(r *http.Request, pattern string) CacheKey {
	h := sha256.New()
	writeString(h, cacheKeyVersionTag)

	authCtx, hasAuth := auth.AuthContextFromContext(r.Context())
	writeBool(h, hasAuth)
	if hasAuth {
		writeString(h, string(authCtx.Mode))
		writeString(h, strings.TrimSpace(authCtx.TenantID))
		writeString(h, strings.TrimSpace(authCtx.WorkspaceID))
		writeString(h, strings.TrimSpace(authCtx.SubjectClass))
		writeString(h, strings.TrimSpace(authCtx.PolicyRevisionHash))
		writeBool(h, authCtx.AllScopes)

		if !authCtx.AllScopes || authCtx.Mode != auth.AuthModeShared {
			writeSortedStrings(h, auth.CleanedStrings(authCtx.AllowedScopeIDs))
		} else {
			writeSortedStrings(h, nil)
		}
		writeSortedStrings(h, auth.CleanedStrings(authCtx.AllowedRepositoryIDs))

		writeBool(h, authCtx.PermissionCatalogEnforced)
		if authCtx.PermissionCatalogEnforced {
			writeSortedStrings(h, auth.CleanedStrings(authCtx.AllowedPermissionFeatures))
			writeSortedStrings(h, auth.CleanedStrings(authCtx.AllowedPermissionDataClasses))
		} else {
			writeSortedStrings(h, nil)
			writeSortedStrings(h, nil)
		}
	}

	writeString(h, pattern)
	if r.URL != nil {
		writeString(h, r.URL.EscapedPath())
		q := r.URL.Query()
		keys := make([]string, 0, len(q))
		for k := range q {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		writeLen(h, len(keys))
		for _, k := range keys {
			writeString(h, k)
			// Preserve per-key value order: handlers calling r.URL.Query().Get(k)
			// read the first value, so ?limit=10&limit=20 differs from ?limit=20&limit=10.
			vals := q[k]
			writeLen(h, len(vals))
			for _, v := range vals {
				writeString(h, v)
			}
		}
	} else {
		writeString(h, "")
		writeUint64(h, 0)
	}

	writeBool(h, querycontract.AcceptsEnvelope(r))

	var out CacheKey
	h.Sum(out[:0])
	return out
}

func writeUint64(h hash.Hash, v uint64) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], v)
	_, _ = h.Write(buf[:])
}

func writeBool(h hash.Hash, v bool) {
	if v {
		_, _ = h.Write([]byte{1})
		return
	}
	_, _ = h.Write([]byte{0})
}

func writeLen(h hash.Hash, n int) {
	if n <= 0 {
		writeUint64(h, 0)
		return
	}
	writeUint64(h, uint64(n))
}

func writeString(h hash.Hash, s string) {
	writeLen(h, len(s))
	_, _ = h.Write([]byte(s))
}

func writeSortedStrings(h hash.Hash, values []string) {
	if len(values) == 0 {
		writeUint64(h, 0)
		return
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	writeLen(h, len(sorted))
	for _, s := range sorted {
		writeString(h, s)
	}
}
