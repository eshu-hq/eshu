// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/impact/reverse"
	"github.com/eshu-hq/eshu/go/internal/query/incident"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	resourceInvestigationCapability   = "platform_impact.resource_investigation"
	resourceInvestigationDefaultLimit = 25
	resourceInvestigationMaxLimit     = 100
	resourceInvestigationDefaultDepth = 4
	ResourceInvestigationMaxDepth     = 8
)

// Fixed failure bodies for the resource investigation route. The backend error
// goes to the request span, never the body (#7674).
const (
	resourceInvestigationTargetFailedMessage   = "resource investigation target resolution failed"
	resourceInvestigationSectionsFailedMessage = "resource investigation section read failed"
)

// ResourceInvestigationRequest is the resource-investigation query. Exported
// because root live-backend and backend-parity tests build it; the home stays
// this package. See #6060.
type ResourceInvestigationRequest struct {
	Query        string `json:"query"`
	ResourceID   string `json:"resource_id"`
	ResourceType string `json:"resource_type"`
	Environment  string `json:"environment"`
	MaxDepth     int    `json:"max_depth"`
	Limit        int    `json:"limit"`
}

// ResourceInvestigationCandidate is a resolved resource anchor. Exported
// because root live-backend and backend-parity tests build it; the home stays
// this package. See #6060.
type ResourceInvestigationCandidate struct {
	ID string
	// UID is the node's uid property (empty when the node carries none). It is
	// an internal anchor key, never part of the candidate response map: a
	// CloudResource read anchors on it through the uid unique constraint
	// instead of the unindexed coalesce identity (#12428).
	UID           string
	Name          string
	Labels        []string
	ResourceType  string
	Provider      string
	Environment   string
	RepoID        string
	ConfigPath    string
	Source        string
	ResourceID    string
	Arn           string
	ResourceKind  string
	ResourceClass string
}

func (h *Handler) investigateResource(w http.ResponseWriter, r *http.Request) {
	r, span := tracing.StartHandlerSpanWith(queryHandlerTracer,
		r,
		telemetry.SpanQueryResourceInvestigation,
		"POST /api/v0/impact/resource-investigation",
		resourceInvestigationCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), resourceInvestigationCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"resource investigation requires authoritative platform truth",
			querycontract.ErrorCodeUnsupportedCapability,
			resourceInvestigationCapability,
			h.profile(),
			querycontract.RequiredProfile(resourceInvestigationCapability),
		)
		return
	}

	var req ResourceInvestigationRequest
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := req.normalize(); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	// #5167 W3: resourceInvestigationResolverCypher matches by free-text/exact
	// selector across every supported infra label with no repo scoping in the
	// Cypher itself, so an empty grant short-circuits to "no match" without
	// running the resolver query, and resolveResourceInvestigationTarget filters
	// the resolved candidates by the caller's grant below.
	if access := querycontract.RepositoryAccessFilterFromContext(r.Context()); access.Empty() {
		resp := resourceInvestigationResponse(req, resourceInvestigationEmptyGrantResolution(req), nil, nil, nil, nil, false)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(
			h.profile(),
			resourceInvestigationCapability,
			querycontract.TruthBasisHybrid,
			"resolved resource ambiguity before graph traversal",
		))
		return
	}

	selected, resolution, err := h.resolveResourceInvestigationTarget(r.Context(), req)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, resourceInvestigationCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resourceInvestigationTargetFailedMessage)
		return
	}
	if selected == nil {
		resp := resourceInvestigationResponse(req, resolution, nil, nil, nil, nil, false)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(
			h.profile(),
			resourceInvestigationCapability,
			querycontract.TruthBasisHybrid,
			"resolved resource ambiguity before graph traversal",
		))
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if resourceInvestigationAnchorLabel(selected) == "DNSRecord" {
		workloads, incomingPaths, outgoingPaths, dnsMeta, dnsTargets, prov, dnsTruncated, err := h.loadDNSResourceInvestigation(
			r.Context(), req, selected, access,
		)
		if err != nil {
			if tracing.WriteGraphReadError(w, r, err, resourceInvestigationCapability) {
				return
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resourceInvestigationSectionsFailedMessage)
			return
		}
		resp := resourceInvestigationResponse(req, resolution, selected, workloads, incomingPaths, outgoingPaths, dnsTruncated)
		attachInvestigationReverseExtras(resp, dnsMeta, dnsTargets, prov)
		targetUID := querycontract.FirstNonEmptyString(selected.UID, selected.ID)
		h.attachLiveKubernetes(r.Context(), resp, selected.Labels, targetUID)
		h.attachObservability(r.Context(), resp, selected.Labels, targetUID, selected.RepoID)
		h.attachIncidents(r.Context(), resp, selected.Labels, targetUID, selected.RepoID)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(
			h.profile(),
			resourceInvestigationCapability,
			querycontract.TruthBasisHybrid,
			"resolved from bounded DNS record and reverse infrastructure provenance traversal",
		))
		return
	}

	workloads, workloadsTruncated, incomingPaths, incomingTruncated, outgoingPaths, outgoingTruncated, err := h.loadResourceInvestigationSections(
		r.Context(), req, selected, access,
	)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, resourceInvestigationCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resourceInvestigationSectionsFailedMessage)
		return
	}

	truncated := workloadsTruncated || incomingTruncated || outgoingTruncated
	resp := resourceInvestigationResponse(req, resolution, selected, workloads, incomingPaths, outgoingPaths, truncated)
	prov := reverse.BuildProvenanceFromInvestigation(selected.RepoID, workloads, incomingPaths, outgoingPaths, access)
	attachInvestigationReverseExtras(resp, nil, nil, prov)
	targetUID := querycontract.FirstNonEmptyString(selected.UID, selected.ID)
	h.attachLiveKubernetes(r.Context(), resp, selected.Labels, targetUID)
	h.attachObservability(r.Context(), resp, selected.Labels, targetUID, selected.RepoID)
	h.attachIncidents(r.Context(), resp, selected.Labels, targetUID, selected.RepoID)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(
		h.profile(),
		resourceInvestigationCapability,
		querycontract.TruthBasisHybrid,
		"resolved from bounded resource resolution, workload usage, and repository provenance paths",
	))
}

