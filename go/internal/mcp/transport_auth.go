// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/mcp/router"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// ServerOption configures optional Server construction-time behavior.
type ServerOption func(*Server)

// WithTransportAuth authenticates the MCP HTTP transport itself -- GET /sse
// session establishment and every POST /mcp/message method (initialize,
// tools/list, tools/call, ping) -- with middleware, rather than relying on
// tools/call's incidental internal re-dispatch through an authed handler
// (issue #5168). Callers should pass the SAME credential chain used for
// /api/v0/* routes (as the removed in-tree entrypoint did; eshu-hq/eshu#9670)
// so a credential that can call a tool can also establish a session and list
// the catalog, and a credential that cannot is refused uniformly. A nil
// middleware (the default) leaves the transport unauthenticated.
func WithTransportAuth(middleware func(http.Handler) http.Handler) ServerOption {
	return func(s *Server) {
		s.transportAuth = middleware
	}
}

// WithRouterRanker sets the builder for the ranker find_tool uses (#8771).
// NewServer runs it once, after every option, over the final
// profile-filtered tool list and the catalog entries it loads, and the
// router hands Rank that same slice and map on every call, so the ranker's
// index is built once and reused (see router/rank README "Index lifecycle").
// Option order therefore does not matter. Without this option, or when build
// returns nil, find_tool answers mcp_router_ranker_unavailable;
// cmd/mcp-server refuses to start that way on the router and core_router
// surfaces. It lives here, beside ServerOption, so server.go stays under the
// file cap.
func WithRouterRanker(build router.RankerBuilder) ServerOption {
	return func(s *Server) {
		s.router.NewRanker = build
	}
}

// Bounded reason labels for eshu_dp_mcp_transport_auth_denied_total. Keep
// this set closed -- it is a metric label, not free text. The same three
// values are documented for operators on
// telemetry.MetricDimensionMCPTransportAuthDenyReason and in
// docs/internal/observability/telemetry-coverage.md; adding a fourth means
// editing all three.
const (
	// mcpAuthDenyReasonUnauthenticated is a credential that did not
	// authenticate: absent, malformed, or unresolvable. It is the series an
	// operator watches for credential stuffing and catalog enumeration.
	mcpAuthDenyReasonUnauthenticated = "unauthenticated"
	// mcpAuthDenyReasonSessionMismatch is a POST /mcp/message carrying a
	// valid credential into an SSE session a different principal opened.
	mcpAuthDenyReasonSessionMismatch = "session_principal_mismatch"
	// mcpAuthDenyReasonRoutePolicy is a credential that authenticated fine
	// and was refused by route admission: an all-scope bearer reaching the
	// transport under hosted_multi_tenant (or any unrecognized governance
	// mode), where its grant predicate would go inert and the read would
	// cross tenants. Nothing is wrong with the credential and nothing is
	// wrong with the deployment -- the governance mode is doing its job --
	// so this must not land in the unauthenticated series and page someone.
	// The remedy an operator has is a narrower credential or
	// hosted_single_tenant, never a credential reset.
	mcpAuthDenyReasonRoutePolicy = "route_policy"
)

// denyClassification lets an inner transport handler tell
// authenticatedTransportHandler that it already recorded a specific denial
// reason for this request, so the outer wrapper does not additionally count the
// same 401/403 as a generic "unauthenticated" denial (issue #5168 review P2:
// a session-hijack 403 recorded by handleHTTPMessage as
// session_principal_mismatch was double-counted by the wrapper's status
// recorder as unauthenticated). It is a pointer carried on the request context
// so a mutation inside the inner handler is visible to the wrapper after
// ServeHTTP returns, even though context values themselves are immutable.
type denyClassification struct{ done bool }

type denyClassificationCtxKey struct{}

// withDenyClassification attaches a fresh denyClassification sentinel to ctx.
func withDenyClassification(ctx context.Context) (context.Context, *denyClassification) {
	c := &denyClassification{}
	return context.WithValue(ctx, denyClassificationCtxKey{}, c), c
}

