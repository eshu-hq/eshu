// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query //nolint:dirgate // #6818 move 4b: root auth surface (aliases, forwarders, route policies, handler wiring) stays in package query; moving it into auth/ strands root handler callers and turns this rename into a root-surface relocation, which is a separate follow-up.

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

const (
	authProvidersDefaultLimit = 100
	authProvidersMaxLimit     = 500
	authProvidersMaxOffset    = 10000
)

// Fixed messages for the two auth-posture discovery routes (#7674), answered
// through tracing.WriteServerFailure: 500 with the store error on the request
// span, or 499 on a client cancel.
const (
	loginProvidersListFailedMessage = "failed to list login providers"
	authPostureFailedMessage        = "failed to derive auth posture"
)

// DefaultAuthTenantID is the tenant pre-auth discovery and DB-backed login use
// when a request names no tenant_id and ESHU_DEFAULT_TENANT_ID is unset
// (#12774). It matches the tenant the first-admin bootstrap creates.
const DefaultAuthTenantID = "default"

// ResolveDefaultTenantID returns the trimmed ESHU_DEFAULT_TENANT_ID value, or
// DefaultAuthTenantID when it is blank. Hosts call it once at wiring time and
// pass the result to AuthProviderListHandler.DefaultTenantID and to the OIDC
// and GitHub login services, so all three agree on one default.
func ResolveDefaultTenantID(raw string) string {
	if tenant := strings.TrimSpace(raw); tenant != "" {
		return tenant
	}
	return DefaultAuthTenantID
}

// AuthProviderItem is a single configured login provider safe to expose
// pre-authentication. It carries only the opaque provider_config_id required by
// the begin*Login helpers, a login-button label, and an icon hint. The label
// and hint are the operator's validated display_label and brand_preset when
// set (#12774) and otherwise generic values derived from the provider_kind. No
// domain, metadata URL, IdP entity ID, client ID, org name, group name, or
// credential is included.
type AuthProviderItem struct {
	// ProviderConfigID is the opaque operator-assigned config identifier.
	// It is intentionally exposed because the OIDC/SAML redirect endpoints
	// require it as a path or query parameter; operators choose login-facing IDs.
	ProviderConfigID string `json:"provider_config_id"`
	// DisplayLabel is the human-readable label for the login button: the
	// operator's display_label when one is set and passes the authbrand
	// rules (trimmed, at most 64 characters, no angle brackets or control
	// characters), otherwise a generic protocol label ("Single sign-on
	// (OIDC)", "Single sign-on (SAML)", or "GitHub"). The server itself
	// never adds a domain, issuer, or metadata name to it.
	DisplayLabel string `json:"display_label"`
	// ProviderKind is the protocol class: "oidc" or "saml". Used by the UI to
	// select the correct begin*Login redirect helper.
	ProviderKind string `json:"provider_kind"`
	// IconHint is the icon selector for the login button, always one of the
	// closed set {"oidc", "saml", "github", "okta"}. It is the operator's
	// brand_preset when one is set and fits the provider kind (see
	// internal/authbrand), otherwise the protocol class derived from
	// ProviderKind. The backend still never learns or echoes an issuer or
	// domain: the preset is an icon key the operator picked, not a detected
	// IdP. Kept distinct from ProviderKind so the console can change icon
	// selection independently of the value used to pick the redirect helper.
	IconHint string `json:"icon_hint"`
}

// AuthProviderStore lists the configured interactive login providers scoped to
// one tenant. Implementations must return only auth-safe fields: no secrets,
// metadata URLs, IdP domains, org names, or group names. tenantID must be
// non-empty; callers that cannot resolve a tenant must return an empty list
// rather than invoking ListLoginProviders with an empty tenantID.
type AuthProviderStore interface {
	ListLoginProviders(ctx context.Context, tenantID string) ([]AuthProviderItem, error)
}

// PagedAuthProviderStore is an optional extension for AuthProviderStore
// implementations that support SQL-backed limit+1/offset paging without
// silently truncating at the legacy 500-row cap.
type PagedAuthProviderStore interface {
	ListLoginProvidersPage(ctx context.Context, tenantID string, limit, offset int) ([]AuthProviderItem, bool, error)
}

// AuthProviderListHandler serves GET /api/v0/auth/providers. The route is
// PUBLIC (pre-auth) — the user is not logged in when the login page fetches it.
// The response is the tenant's derived AuthPosture (issue #5165, F-4): the
// configured OIDC/SAML providers, whether the local password form is
// offered, and whether self-service personal API tokens are offered — one
// discovery call instead of the console separately fetching providers and
// the sign-in policy. When tenant_id is absent or empty the handler lists
// DefaultTenantID's providers (ESHU_DEFAULT_TENANT_ID, default "default";
// #12774) — it never falls back to a global cross-tenant scan. An unwired
// store yields the safe zero-configuration default. When no providers are
// configured the handler also
// returns an empty providers array so the UI can reliably distinguish
// "unavailable" from "none configured". The response carries
// Cache-Control: public, max-age=60 to reduce anonymous DB load; CDN or
// proxy caches may serve stale data for up to 60 seconds — an admin
// enabling/disabling a provider is visible on the login page's NEXT
// (uncached) load, matching issue #5165's no-restart-required requirement.
type AuthProviderListHandler struct {
	Store AuthProviderStore
	// DefaultTenantID is the tenant listed when the request names no
	// tenant_id. Blank means DefaultAuthTenantID. Hosts set it from
	// ResolveDefaultTenantID(ESHU_DEFAULT_TENANT_ID) so single-tenant
	// deployments need no tenant hint on the login page.
	DefaultTenantID string
	// Policy supplies the tenant's sign-in policy for the
	// local_login_offered field. Nil is safe (matches Store's nil-safe
	// convention): local_login_offered then defaults to true, the same
	// default DeriveAuthPosture applies for an unwired policy store.
	Policy SignInPolicyReadStore
}