func (h *Handler) loadResourceInvestigationSections(
	ctx context.Context,
	req ResourceInvestigationRequest,
	selected *ResourceInvestigationCandidate,
	access querycontract.RepositoryAccessFilter,
) (
	[]map[string]any,
	bool,
	[]map[string]any,
	bool,
	[]map[string]any,
	bool,
	error,
) {
	if resourceInvestigationAnchorLabel(selected) == "" {
		return nil, false, nil, false, nil, false, fmt.Errorf(
			"resolved resource %q has no supported infrastructure label",
			selected.ID,
		)
	}

	var (
		workloads          []map[string]any
		workloadsTruncated bool
		incomingPaths      []map[string]any
		incomingTruncated  bool
		outgoingPaths      []map[string]any
		outgoingTruncated  bool
		wg                 sync.WaitGroup
	)
	errCh := make(chan error, 3)
	wg.Add(3)
	go func() {
		defer wg.Done()
		var err error
		workloads, workloadsTruncated, err = h.ResourceInvestigationWorkloads(ctx, req, selected, access)
		if err != nil {
			errCh <- err
		}
	}()
	go func() {
		defer wg.Done()
		var err error
		incomingPaths, incomingTruncated, err = h.ResourceInvestigationRepoPaths(ctx, req, selected, "incoming", access)
		if err != nil {
			errCh <- err
		}
	}()
	go func() {
		defer wg.Done()
		var err error
		outgoingPaths, outgoingTruncated, err = h.ResourceInvestigationRepoPaths(ctx, req, selected, "outgoing", access)
		if err != nil {
			errCh <- err
		}
	}()
	wg.Wait()
	close(errCh)
	var sectionErrs []error
	for err := range errCh {
		sectionErrs = append(sectionErrs, err)
	}
	if len(sectionErrs) > 0 {
		return nil, false, nil, false, nil, false, errors.Join(sectionErrs...)
	}
	return workloads, workloadsTruncated, incomingPaths, incomingTruncated, outgoingPaths, outgoingTruncated, nil
}

func (r *ResourceInvestigationRequest) normalize() error {
	r.Query = strings.TrimSpace(r.Query)
	r.ResourceID = strings.TrimSpace(r.ResourceID)
	r.ResourceType = normalizeResourceInvestigationType(r.ResourceType)
	r.Environment = strings.TrimSpace(r.Environment)
	if r.Limit <= 0 {
		r.Limit = resourceInvestigationDefaultLimit
	}
	if r.Limit > resourceInvestigationMaxLimit {
		r.Limit = resourceInvestigationMaxLimit
	}
	if r.MaxDepth <= 0 {
		r.MaxDepth = resourceInvestigationDefaultDepth
	}
	if r.MaxDepth > ResourceInvestigationMaxDepth {
		r.MaxDepth = ResourceInvestigationMaxDepth
	}
	if r.selector() == "" {
		return fmt.Errorf("query or resource_id is required")
	}
	return nil
}

func (r ResourceInvestigationRequest) selector() string {
	if r.ResourceID != "" {
		return r.ResourceID
	}
	return r.Query
}

func normalizeResourceInvestigationType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "queue", "database", "db", "cloud_resource", "cloud", "dns", "dns_record", "k8s", "k8s_resource", "kubernetes", "terraform", "terraform_resource", "module", "terraform_module":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return ""
	}
}

