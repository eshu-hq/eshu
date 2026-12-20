// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Standalone route constants so scripts/verify-openapi.sh resolves every
// HandleFunc registration cleanly.
const sbomComponentsRoute = "GET /api/v0/supply-chain/sbom-components"

const codeScanningAlertsRoute = "GET /api/v0/supply-chain/code-scanning/alerts"

// #nosec G101 -- HTTP route pattern for metadata-only secret-scanning alerts, not a credential
const secretScanningAlertsRoute = "GET /api/v0/supply-chain/secret-scanning/alerts"

const (
	storeUnavailableMessage         = "supply-chain read models require the Postgres read-model store"
	sbomComponentsReadFailedMessage = "list SBOM components failed"
	codeScanningReadFailedMessage   = "list code scanning alerts failed"
	secretScanningReadFailedMessage = "list secret scanning alerts failed"
)

var handlerTracer = tracing.HandlerTracer()

// Handler exposes bounded, cursor-paged HTTP reads over sbom_components_current
// and security_scanning_alerts_current.
type Handler struct {
	Store   Store
	Content querycontract.ContentStore
	Profile querycontract.QueryProfile
	Logger  *slog.Logger
}

// Mount registers the three supply-chain current-state read-model routes.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc(sbomComponentsRoute, h.listSBOMComponents)
	mux.HandleFunc(codeScanningAlertsRoute, h.listCodeScanningAlerts)
	mux.HandleFunc(secretScanningAlertsRoute, h.listSecretScanningAlerts)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil || h.Profile == "" {
		return querycontract.ProfileProduction
	}
	return h.Profile
}

func (h *Handler) gate(w http.ResponseWriter, r *http.Request, capability string) bool {
	if querycontract.CapabilityUnsupported(h.profile(), capability) {
		querycontract.WriteContractError(w, r, http.StatusNotImplemented, storeUnavailableMessage,
			querycontract.ErrorCodeUnsupportedCapability, capability, h.profile(), querycontract.RequiredProfile(capability))
		return false
	}
	if h.Store == nil {
		querycontract.WriteContractError(w, r, http.StatusServiceUnavailable, storeUnavailableMessage,
			querycontract.ErrorCodeBackendUnavailable, capability, h.profile(), querycontract.RequiredProfile(capability))
		return false
	}
	return true
}

func parseLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		return DefaultLimit, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > MaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", MaxLimit))
		return 0, false
	}
	return limit, true
}

func (h *Handler) listSBOMComponents(w http.ResponseWriter, r *http.Request) {
	r, span := tracing.StartHandlerSpanWith(handlerTracer, r, telemetry.SpanQuerySBOMComponentsList, sbomComponentsRoute, CapabilitySBOMComponents)
	defer span.End()

	if !h.gate(w, r, CapabilitySBOMComponents) {
		return
	}
	limit, ok := parseLimit(w, r)
	if !ok {
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		writeEmptyPage(w, r, h.profile(), CapabilitySBOMComponents, "components", []SBOMComponentRow{}, limit, false)
		return
	}
	repoID, ok := selector.ResolveForRequestWithAccess(w, r, nil, h.Content, querycontract.QueryParam(r, "repository_id"), access, CapabilitySBOMComponents)
	if !ok {
		return
	}
	match := SBOMComponentMatch{
		PURL:          querycontract.QueryParam(r, "purl"),
		Ecosystem:     querycontract.QueryParam(r, "ecosystem"),
		PackageName:   querycontract.QueryParam(r, "package_name"),
		Version:       querycontract.QueryParam(r, "version"),
		SubjectDigest: querycontract.QueryParam(r, "subject_digest"),
		License:       querycontract.QueryParam(r, "license"),
		RepositoryID:  repoID,
		WorkloadID:    querycontract.QueryParam(r, "workload_id"),
		ScopeID:       querycontract.QueryParam(r, "scope_id"),
	}
	var after *SBOMComponentKeyset
	if rawCursor := querycontract.QueryParam(r, "cursor"); rawCursor != "" {
		decoded, err := decodeSBOMCursor(rawCursor, match)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		after = decoded
	}

	rows, err := h.Store.ListSBOMComponents(r.Context(), SBOMComponentFilter{
		Match: match,
		Grant: GrantFromAccess(access),
		After: after,
		Limit: limit + 1,
	})
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, CapabilitySBOMComponents) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, sbomComponentsReadFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	var nextArgs map[string]any
	body := map[string]any{
		"components": rows,
		"count":      len(rows),
		"limit":      limit,
		"truncated":  truncated,
	}
	if truncated && len(rows) > 0 {
		last := rows[len(rows)-1]
		if token, err := encodeSBOMCursor(match, SBOMComponentKeyset{
			ScopeID:      last.ScopeID,
			DocumentID:   last.DocumentID,
			ComponentKey: last.ComponentKey,
		}); err == nil {
			body["next_cursor"] = token
			nextArgs = map[string]any{"cursor": token}
		}
	}
	body["pagination"] = pagination.CursorLowerBound(len(rows), limit, after != nil, truncated, nextArgs, "")
	span.SetAttributes(attribute.Int("eshu.sbom_components.count", len(rows)), attribute.Bool("eshu.sbom_components.truncated", truncated))
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(), CapabilitySBOMComponents, querycontract.TruthBasisSemanticFacts,
		"resolved from the indexed sbom_components_current current-state read model",
	))
}