// Mount registers the public providers discovery route.
func (h *AuthProviderListHandler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/auth/providers", h.handleList)
}

func (h *AuthProviderListHandler) handleList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=60")
	limit, offset, errMsg := parseAuthProvidersPageParams(r)
	if errMsg != "" {
		WriteError(w, http.StatusBadRequest, errMsg)
		return
	}
	if h == nil || h.Store == nil {
		WriteJSON(w, http.StatusOK, authPosturePageJSON(AuthPosture{
			Providers:                []AuthProviderItem{},
			LocalLoginOffered:        true,
			SelfServiceTokensOffered: true,
		}, limit, offset))
		return
	}
	tenantID := QueryParam(r, "tenant_id")
	if tenantID == "" {
		tenantID = ResolveDefaultTenantID(h.DefaultTenantID)
	}
	if paged, ok := h.Store.(PagedAuthProviderStore); ok {
		items, truncated, err := paged.ListLoginProvidersPage(r.Context(), tenantID, limit, offset)
		if err != nil {
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, loginProvidersListFailedMessage)
			return
		}
		if items == nil {
			items = []AuthProviderItem{}
		}
		localLoginOffered := deriveLocalLoginOffered(r.Context(), h.Policy, tenantID)
		WriteJSON(w, http.StatusOK, authPosturePagedResultJSON(items, localLoginOffered, true, limit, offset, truncated))
		return
	}
	posture, err := DeriveAuthPosture(r.Context(), h.Store, h.Policy, tenantID)
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, loginProvidersListFailedMessage)
		return
	}
	WriteJSON(w, http.StatusOK, authPosturePageJSON(posture, limit, offset))
}

func parseAuthProvidersPageParams(r *http.Request) (int, int, string) {
	limit := authProvidersDefaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 || v > authProvidersMaxLimit {
			return 0, 0, fmt.Sprintf("limit must be an integer between 1 and %d", authProvidersMaxLimit)
		}
		limit = v
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 || v > authProvidersMaxOffset {
			return 0, 0, fmt.Sprintf("offset must be an integer between 0 and %d", authProvidersMaxOffset)
		}
		offset = v
	}
	return limit, offset, ""
}

func authPosturePagedResultJSON(
	page []AuthProviderItem,
	localLoginOffered bool,
	selfServiceTokensOffered bool,
	limit, offset int,
	truncated bool,
) map[string]any {
	if page == nil {
		page = []AuthProviderItem{}
	}
	pageMeta := pagination.OffsetLowerBound(len(page), limit, offset, truncated, "")
	var nextOffset *int
	if truncated && len(page) > 0 && offset+len(page) <= authProvidersMaxOffset {
		next := offset + len(page)
		nextOffset = &next
	} else {
		pageMeta.NextArgs = nil
	}
	return map[string]any{
		"providers":                   page,
		"local_login_offered":         localLoginOffered,
		"self_service_tokens_offered": selfServiceTokensOffered,
		"count":                       len(page),
		"limit":                       limit,
		"offset":                      offset,
		"truncated":                   truncated,
		"next_offset":                 nextOffset,
		"pagination":                  pageMeta,
	}
}

// authPosturePageJSON projects AuthPosture with deterministic offset
// pagination over providers.
func authPosturePageJSON(posture AuthPosture, limit, offset int) map[string]any {
	total := len(posture.Providers)
	start := min(offset, total)
	end := min(start+limit, total)
	page := posture.Providers[start:end]
	if page == nil {
		page = []AuthProviderItem{}
	}
	truncated := end < total
	pageMeta := pagination.OffsetExact(len(page), limit, offset, total, truncated, "")
	var nextOffset *int
	if truncated && len(page) > 0 && offset+len(page) <= authProvidersMaxOffset {
		next := offset + len(page)
		nextOffset = &next
	} else {
		pageMeta.NextArgs = nil
	}
	return map[string]any{
		"providers":                   page,
		"local_login_offered":         posture.LocalLoginOffered,
		"self_service_tokens_offered": posture.SelfServiceTokensOffered,
		"count":                       len(page),
		"limit":                       limit,
		"offset":                      offset,
		"truncated":                   truncated,
		"next_offset":                 nextOffset,
		"pagination":                  pageMeta,
	}
}