// resourceInvestigationEmptyGrantResolution builds the "no match" resolution
// envelope for a scoped caller with an empty grant, mirroring the shape
// resolveResourceInvestigationTarget returns for a zero-candidate resolution
// so an empty-grant caller cannot distinguish "no such resource" from "no
// granted repositories".
func resourceInvestigationEmptyGrantResolution(req ResourceInvestigationRequest) map[string]any {
	return map[string]any{
		"input":         req.selector(),
		"resource_type": req.ResourceType,
		"status":        "no_match",
		"candidates":    []map[string]any{},
		"truncated":     false,
	}
}

// attachLiveKubernetes adds the live_kubernetes section for an anchor the
// #12231 bridges key exactly (a CloudResource or DNSRecord whose id is its
// uid). It is attached when objects are bound or the live read failed; a
// failure is recorded on the active span, logged with failure_class
// live_kubernetes_read_failed, and never fails the route.
func (h *Handler) attachLiveKubernetes(ctx context.Context, resp map[string]any, labels []string, id string) {
	grant := kubernetes.GrantFromAccess(querycontract.RepositoryAccessFilterFromContext(ctx))
	section, err := h.LiveKubernetes.ForGraphTarget(ctx, labels, id, grant)
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.String("eshu.live_kubernetes.status", string(section.Status)),
		attribute.Int("eshu.live_kubernetes.objects", section.Count),
	)
	if err != nil {
		span.RecordError(err)
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "live kubernetes enrichment failed",
				telemetry.FailureClassAttr("live_kubernetes_read_failed"),
				"anchor_id", id,
				"error", err.Error(),
			)
		}
	}
	if section.Count > 0 || section.Status == kubernetes.LiveSectionReadFailed {
		resp["live_kubernetes"] = section.Map()
	}
}

// attachObservability adds bounded observability dashboards, alert rules,
// firing counts, and OBSERVED_CALLS for the selected investigation candidate.
// Failures are recorded on the span, logged as structured warnings, and never
// fail the investigation response.
func (h *Handler) attachObservability(ctx context.Context, resp map[string]any, labels []string, id, repoID string) {
	grant := obsassets.GrantFromAccess(querycontract.RepositoryAccessFilterFromContext(ctx))
	label := pickTargetLabel(labels, observabilityTargetLabels)
	section, err := h.Observability.ForGraphTarget(ctx, label, id, repoID, grant)
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.String("eshu.observability.status", string(section.Status)),
		attribute.Int("eshu.observability.count", section.Count),
	)
	if err != nil {
		span.RecordError(err)
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "resource investigation observability enrichment failed",
				telemetry.FailureClassAttr("observability_enrichment_read_failed"),
				"anchor_id", id,
				"error", err.Error(),
			)
		}
	}
	if section.Count > 0 || section.Status == obsassets.EnrichmentStatusReadFailed {
		resp["observability"] = section.Map()
	}
}

// attachIncidents adds bounded PagerDuty services, escalation policies,
// redacted on-call schedules, and recent incidents for the selected
// investigation candidate. Failures are recorded on the span, logged as
// structured warnings, and never fail the investigation response.
func (h *Handler) attachIncidents(ctx context.Context, resp map[string]any, labels []string, id, repoID string) {
	grant := incident.FleetGrantFromAccess(querycontract.RepositoryAccessFilterFromContext(ctx))
	label := pickTargetLabel(labels, incidentTargetLabels)
	section, err := h.IncidentFleet.ForGraphTarget(ctx, label, id, repoID, grant)
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.String("eshu.incidents.status", string(section.Status)),
		attribute.Int("eshu.incidents.count", section.Count),
	)
	if err != nil {
		span.RecordError(err)
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "resource investigation incidents enrichment failed",
				telemetry.FailureClassAttr("incident_fleet_read_failed"),
				"anchor_id", id,
				"error", err.Error(),
			)
		}
	}
	if section.Count > 0 || section.Status == incident.FleetSectionReadFailed {
		resp["incidents"] = section.Map()
	}
}

var (
	observabilityTargetLabels = map[string]struct{}{
		"Workload":            {},
		"KubernetesWorkload":  {},
		"Repository":          {},
		"KubernetesNamespace": {},
		"PagerDutyService":    {},
		"Incident":            {},
		"TempoService":        {},
	}
	incidentTargetLabels = map[string]struct{}{
		"Workload":         {},
		"Repository":       {},
		"PagerDutyService": {},
		"Incident":         {},
		"AlertRule":        {},
		"EscalationPolicy": {},
		"OnCallSchedule":   {},
	}
)

func pickTargetLabel(labels []string, preferred map[string]struct{}) string {
	first := ""
	for _, raw := range labels {
		label := strings.TrimSpace(raw)
		if label == "" {
			continue
		}
		if first == "" {
			first = label
		}
		if _, ok := preferred[label]; ok {
			return label
		}
	}
	return first
}