func (h *Handler) listCodeScanningAlerts(w http.ResponseWriter, r *http.Request) {
	r, span := tracing.StartHandlerSpanWith(handlerTracer, r, telemetry.SpanQueryCodeScanningAlertsList, codeScanningAlertsRoute, CapabilityCodeScanningAlerts)
	defer span.End()

	if !h.gate(w, r, CapabilityCodeScanningAlerts) {
		return
	}
	limit, ok := parseLimit(w, r)
	if !ok {
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		writeEmptyPage(w, r, h.profile(), CapabilityCodeScanningAlerts, "alerts", []CodeScanningAlertRow{}, limit, false)
		return
	}
	repoID, ok := selector.ResolveForRequestWithAccess(w, r, nil, h.Content, querycontract.QueryParam(r, "repository_id"), access, CapabilityCodeScanningAlerts)
	if !ok {
		return
	}
	match := ScanningAlertMatch{
		AlertKind:    AlertKindCodeScanning,
		RepositoryID: repoID,
		State:        querycontract.QueryParam(r, "state"),
		Severity:     querycontract.QueryParam(r, "severity"),
		RuleID:       querycontract.QueryParam(r, "rule_id"),
		Provider:     querycontract.QueryParam(r, "provider"),
		ScopeID:      querycontract.QueryParam(r, "scope_id"),
	}
	var after *ScanningAlertKeyset
	if rawCursor := querycontract.QueryParam(r, "cursor"); rawCursor != "" {
		decoded, err := decodeAlertCursor(rawCursor, match)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		after = decoded
	}

	rows, err := h.Store.ListCodeScanningAlerts(r.Context(), ScanningAlertFilter{
		Match: match,
		Grant: GrantFromAccess(access),
		After: after,
		Limit: limit + 1,
	})
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, CapabilityCodeScanningAlerts) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, codeScanningReadFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	var nextArgs map[string]any
	body := map[string]any{
		"alerts":    rows,
		"count":     len(rows),
		"limit":     limit,
		"truncated": truncated,
	}
	if truncated && len(rows) > 0 {
		last := rows[len(rows)-1]
		if token, err := encodeAlertCursor(match, ScanningAlertKeyset{
			ProviderUpdatedAt: last.ProviderUpdatedAt,
			AlertKey:          last.AlertKey,
			ScopeID:           last.ScopeID,
			Provider:          last.Provider,
			RepositoryID:      last.RepositoryID,
		}); err == nil {
			body["next_cursor"] = token
			nextArgs = map[string]any{"cursor": token}
		}
	}
	body["pagination"] = pagination.CursorLowerBound(len(rows), limit, after != nil, truncated, nextArgs, "")
	span.SetAttributes(attribute.Int("eshu.code_scanning_alerts.count", len(rows)), attribute.Bool("eshu.code_scanning_alerts.truncated", truncated))
	truth, ok := h.alertTruth(w, r, CapabilityCodeScanningAlerts, codeScanningReadFailedMessage, ScanningAlertFilter{
		Match: match, Grant: GrantFromAccess(access),
	}, "resolved from the indexed security_scanning_alerts_current read model (metadata only)")
	if !ok {
		return
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, truth)
}

