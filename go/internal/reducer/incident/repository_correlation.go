// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/metric"

	incidentcontract "github.com/eshu-hq/eshu/go/internal/contract/incident"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// IncidentRepositoryCorrelationOutcome names the reducer decision for one
// incident-routing-to-repository correlation. The outcomes mirror the
// exact/derived/ambiguous/rejected discipline of the service catalog
// correlation (service_catalog_correlation.go): only confident outcomes carry a
// durable repository edge; everything weaker stays provenance-only.
type IncidentRepositoryCorrelationOutcome string

const (
	// IncidentRepositoryCorrelationExact means one PagerDuty provider service id
	// resolved to exactly one applied Terraform-state service whose backend
	// locator is owned by exactly one repository. The provider id matched
	// directly (incident.Service.ID == applied provider_object_id), so the edge
	// is the strongest durable signal.
	IncidentRepositoryCorrelationExact IncidentRepositoryCorrelationOutcome = "exact"
	// IncidentRepositoryCorrelationDerived means the applied service resolved to
	// exactly one owning repository through the durable backend-locator join, but
	// the provider id matched only after deterministic normalization rather than
	// a raw equality. It is still durable and edge-bearing.
	IncidentRepositoryCorrelationDerived IncidentRepositoryCorrelationOutcome = "derived"
	// IncidentRepositoryCorrelationAmbiguous means the provider service id mapped
	// to applied services owned by more than one distinct repository (or the
	// backend resolver reported an ambiguous owner). No edge is emitted: a tenant
	// boundary cannot pick a winner.
	IncidentRepositoryCorrelationAmbiguous IncidentRepositoryCorrelationOutcome = "ambiguous"
	// IncidentRepositoryCorrelationUnresolved means the applied service exists but
	// no Eshu-known config repository owns its Terraform backend locator (state is
	// operator-owned outside the repo set, or the backend fact is not ingested
	// yet). No edge is emitted.
	IncidentRepositoryCorrelationUnresolved IncidentRepositoryCorrelationOutcome = "unresolved"
	// IncidentRepositoryCorrelationRejected means the routing signal is too weak
	// for a durable edge: a blank provider id, a name-fingerprint-only match, or a
	// non-service resource class. It is provenance only and never edge-bearing.
	IncidentRepositoryCorrelationRejected IncidentRepositoryCorrelationOutcome = "rejected"
)

// AppliedPagerDutyServiceRouting is one durable applied PagerDuty service
// routing fact, as read from the incident_routing.applied_pagerduty_resource
// fact store.
type AppliedPagerDutyServiceRouting = incidentcontract.AppliedPagerDutyServiceRouting

// BackendRepositoryResolution is the durable outcome of resolving one Terraform
// backend locator to its owning config repository.
type BackendRepositoryResolution = incidentcontract.BackendRepositoryResolution

// IncidentRepositoryCorrelationDecision records one bounded incident-routing
// correlation decision. Only Exact and Derived decisions carry a non-empty
// RepositoryID and ProvenanceOnly=false; every weaker outcome leaves
// RepositoryID blank and ProvenanceOnly=true so a downstream scoped predicate
// stays fail-closed.
type IncidentRepositoryCorrelationDecision struct {
	Provider               string
	ProviderServiceID      string
	BackendKind            string
	LocatorHash            string
	RepositoryID           string
	Outcome                IncidentRepositoryCorrelationOutcome
	Reason                 string
	ProvenanceOnly         bool
	CandidateRepositoryIDs []string
	EvidenceFactIDs        []string
}

// IncidentRepositoryCorrelationWrite carries decisions for durable publication.
type IncidentRepositoryCorrelationWrite struct {
	IntentID     string
	ScopeID      string
	GenerationID string
	SourceSystem string
	Cause        string
	Decisions    []IncidentRepositoryCorrelationDecision
}

// IncidentRepositoryCorrelationWriteResult summarizes durable correlation writes.
type IncidentRepositoryCorrelationWriteResult struct {
	FactsWritten    int
	EvidenceSummary string
}

// IncidentRepositoryCorrelationWriter persists reducer-owned incident-routing
// repository correlations.
type IncidentRepositoryCorrelationWriter interface {
	WriteIncidentRepositoryCorrelations(
		context.Context, IncidentRepositoryCorrelationWrite,
	) (IncidentRepositoryCorrelationWriteResult, error)
}

// AppliedPagerDutyServiceRoutingLoader loads the applied PagerDuty service
// routing facts for one scope generation. It is the seam that hides the fact
// store from the handler.
type AppliedPagerDutyServiceRoutingLoader interface {
	LoadAppliedPagerDutyServiceRouting(
		ctx context.Context, scopeID, generationID string,
	) ([]AppliedPagerDutyServiceRouting, error)
}