// markTransportDenyClassified records that the inner handler already counted a
// specific denial reason for this request. It is a no-op when no sentinel is on
// the context (for example on the unauthenticated pass-through path, or a
// direct handler call in a test), so callers never need to guard it.
func markTransportDenyClassified(ctx context.Context) {
	if c, ok := ctx.Value(denyClassificationCtxKey{}).(*denyClassification); ok {
		c.done = true
	}
}

// knownMCPMethods bounds the "mcp_method" metric label extracted from a
// POST /mcp/message body before auth has necessarily succeeded. An unknown or
// unparsable method is labeled "other"/"unknown" rather than passed through
// raw, so a malformed or malicious body cannot explode label cardinality.
var knownMCPMethods = map[string]bool{
	"initialize":                true,
	"notifications/initialized": true,
	"tools/list":                true,
	"tools/call":                true,
	"ping":                      true,
}

// authenticatedTransportHandler wraps next with the server's transport-auth
// middleware (see WithTransportAuth) and records a labeled
// eshu_dp_mcp_transport_auth_denied_total on a 401/403 response, so an
// operator can see catalog-enumeration attempts against initialize/tools/list/
// tools/call/ping and GET /sse (issue #5168). staticMethod labels endpoints
// with no JSON-RPC body ("sse"); pass "" for POST /mcp/message to peek the
// JSON-RPC "method" field out of the request body without consuming it.
//
// When s.transportAuth is nil (no credential chain configured -- the
// escape-hatch or a deployment relying only on tools/call's own internal
// dispatch check), this is a plain pass-through: no peek, no wrapping, no
// metric.
func (s *Server) authenticatedTransportHandler(staticMethod string, next http.HandlerFunc) http.HandlerFunc {
	if s.transportAuth == nil {
		return next
	}
	wrapped := s.transportAuth(http.HandlerFunc(next))
	return func(w http.ResponseWriter, r *http.Request) {
		method := staticMethod
		if method == "" {
			method, r = peekMCPMethod(r)
		}
		ctx, classified := withDenyClassification(r.Context())
		// The route-admission refusal happens inside the credential
		// middleware, BEFORE next runs, so it can never mark the
		// denyClassification sentinel above -- that one is for an inner
		// handler that already counted its own denial. This second signal is
		// read by this wrapper instead, and only to pick the reason label.
		ctx, routePolicyDenied := auth.WithScopedRouteDenialSignal(ctx)
		r = r.WithContext(ctx)
		rec := &authDenyStatusRecorder{ResponseWriter: w, status: http.StatusOK}
		wrapped.ServeHTTP(rec, r)
		// Only count a generic "unauthenticated" denial when the inner handler
		// has NOT already classified this denial with a more specific reason.
		// A session-hijack 403 is recorded by handleHTTPMessage as
		// session_principal_mismatch and marks the sentinel; counting it again
		// here would inflate a misleading unauthenticated series (issue #5168
		// review P2).
		if classified.done {
			return
		}
		if rec.status == http.StatusUnauthorized || rec.status == http.StatusForbidden {
			// A route-admission refusal authenticated successfully and was
			// then refused on policy; labeling it "unauthenticated" would put
			// a correctly-configured governance mode into the series an
			// operator pages on.
			reason := mcpAuthDenyReasonUnauthenticated
			if routePolicyDenied() {
				reason = mcpAuthDenyReasonRoutePolicy
			}
			recordMCPTransportAuthDenied(r.Context(), method, reason)
		}
	}
}

// mcpMethodPeek is the minimal JSON-RPC envelope needed to label a denied
// request by method before a real handler decodes it.
type mcpMethodPeek struct {
	Method string `json:"method"`
}

