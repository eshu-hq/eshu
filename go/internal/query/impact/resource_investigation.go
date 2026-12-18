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
	Offset       int    `json:"offset"`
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
		resp := resourceInvestigationPage{pager: impactSectionPager{offset: req.Offset, limit: req.Limit}}.response(req, resourceInvestigationEmptyGrantResolution(req), nil)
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
		resp := resourceInvestigationPage{pager: impactSectionPager{offset: req.Offset, limit: req.Limit}}.response(req, resolution, nil)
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
			r.Context(), req.sectionRead(), selected, access,
		)
		if err != nil {
			if tracing.WriteGraphReadError(w, r, err, resourceInvestigationCapability) {
				return
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resourceInvestigationSectionsFailedMessage)
			return
		}
		// dns_targets and consuming_workloads page with the workload section;
		// the reverse reads stop at their fetch ceiling, so no continuation
		// may start at or past it.
		page := pageResourceInvestigationSections(req, workloads, incomingPaths, outgoingPaths, dnsTruncated, dnsTruncated, dnsTruncated)
		dnsTargets = page.pager.page(dnsTargets, dnsTruncated)
		prov.ConsumingWorkloads = page.workloads
		resp := page.response(req, resolution, selected)
		withholdImpactContinuationAt(resp, reverse.ProvenanceFetchCeiling)
		attachInvestigationReverseExtras(resp, dnsMeta, dnsTargets, prov)
		targetUID := querycontract.FirstNonEmptyString(selected.UID, selected.ID)
		h.attachLiveKubernetes(r.Context(), resp, selected.Labels, targetUID)
		h.attachObservabilityAndIncidents(r.Context(), resp, selected.Labels, targetUID, selected.RepoID)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(
			h.profile(),
			resourceInvestigationCapability,
			querycontract.TruthBasisHybrid,
			"resolved from bounded DNS record and reverse infrastructure provenance traversal",
		))
		return
	}

	if anchorLabel := resourceInvestigationAnchorLabel(selected); reverse.IsSupplyChainAnchorLabel(anchorLabel) {
		anchorKey := querycontract.FirstNonEmptyString(selected.UID, selected.ID)
		if anchorLabel == "SBOMDocument" || anchorLabel == "AdvisoryGroup" {
			anchorKey = selected.ID
		}
		sc, err := reverse.LoadSupplyChainTraceProvenance(r.Context(), h.Neo4j, access, anchorLabel, anchorKey, req.sectionRead().Limit)
		if err != nil {
			if tracing.WriteGraphReadError(w, r, err, resourceInvestigationCapability) {
				return
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resourceInvestigationSectionsFailedMessage)
			return
		}
		page := pageResourceInvestigationSections(req, sc.Workloads, nil, sc.Paths, sc.Truncated, false, sc.Truncated)
		resp := page.response(req, resolution, selected)
		if len(sc.SupplyChainContext) > 0 {
			resp["supply_chain_context"] = sc.SupplyChainContext
		}
		prov := reverse.BuildProvenanceFromInvestigation(selected.RepoID, page.workloads, nil, page.outgoing, access)
		attachInvestigationReverseExtras(resp, nil, nil, prov)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(
			h.profile(), resourceInvestigationCapability, querycontract.TruthBasisHybrid,
			"resolved from bounded supply-chain resource resolution, workload usage, and repository provenance paths",
		))
		return
	}
	if anchorLabel := resourceInvestigationAnchorLabel(selected); reverse.IsKnowledgeVaultAnchorLabel(anchorLabel) {
		h.serveKnowledgeVaultResourceInvestigation(w, r, req, resolution, selected, access, anchorLabel)
		return
	}

	workloads, workloadsTruncated, incomingPaths, incomingTruncated, outgoingPaths, outgoingTruncated, cloudEvidence, err := h.loadResourceInvestigationSectionsWithCloud(
		r.Context(), req.sectionRead(), selected, access,
	)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, resourceInvestigationCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resourceInvestigationSectionsFailedMessage)
		return
	}

	page := pageResourceInvestigationSections(req, workloads, incomingPaths, outgoingPaths, workloadsTruncated, incomingTruncated, outgoingTruncated)
	if resourceInvestigationAnchorLabel(selected) == "CloudResource" {
		page.withCloudConsumers(cloudEvidence.consumers, cloudEvidence.consumersSaturated)
	}
	resp := page.response(req, resolution, selected)
	prov := reverse.BuildProvenanceFromInvestigation(selected.RepoID, page.workloads, page.incoming, page.outgoing, access)
	prov = reverse.ApplyDerivedBuildRepos(prov, cloudEvidence.derivedBuilds, access)
	attachInvestigationReverseExtras(resp, nil, nil, prov)
	targetUID := querycontract.FirstNonEmptyString(selected.UID, selected.ID)
	h.attachLiveKubernetes(r.Context(), resp, selected.Labels, targetUID)
	h.attachObservabilityAndIncidents(r.Context(), resp, selected.Labels, targetUID, selected.RepoID)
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
	if err := validateImpactOffset(r.Offset); err != nil {
		return err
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
	case "queue", "database", "db", "cloud_resource", "cloud", "dns", "dns_record", "k8s", "k8s_resource", "kubernetes", "terraform", "terraform_resource", "module", "terraform_module", "work_item", "jira", "documentation", "runbook", "confluence", "vault", "vault_role", "vault_policy", "secret_path":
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

// attachObservabilityAndIncidents runs the independent observability and
// PagerDuty/incident enrichers concurrently for the selected investigation
// candidate. Failures are recorded on the span, logged as structured warnings,
// and never fail the investigation response.
func (h *Handler) attachObservabilityAndIncidents(ctx context.Context, resp map[string]any, labels []string, id, repoID string) {
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	obsGrant := obsassets.GrantFromAccess(access)
	fleetGrant := incident.FleetGrantFromAccess(access)
	obsLabel := pickTargetLabel(labels, observabilityTargetLabels)
	incLabel := pickTargetLabel(labels, incidentTargetLabels)

	var (
		obsSection   obsassets.EnrichmentSection
		obsErr       error
		fleetSection incident.FleetEnrichmentSection
		fleetErr     error
		wg           sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		obsSection, obsErr = h.Observability.ForGraphTarget(ctx, obsLabel, id, repoID, obsGrant)
	}()
	go func() {
		defer wg.Done()
		fleetSection, fleetErr = h.IncidentFleet.ForGraphTarget(ctx, incLabel, id, repoID, fleetGrant)
	}()
	wg.Wait()

	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.String("eshu.observability.status", string(obsSection.Status)),
		attribute.Int("eshu.observability.count", obsSection.Count),
		attribute.String("eshu.incidents.status", string(fleetSection.Status)),
		attribute.Int("eshu.incidents.count", fleetSection.Count),
	)
	if obsErr != nil {
		span.RecordError(obsErr)
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "resource investigation observability enrichment failed",
				telemetry.FailureClassAttr("observability_enrichment_read_failed"),
				"anchor_id", id,
				"error", obsErr.Error(),
			)
		}
	}
	if obsSection.Count > 0 || obsSection.Status == obsassets.EnrichmentStatusReadFailed {
		resp["observability"] = obsSection.Map()
	}
	if fleetErr != nil {
		span.RecordError(fleetErr)
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "resource investigation incidents enrichment failed",
				telemetry.FailureClassAttr("incident_fleet_read_failed"),
				"anchor_id", id,
				"error", fleetErr.Error(),
			)
		}
	}
	if fleetSection.Count > 0 || fleetSection.Status == incident.FleetSectionReadFailed {
		resp["incidents"] = fleetSection.Map()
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