func (h *Handler) listSecretScanningAlerts(w http.ResponseWriter, r *http.Request) {
	r, span := tracing.StartHandlerSpanWith(handlerTracer, r, telemetry.SpanQuerySecretScanningAlertsList, secretScanningAlertsRoute, CapabilitySecretScanningAlerts)
	defer span.End()

	if !h.gate(w, r, CapabilitySecretScanningAlerts) {
		return
	}
	limit, ok := parseLimit(w, r)
	if !ok {
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		writeEmptyPage(w, r, h.profile(), CapabilitySecretScanningAlerts, "alerts", []SecretScanningAlertRow{}, limit, true)
		return
	}
	repoID, ok := selector.ResolveForRequestWithAccess(w, r, nil, h.Content, querycontract.QueryParam(r, "repository_id"), access, CapabilitySecretScanningAlerts)
	if !ok {
		return
	}
	match := ScanningAlertMatch{
		AlertKind:    AlertKindSecretScanning,
		RepositoryID: repoID,
		State:        querycontract.QueryParam(r, "state"),
		SecretType:   querycontract.QueryParam(r, "secret_type"),
		Validity:     querycontract.QueryParam(r, "validity"),
		Resolution:   querycontract.QueryParam(r, "resolution"),
		Provider:     querycontract.QueryParam(r, "provider"),
		ScopeID:      querycontract.QueryParam(r, "scope_id"),
	}
	var after *ScanningAlertKeyset
	if rawCursor := querycontract.QueryParam(r, "cursor"); rawCursor != "" {
		decoded, err := decodeAlertCursor(rawCursor, match)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		after = decoded
	}

	rows, err := h.Store.ListSecretScanningAlerts(r.Context(), ScanningAlertFilter{
		Match: match,
		Grant: GrantFromAccess(access),
		After: after,
		Limit: limit + 1,
	})
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, CapabilitySecretScanningAlerts) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, secretScanningReadFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	var nextArgs map[string]any
	body := map[string]any{
		"alerts":        rows,
		"count":         len(rows),
		"limit":         limit,
		"truncated":     truncated,
		"metadata_only": true,
	}
	if truncated && len(rows) > 0 {
		last := rows[len(rows)-1]
		if token, err := encodeAlertCursor(match, ScanningAlertKeyset{
			ProviderUpdatedAt: last.ProviderUpdatedAt,
			AlertKey:          last.AlertKey,
			ScopeID:           last.ScopeID,
			Provider:          last.Provider,
			RepositoryID:      last.RepositoryID,
		}); err == nil {
			body["next_cursor"] = token
			nextArgs = map[string]any{"cursor": token}
		}
	}
	body["pagination"] = pagination.CursorLowerBound(len(rows), limit, after != nil, truncated, nextArgs, "")
	span.SetAttributes(attribute.Int("eshu.secret_scanning_alerts.count", len(rows)), attribute.Bool("eshu.secret_scanning_alerts.truncated", truncated))
	truth, ok := h.alertTruth(w, r, CapabilitySecretScanningAlerts, secretScanningReadFailedMessage, ScanningAlertFilter{
		Match: match, Grant: GrantFromAccess(access),
	}, "resolved from the indexed security_scanning_alerts_current read model; strictly metadata-only without raw secrets, snippets, SARIF messages, or free-text dismissal comments")
	if !ok {
		return
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, truth)
}

// alertTruth builds the truth envelope for a scanning alert list and, when
// the store reports an incomplete latest-generation verdict for a scope in
// the caller's grant, discloses a bounded-coverage omission (#12785): a
// page-capped generation never swept its out-of-window rows, so the rows
// returned may be only the in-window prefix. The omission total counts the
// incomplete coverage scopes in the page's scope set. A failed coverage
// read fails the request rather than silently presenting the page as
// complete.
func (h *Handler) alertTruth(w http.ResponseWriter, r *http.Request, capability, failedMessage string, filter ScanningAlertFilter, reason string) (*querycontract.TruthEnvelope, bool) {
	truth := querycontract.BuildTruthEnvelope(h.profile(), capability, querycontract.TruthBasisSemanticFacts, reason)
	coverageStore, ok := h.Store.(CoverageStore)
	if !ok {
		return truth, true
	}
	coverage, err := coverageStore.ListIncompleteScanningAlertCoverage(r.Context(), filter)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, capability) {
			return nil, false
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, failedMessage)
		return nil, false
	}
	if len(coverage) == 0 {
		return truth, true
	}
	truth.Omissions = append(truth.Omissions, querycontract.TruthOmission{
		Section: "alerts", Detail: "bounded_coverage", Total: len(coverage),
	})
	truth.Reason += "; bounded collection coverage: the latest generation was incomplete for one or more scopes, so alerts outside the collector's pagination window may be omitted or stale"
	return truth, true
}

func writeEmptyPage(w http.ResponseWriter, r *http.Request, profile querycontract.QueryProfile, capability, key string, items any, limit int, metadataOnly bool) {
	hasCursor := querycontract.QueryParam(r, "cursor") != ""
	body := map[string]any{
		key:          items,
		"count":      0,
		"limit":      limit,
		"truncated":  false,
		"pagination": pagination.CursorExact(0, limit, 0, hasCursor, false, nil, ""),
	}
	if metadataOnly {
		body["metadata_only"] = true
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		profile, capability, querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead,
	))
}