// BackendRepositoryResolver resolves one Terraform backend locator to its owning
// config repository. It is the narrow projection of tfstatebackend.Resolver the
// builder depends on, so the durable join is unit-testable without Postgres.
type BackendRepositoryResolver interface {
	ResolveBackendRepository(
		ctx context.Context, backendKind, locatorHash string,
	) (BackendRepositoryResolution, error)
}

// incidentRepositoryCorrelationOutcomes lists every outcome in deterministic
// order for counter emission and summaries.
func incidentRepositoryCorrelationOutcomes() []IncidentRepositoryCorrelationOutcome {
	return []IncidentRepositoryCorrelationOutcome{
		IncidentRepositoryCorrelationExact,
		IncidentRepositoryCorrelationDerived,
		IncidentRepositoryCorrelationAmbiguous,
		IncidentRepositoryCorrelationUnresolved,
		IncidentRepositoryCorrelationRejected,
	}
}

func incidentRepositoryCorrelationCounts(
	decisions []IncidentRepositoryCorrelationDecision,
) map[IncidentRepositoryCorrelationOutcome]int {
	counts := make(map[IncidentRepositoryCorrelationOutcome]int, len(incidentRepositoryCorrelationOutcomes()))
	for _, decision := range decisions {
		counts[decision.Outcome]++
	}
	return counts
}

func incidentRepositoryCorrelationSummary(
	evaluated int,
	counts map[IncidentRepositoryCorrelationOutcome]int,
	factsWritten int,
) string {
	return fmt.Sprintf(
		"incident repository correlation evaluated=%d exact=%d derived=%d ambiguous=%d unresolved=%d rejected=%d facts_written=%d",
		evaluated,
		counts[IncidentRepositoryCorrelationExact],
		counts[IncidentRepositoryCorrelationDerived],
		counts[IncidentRepositoryCorrelationAmbiguous],
		counts[IncidentRepositoryCorrelationUnresolved],
		counts[IncidentRepositoryCorrelationRejected],
		factsWritten,
	)
}

// IncidentRepositoryCorrelationHandler correlates applied PagerDuty incident
// routing to owning repositories through the durable backend-locator join,
// emitting a repository edge only for confident single-owner resolutions. It
// never lets a PagerDuty service name create repository truth: the name
// fingerprint is provenance only.
type IncidentRepositoryCorrelationHandler struct {
	Loader      AppliedPagerDutyServiceRoutingLoader
	Resolver    BackendRepositoryResolver
	Writer      IncidentRepositoryCorrelationWriter
	Provider    string
	Instruments *telemetry.Instruments
}

// Handle executes one incident-repository correlation reducer intent.
func (h IncidentRepositoryCorrelationHandler) Handle(
	ctx context.Context, intent reducercontract.Intent,
) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainIncidentRepositoryCorrelation {
		return reducercontract.Result{}, fmt.Errorf(
			"incident_repository_correlation handler does not accept domain %q",
			intent.Domain,
		)
	}
	if h.Loader == nil {
		return reducercontract.Result{}, fmt.Errorf("incident repository correlation loader is required")
	}
	if h.Writer == nil {
		return reducercontract.Result{}, fmt.Errorf("incident repository correlation writer is required")
	}

	rows, err := h.Loader.LoadAppliedPagerDutyServiceRouting(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load applied pagerduty service routing: %w", err)
	}
	provider := strings.TrimSpace(h.Provider)
	if provider == "" {
		provider = defaultIncidentProvider
	}
	decisions, err := BuildIncidentRepositoryCorrelations(ctx, provider, rows, h.Resolver)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("build incident repository correlations: %w", err)
	}
	counts := incidentRepositoryCorrelationCounts(decisions)
	writeResult, err := h.Writer.WriteIncidentRepositoryCorrelations(ctx, IncidentRepositoryCorrelationWrite{
		IntentID:     intent.IntentID,
		ScopeID:      intent.ScopeID,
		GenerationID: intent.GenerationID,
		SourceSystem: intent.SourceSystem,
		Cause:        intent.Cause,
		Decisions:    decisions,
	})
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("write incident repository correlations: %w", err)
	}
	h.emitCounters(ctx, counts)

	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainIncidentRepositoryCorrelation,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: incidentRepositoryCorrelationSummary(len(decisions), counts, writeResult.FactsWritten),
		CanonicalWrites: writeResult.FactsWritten,
	}, nil
}

const defaultIncidentProvider = "pagerduty"

func (h IncidentRepositoryCorrelationHandler) emitCounters(
	ctx context.Context,
	counts map[IncidentRepositoryCorrelationOutcome]int,
) {
	if h.Instruments == nil || h.Instruments.IncidentRepositoryCorrelations == nil {
		return
	}
	for _, outcome := range incidentRepositoryCorrelationOutcomes() {
		if counts[outcome] == 0 {
			continue
		}
		h.Instruments.IncidentRepositoryCorrelations.Add(ctx, int64(counts[outcome]), metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainIncidentRepositoryCorrelation)),
			telemetry.AttrOutcome(string(outcome)),
		))
	}
}