// mcpMethodPeekLimit bounds how many leading bytes peekMCPMethod buffers to
// extract the JSON-RPC "method" for the denial metric label. This peek runs
// BEFORE auth, so it must not let an unauthenticated caller amplify memory by
// posting a giant body (net/http does not bound request bodies by default).
// A well-formed JSON-RPC envelope carries "method" near the front; 4 KiB is
// ample. A body whose method sits past the limit simply degrades to the
// "unknown" label -- the label is best-effort telemetry, never a correctness
// input.
const mcpMethodPeekLimit = 4 << 10

// peekedBody restores the full request body after peekMCPMethod buffers only
// its head: Read serves the buffered head followed by the untouched tail, and
// Close closes the original body. This keeps the authenticated handler's view
// of the body complete (no truncation of a legitimate large tools/call
// payload) while bounding the pre-auth buffered bytes to mcpMethodPeekLimit.
type peekedBody struct {
	io.Reader
	orig io.ReadCloser
}

func (b peekedBody) Close() error { return b.orig.Close() }

// peekMCPMethod buffers at most mcpMethodPeekLimit leading bytes of r.Body to
// read the JSON-RPC "method", stitches the untouched remainder back onto the
// request (so the eventual authenticated handler still decodes the full
// request), and returns the bounded method label. It never truncates the body
// the handler sees; only the pre-auth peek buffer is bounded.
func peekMCPMethod(r *http.Request) (string, *http.Request) {
	if r.Body == nil {
		return "unknown", r
	}
	orig := r.Body
	head, err := io.ReadAll(io.LimitReader(orig, mcpMethodPeekLimit))
	// Reconstruct the full body regardless of outcome: buffered head first,
	// then whatever remains unread on the original stream.
	r.Body = peekedBody{Reader: io.MultiReader(bytes.NewReader(head), orig), orig: orig}
	if err != nil {
		return "unknown", r
	}
	var peek mcpMethodPeek
	if jsonErr := json.Unmarshal(head, &peek); jsonErr != nil || peek.Method == "" {
		return "unknown", r
	}
	if !knownMCPMethods[peek.Method] {
		return "other", r
	}
	return peek.Method, r
}

// authDenyStatusRecorder captures the response status code so
// authenticatedTransportHandler can label the denied-request metric without
// buffering or altering the response body.
type authDenyStatusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *authDenyStatusRecorder) WriteHeader(status int) {
	if !w.wroteHeader {
		w.status = status
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *authDenyStatusRecorder) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(b)
}

// Flush forwards to the underlying writer when it implements http.Flusher.
// GET /sse depends on this: without it, wrapping handleSSE in transport auth
// would hide the SSE handler's flushing behind a non-Flusher wrapper.
func (w *authDenyStatusRecorder) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// authPrincipalKey derives a stable per-credential identity string from the
// AuthContext a transport-auth middleware placed on ctx, so an SSE session
// can bind the credential presented at GET /sse and later reject a
// POST /mcp/message?sessionId=... from a different principal (issue #5168
// session-hijack requirement).
//
// It returns "" when no AuthContext is present -- either transport auth is
// not configured, or the shared-token/dev-mode path let the request through
// without resolving one. Callers MUST treat "" as "binding not enforced",
// never as a principal that must match another empty principal: both sides of
// an unauthenticated deployment are equally open, so there is nothing to bind.
func authPrincipalKey(ctx context.Context) string {
	authCtx, ok := auth.AuthContextFromContext(ctx)
	if !ok {
		return ""
	}
	if authCtx.Mode == auth.AuthModeShared {
		// The shared bearer token has exactly one principal: whoever holds
		// the one configured secret. There is no finer-grained identity to
		// bind, and only one valid token can exist at a time, so a constant
		// key correctly represents "the shared-token holder" for every
		// session opened this way.
		return "shared"
	}
	return string(authCtx.Mode) + "|" + authCtx.TenantID + "|" + authCtx.WorkspaceID + "|" + authCtx.SubjectIDHash
}
