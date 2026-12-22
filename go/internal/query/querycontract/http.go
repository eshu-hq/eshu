// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package querycontract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/fields"
)

// EnvelopeMIMEType selects the stable Eshu response envelope.
const EnvelopeMIMEType = "application/eshu.envelope+json"

// AcceptsEnvelope reports whether a request negotiated the Eshu envelope.
func AcceptsEnvelope(r *http.Request) bool {
	return r != nil && strings.Contains(r.Header.Get("Accept"), EnvelopeMIMEType)
}

// WriteJSON writes one JSON response.
func WriteJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(value)
}

// StatusClientClosedRequest is the nonstandard 499 status a query route
// answers when the caller canceled its own request before the server failed.
// net/http has no constant for it. The client is gone and never reads the
// body, so the status exists for access logs, the otelhttp
// http.response.status_code metric, and MCP dispatch, which all tell it apart
// from a 500 server fault. The tracing package's server-failure helpers are
// the only writers; they leave the span status unset for it.
const StatusClientClosedRequest = 499

// WriteError writes a plain JSON error response.
func WriteError(w http.ResponseWriter, status int, message string) {
	WriteJSON(w, status, map[string]any{"error": http.StatusText(status), "detail": message})
}

// WriteSuccess writes either an envelope or the plain data payload. A request
// that names a fields query parameter gets data projected to those paths.
func WriteSuccess(w http.ResponseWriter, r *http.Request, status int, data any, truth *TruthEnvelope) {
	set, err := fields.FromRequest(r)
	if err != nil {
		WriteErrorEnvelope(w, r, http.StatusBadRequest, &ErrorEnvelope{Code: ErrorCodeInvalidArgument, Message: err.Error()})
		return
	}
	if !set.Empty() && status < http.StatusMultipleChoices {
		data = projectData(set, data)
	}
	if AcceptsEnvelope(r) {
		WriteJSON(w, status, ResponseEnvelope{Data: data, Truth: truth})
		return
	}
	WriteJSON(w, status, data)
}

// projectData decodes data to JSON values, keeping integers exact, and applies
// set. Data that cannot round-trip is returned unchanged for WriteJSON to
// report as before.
func projectData(set fields.Set, data any) any {
	encoded, err := json.Marshal(data)
	if err != nil {
		return data
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return data
	}
	return set.Project(decoded)
}

// WriteErrorEnvelope writes either a canonical envelope or a plain error.
func WriteErrorEnvelope(w http.ResponseWriter, r *http.Request, status int, errEnv *ErrorEnvelope) {
	if errEnv == nil {
		WriteError(w, status, http.StatusText(status))
		return
	}
	if status == http.StatusServiceUnavailable && errEnv.retryable {
		// Only the verdicts marked retryable (a graph outage, a stale or
		// timed-out PostgreSQL reader, an unreachable identity store) reach
		// here; the marker is
		// set per verdict, not derived from the status (#7536). Any other 503
		// backend_unavailable, such as
		// an unconfigured graph backend, is a permanent state and carries no
		// hint. MCP callers get the same hint from the envelope details because
		// the dispatcher does not forward headers.
		w.Header().Set("Retry-After", strconv.Itoa(BackendUnavailableRetryAfterSeconds))
	}
	if AcceptsEnvelope(r) {
		WriteJSON(w, status, ResponseEnvelope{Error: errEnv})
		return
	}
	WriteError(w, status, errEnv.Message)
}

// WriteContractError writes a capability/profile error using negotiated shape.
func WriteContractError(
	w http.ResponseWriter,
	r *http.Request,
	status int,
	message string,
	errCode ErrorCode,
	capability string,
	currentProfile QueryProfile,
	requiredProfile QueryProfile,
) {
	if AcceptsEnvelope(r) {
		WriteJSON(w, status, ResponseEnvelope{Error: &ErrorEnvelope{
			Code: errCode, Message: message, Capability: capability,
			Profiles: &ErrorProfiles{Current: currentProfile, Required: requiredProfile},
		}})
		return
	}
	WriteError(w, status, message)
}

// maxRequestBodyBytes caps every body ReadJSON and ReadJSONPositiveLimit
// decode at 1 MiB, the bound the sibling intake plane already applies
// (#10203 L5). No query or mutation body legitimately exceeds it; handlers
// with a tighter contract keep wrapping their own smaller cap first.
const maxRequestBodyBytes = 1 << 20

// ReadJSON decodes one request body and closes it. Unknown fields and
// trailing data fail closed so a misspelled narrowing field can never
// silently widen a mutation or a query; an unknown field is named in the
// error, while trailing data is rejected without naming a field. Bodies
// over maxRequestBodyBytes fail with an error wrapping
// *http.MaxBytesError (detect it with errors.As); callers keep answering
// their existing 400, so the refusal stays fail-closed without a new
// status contract on every route.
func ReadJSON(r *http.Request, value any) error {
	if r.Body == nil {
		return fmt.Errorf("request body is required")
	}
	defer func() { _ = r.Body.Close() }()
	decoder := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxRequestBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return fmt.Errorf("invalid JSON: %w", err)
		}
		return errors.New("invalid JSON: unexpected trailing data after the request object")
	}
	return nil
}

// ErrLimitBelowMinimum is returned by ReadJSONPositiveLimit when a request
// body names a limit below 1. Routes that use it declare `minimum: 1` on limit.
var ErrLimitBelowMinimum = errors.New("limit must be >= 1")

// ReadJSONPositiveLimit strictly decodes the request body like ReadJSON and
// then refuses an explicit top-level "limit" below 1 with
// ErrLimitBelowMinimum. An omitted or null limit is accepted, so the route
// still applies its default; only a caller that sent "limit": 0 (or a
// negative value) gets the 400 its OpenAPI minimum promises. Request structs
// keep a plain int Limit, so Go callers that leave it zero are unaffected.
func ReadJSONPositiveLimit(r *http.Request, value any) error {
	if r.Body == nil {
		return fmt.Errorf("request body is required")
	}
	body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxRequestBodyBytes))
	_ = r.Body.Close()
	if err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err := ReadJSON(r, value); err != nil {
		return err
	}
	// The strict decode above accepted the body, so this lenient probe for
	// the limit key alone cannot fail on shape.
	var probe struct {
		Limit *int `json:"limit"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if probe.Limit != nil && *probe.Limit < 1 {
		return ErrLimitBelowMinimum
	}
	return nil
}

// UnknownFieldSuffix returns ": json: unknown field \"...\"" when err wraps
// a strict-decode unknown-field error, and "" otherwise. Handlers whose 400
// keeps a fixed operator message (identity and provider-config mutations,
// local-identity, setup, TOTP and api-token handlers, and the
// browser-session context switch, whose bodies can carry secrets) append
// it so the answer still names the misspelled field. A Go unknown-field error carries only the field name,
// never a request value, so the suffix cannot echo a secret; every other
// decode error (syntax, type mismatch) yields "" and the fixed message
// stands alone.
func UnknownFieldSuffix(err error) string {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if strings.HasPrefix(e.Error(), "json: unknown field ") {
			return ": " + e.Error()
		}
	}
	return ""
}

// QueryParam returns one trimmed query parameter.
func QueryParam(r *http.Request, key string) string {
	return strings.TrimSpace(r.URL.Query().Get(key))
}

// QueryParamInt returns one integer query parameter or defaultValue.
func QueryParamInt(r *http.Request, key string, defaultValue int) int {
	raw := QueryParam(r, key)
	if raw == "" {
		return defaultValue
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return defaultValue
	}
	return value
}

// PathParam returns one trimmed ServeMux path value.
func PathParam(r *http.Request, name string) string {
	return strings.TrimSpace(r.PathValue(name))
}

// ParseBoundedLimit reads the limit query param, applying the default when
// blank and rejecting values outside [1, max]. It lives here (not in a
// handler family) so the repository routes and the surface-inventory stayer
// share one bound without importing each other (#6060, lane B B3).
func ParseBoundedLimit(w http.ResponseWriter, r *http.Request, def, max int) (int, bool) {
	raw := QueryParam(r, "limit")
	if raw == "" {
		return def, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > max {
		WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be an integer in [1, %d]", max))
		return 0, false
	}
	return limit, true
}

// CapabilityUnsupported reports whether profile has no truth ceiling for capability.
func CapabilityUnsupported(profile QueryProfile, capability string) bool {
	return maxTruthLevel(capability, profile) == nil
}

// RequiredProfile returns the minimum profile registered for capability.
func RequiredProfile(capability string) QueryProfile {
	support, ok := CapabilitySupportFor(capability)
	if !ok || support.RequiredProfile == "" {
		return ProfileLocalFullStack
	}
	return support.RequiredProfile
}

// ParseOffset reads the offset query param, defaulting to 0 and rejecting a
// negative or non-numeric value with 400. It is the pagination twin of
// ParseBoundedLimit and lives here for the same reason: every handler family
// that paginates needs it, so it cannot belong to any one of them (#6642).
func ParseOffset(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := QueryParam(r, "offset")
	if raw == "" {
		return 0, true
	}
	offset, err := strconv.Atoi(raw)
	if err != nil || offset < 0 {
		WriteError(w, http.StatusBadRequest, "offset must be a non-negative integer")
		return 0, false
	}
	return offset, true
}

// NextOffset returns the offset a caller should request next, or nil when the
// page was not truncated. Returning any rather than *int keeps it directly
// assignable to a JSON response field that must serialize as null.
func NextOffset(offset, limit int, truncated bool) any {
	if !truncated {
		return nil
	}
	return offset + limit
}

// ParseCatalogView reads the view query param, which selects between the
// compact and full projection of a catalog response. Blank means compact.
func ParseCatalogView(w http.ResponseWriter, r *http.Request) (full bool, ok bool) {
	switch raw := QueryParam(r, "view"); raw {
	case "", "compact":
		return false, true
	case "full":
		return true, true
	default:
		WriteError(w, http.StatusBadRequest, "view must be compact or full")
		return false, false
	}
}
