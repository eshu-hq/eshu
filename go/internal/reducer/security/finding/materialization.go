// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/truth"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// GraphWriter projects :CloudSecurityFinding nodes and :AFFECTS edges and
// retracts prior-generation findings per (scope_id, source_service).
type GraphWriter interface {
	WriteCloudSecurityFindings(ctx context.Context, rows []secfinding.Row, scopeID, generationID string) error
	RetractSourceRecords(ctx context.Context, scopeIDs, accountIDs []string, sourceService, generationID string, activeUIDs []string) error
}

// ScopeSourceServiceLister is an optional GraphWriter capability that discovers
// previously materialized source services for a scope so sources that emit zero
// envelopes in a newer generation still undergo lifecycle retraction.
type ScopeSourceServiceLister interface {
	ListScopeSourceServices(ctx context.Context, scopeIDs, accountIDs []string) ([]string, error)
}

// PostureGraphWriter is an optional GraphWriter capability that projects and
// retracts :ResourceVulnerabilityPosture nodes and verified :AFFECTS edges.
type PostureGraphWriter interface {
	WriteVulnerabilityPostures(ctx context.Context, rows []secfinding.PostureRow, scopeID, generationID string) error
	RetractVulnerabilityPostures(ctx context.Context, scopeIDs []string, generationID string, activeUIDs []string) error
}

// TrustedAdvisorGraphWriter is an optional GraphWriter capability that projects
// and retracts :TrustedAdvisorCheck nodes and verified :AFFECTS edges.
type TrustedAdvisorGraphWriter interface {
	WriteTrustedAdvisorChecks(ctx context.Context, rows []secfinding.TrustedAdvisorCheckRow, scopeID, generationID string) error
	RetractTrustedAdvisorChecks(ctx context.Context, scopeIDs []string, generationID string, activeUIDs []string) error
}

// DetectorArchivedSummaryWriter is an optional GraphWriter capability that
// preserves GuardDuty detector-level archived finding counts on existing
// :CloudResource nodes without losing them on zero-finding retractions.
type DetectorArchivedSummaryWriter interface {
	WriteGuardDutyDetectorArchivedSummaries(ctx context.Context, rows []secfinding.DetectorArchivedSummary) error
}

// MaterializationDomainDefinition returns the additive domain contract for
// DomainCloudSecurityFindingMaterialization.
func MaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainCloudSecurityFindingMaterialization,
		Summary: "materialize cloud_security_finding, cloud_resource_vulnerability_posture, cloud_trusted_advisor_check/resource, and control-plane metadata into canonical graph nodes, verified AFFECTS edges, and cloudposture Postgres read models",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "cloud_security_finding_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

// Handler reduces DomainCloudSecurityFindingMaterialization intents into Neo4j
// and optional cloudposture Postgres read-model stores.
type Handler struct {
	FactLoader                   factload.FactLoader
	ResourceLookup               ResourceLookup
	GraphWriter                  GraphWriter
	PriorGenerationCheck         reducercontract.PriorGenerationCheck
	PostureStore                 PostureStore
	SnapshotStore                SnapshotStore
	FindingStore                 FindingStore
	TrustedAdvisorChecksStore    TrustedAdvisorChecksStore
	TrustedAdvisorResourcesStore TrustedAdvisorResourcesStore
	AccountMetadataStore         AccountMetadataStore
	// PostureExposureProjector, when set, reconciles canonical graph exposure
	// into the posture rows just written (#12549).
	PostureExposureProjector PostureExposureProjector
	Clock                    clock.Clock
	Tracer                   trace.Tracer
	Instruments              *telemetry.Instruments
}

func (h Handler) nowTime() time.Time {
	if h.Clock != nil {
		return h.Clock.Now().UTC()
	}
	return clock.System().Now().UTC()
}

var materializationFactKinds = []string{
	cloud.SecurityFindingFactKind,
	cloud.ResourceVulnerabilityPostureFactKind,
	cloud.TrustedAdvisorCheckFactKind,
	cloud.TrustedAdvisorResourceFactKind,
	cloud.AWSResourceFactKind,
	cloud.AWSWarningFactKind,
	cloud.AWSServiceAttemptFactKind,
}

// Handle processes one DomainCloudSecurityFindingMaterialization intent.
func (h Handler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainCloudSecurityFindingMaterialization {
		return reducercontract.Result{}, fmt.Errorf("cloud security finding handler does not accept domain %q", intent.Domain)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("cloud security finding fact loader is required")
	}
	if h.GraphWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("cloud security finding graph writer is required")
	}

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx,
			telemetry.SpanReducerCloudSecurityFindingMaterialization,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}

	envelopes, err := factload.LoadFactsForKinds(
		ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, materializationFactKinds,
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load cloud security finding facts: %w", err)
	}

	decoded, quarantined, err := decodeFindingEnvelopes(intent.ScopeID, envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}
	decodedPostures, postureQuarantined, err := decodePostureEnvelopes(intent.ScopeID, envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}
	quarantined = append(quarantined, postureQuarantined...)
	decodedTAChecks, decodedTAResources, taQuarantined, err := decodeTrustedAdvisorEnvelopes(intent.ScopeID, envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}
	quarantined = append(quarantined, taQuarantined...)
	warnings, postureCuts, skippedBySlice, transientTA, warningQuarantined, err := decodeCoverageWarnings(intent.ScopeID, envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}
	quarantined = append(quarantined, warningQuarantined...)
	now := h.nowTime()
	fence := computeGenerationFence(envelopes, now)
	controlPlane, controlPlaneQuarantined, err := extractControlPlaneMetadata(intent.ScopeID, intent.GenerationID, envelopes, fence)
	if err != nil {
		return reducercontract.Result{}, err
	}
	quarantined = append(quarantined, controlPlaneQuarantined...)
	attempts, attemptQuarantined, err := decodeServiceAttempts(intent.ScopeID, envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}
	quarantined = append(quarantined, attemptQuarantined...)
	recordSliceSkippedWarnings(ctx, h.Instruments, skippedBySlice)
	recordTransientTAWarnings(ctx, h.Instruments, intent.ScopeID, intent.GenerationID, transientTA)

	inputInvalidCount := factdecode.RecordQuarantinedFacts(
		ctx, h.Instruments, reducercontract.DomainCloudSecurityFindingMaterialization,
		intent.ScopeID, intent.GenerationID, quarantined,
	)

	coverage := computeBatchServiceCoverage(intent.ScopeID, decoded, decodedPostures, decodedTAChecks, decodedTAResources, controlPlane, warnings, postureCuts, len(transientTA) > 0,
		quarantinedInspector2Evidence(intent.ScopeID, envelopes, quarantined),
		quarantinedInspector2PostureEvidence(intent.ScopeID, envelopes, quarantined), len(quarantined) > 0, attempts)
	coverage.setSpanAttributes(ctx)

	resolvedByAccount, imgIdx, existingSHByAcct, err := h.resolveGraphLookups(ctx, decoded, decodedPostures, decodedTAChecks, decodedTAResources)
	if err != nil {
		return reducercontract.Result{}, err
	}

	rows, activeUIDsBySource, findingEdges, findingUnresolved, err := materializeBatchRows(
		intent.ScopeID, intent.GenerationID, decoded, resolvedByAccount, imgIdx,
	)
	if err != nil {
		return reducercontract.Result{}, err
	}

	postureRows, pgPostureRows, postureSnapshots, postureEdges, postureUnresolved := materializePostureRows(
		intent.ScopeID, intent.GenerationID, decodedPostures, resolvedByAccount, imgIdx, fence,
	)

	shIndex := buildSecurityHubDedupIndex(rows, existingSHByAcct)
	taCheckRows, pgTAChecks, pgTAResources, taEdges, taUnresolved := materializeTrustedAdvisorRows(
		intent.ScopeID, intent.GenerationID, decodedTAChecks, decodedTAResources, resolvedByAccount, shIndex, fence,
	)

	pgFindingRows, findingSnapshots := buildFindingStoreRows(intent.ScopeID, intent.GenerationID, decoded, fence)

	if err := h.writeGraphRecords(ctx, intent, rows, postureRows, taCheckRows, controlPlane.detectorArchived); err != nil {
		return reducercontract.Result{}, err
	}

	skipRetract, err := h.shouldSkipRetract(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}
	retractedServices, err := h.retractStaleGraphRecords(ctx, intent, skipRetract, coverage, activeUIDsBySource, postureRows, taCheckRows)
	if err != nil {
		return reducercontract.Result{}, err
	}

	allSnapshots := append(postureSnapshots, findingSnapshots...)
	if err := h.persistPostgresStores(ctx, intent, skipRetract, fence, coverage, pgPostureRows, allSnapshots, pgFindingRows, pgTAChecks, pgTAResources, controlPlane); err != nil {
		return reducercontract.Result{}, err
	}

	totalNodes := len(rows) + len(postureRows) + len(taCheckRows)
	totalEdges := findingEdges + postureEdges + taEdges
	totalUnresolved := findingUnresolved + postureUnresolved + taUnresolved

	slog.InfoContext(
		ctx, "cloud security finding materialization completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(reducercontract.DomainCloudSecurityFindingMaterialization)),
		slog.Int("finding_nodes", len(rows)),
		slog.Int("posture_nodes", len(postureRows)),
		slog.Int("trusted_advisor_nodes", len(taCheckRows)),
		slog.Int("detector_archived_updates", len(controlPlane.detectorArchived)),
		slog.Int("account_metadata_rows", len(controlPlane.accountMetadata)),
		slog.Int("affects_edges", totalEdges),
		slog.Int("unresolved_anchors", totalUnresolved),
		slog.Int("input_invalid_count", inputInvalidCount),
		slog.String("service_slice", coverage.rawSlice),
		slog.Any("retracted_source_services", retractedServices),
		slog.Duration("duration", time.Since(totalStart)),
	)

	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainCloudSecurityFindingMaterialization,
		Status:          reducercontract.ResultStatusSucceeded,
		CanonicalWrites: totalNodes + totalEdges + len(controlPlane.detectorArchived),
		EvidenceSummary: fmt.Sprintf(
			"materialized %d cloud security findings, %d posture nodes, %d trusted advisor checks, and %d AFFECTS edges (%d unresolved anchors)",
			len(rows), len(postureRows), len(taCheckRows), totalEdges, totalUnresolved,
		),
		SubSignals: factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

// writeGraphRecords upserts this generation's findings, postures, Trusted
// Advisor checks, and detector archived counts before anything is retracted.
func (h Handler) writeGraphRecords(
	ctx context.Context,
	intent reducercontract.Intent,
	rows []secfinding.Row,
	postureRows []secfinding.PostureRow,
	taCheckRows []secfinding.TrustedAdvisorCheckRow,
	detectorArchived []secfinding.DetectorArchivedSummary,
) error {
	if err := h.GraphWriter.WriteCloudSecurityFindings(ctx, rows, intent.ScopeID, intent.GenerationID); err != nil {
		return fmt.Errorf("write cloud security findings: %w", err)
	}
	if postureWriter, ok := h.GraphWriter.(PostureGraphWriter); ok && len(postureRows) > 0 {
		if err := postureWriter.WriteVulnerabilityPostures(ctx, postureRows, intent.ScopeID, intent.GenerationID); err != nil {
			return fmt.Errorf("write vulnerability postures: %w", err)
		}
	}
	if taWriter, ok := h.GraphWriter.(TrustedAdvisorGraphWriter); ok && len(taCheckRows) > 0 {
		if err := taWriter.WriteTrustedAdvisorChecks(ctx, taCheckRows, intent.ScopeID, intent.GenerationID); err != nil {
			return fmt.Errorf("write trusted advisor checks: %w", err)
		}
	}
	if detWriter, ok := h.GraphWriter.(DetectorArchivedSummaryWriter); ok && len(detectorArchived) > 0 {
		if err := detWriter.WriteGuardDutyDetectorArchivedSummaries(ctx, detectorArchived); err != nil {
			return fmt.Errorf("write guardduty detector archived summaries: %w", err)
		}
	}
	return nil
}

func (h Handler) resolveGraphLookups(
	ctx context.Context,
	decoded []decodedFinding,
	decodedPostures []decodedPosture,
	decodedTAChecks []decodedTACheck,
	decodedTAResources []decodedTAResource,
) (map[string][]ResolvedResource, containerImageIndex, map[string][]ResolvedSecurityHubFinding, error) {
	resolvedByAccount := make(map[string][]ResolvedResource)
	if h.ResourceLookup != nil {
		queries := buildAllResourceQueriesByAccount(decoded, decodedPostures, decodedTAResources)
		accts := make([]string, 0, len(queries))
		for acct := range queries {
			accts = append(accts, acct)
		}
		sort.Strings(accts)
		for _, acct := range accts {
			found, err := h.ResourceLookup.ResolveResources(ctx, queries[acct])
			if err != nil {
				return nil, containerImageIndex{}, nil, fmt.Errorf("resolve cloud resources for account %q: %w", acct, err)
			}
			resolvedByAccount[acct] = found
		}
	}

	var imgIdx containerImageIndex
	if imgLookup, ok := h.ResourceLookup.(ContainerImageLookup); ok {
		digestSet := make(map[string]struct{})
		collectFindingImageDigests(decoded, digestSet)
		collectPostureImageDigests(decodedPostures, digestSet)
		if len(digestSet) > 0 {
			found, err := imgLookup.ResolveContainerImagesByDigest(ctx, sortedStringKeys(digestSet))
			if err != nil {
				return nil, containerImageIndex{}, nil, fmt.Errorf("resolve container images by digest: %w", err)
			}
			imgIdx = newContainerImageIndex(found, true)
		} else {
			imgIdx = newContainerImageIndex(nil, true)
		}
	}

	existingSHByAcct := make(map[string][]ResolvedSecurityHubFinding)
	if shLookup, ok := h.ResourceLookup.(SecurityHubFindingLookup); ok && (len(decodedTAChecks) > 0 || len(decodedTAResources) > 0) {
		keysByAcct := collectTrustedAdvisorDedupKeysByAccount(decodedTAChecks, decodedTAResources)
		accts := make([]string, 0, len(keysByAcct))
		for acct := range keysByAcct {
			accts = append(accts, acct)
		}
		sort.Strings(accts)
		for _, acct := range accts {
			found, err := shLookup.ResolveSecurityHubFindingsByDedupKeys(ctx, acct, keysByAcct[acct])
			if err != nil {
				return nil, containerImageIndex{}, nil, fmt.Errorf("resolve security hub findings for account %q: %w", acct, err)
			}
			existingSHByAcct[acct] = found
		}
	}
	return resolvedByAccount, imgIdx, existingSHByAcct, nil
}

func (h Handler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	sameGenRefresh := intent.AttemptCount > 1 || strings.TrimSpace(intent.RequeueReason) != ""
	if sameGenRefresh || h.PriorGenerationCheck == nil {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for cloud security findings: %w", err)
	}
	return !hasPrior, nil
}

// retractStaleGraphRecords retracts what this generation no longer holds and
// returns the source services whose findings it retracted.
func (h Handler) retractStaleGraphRecords(
	ctx context.Context,
	intent reducercontract.Intent,
	skipRetract bool,
	coverage batchServiceCoverage,
	activeUIDsBySource map[string][]string,
	postureRows []secfinding.PostureRow,
	taCheckRows []secfinding.TrustedAdvisorCheckRow,
) ([]string, error) {
	var retracted []string
	if skipRetract {
		return retracted, nil
	}
	var accountIDs []string
	if acct, _, _, ok := cloudjoin.ParseAWSScopeID(intent.ScopeID); ok && acct != "" {
		accountIDs = []string{acct}
	}
	if coverage.shouldRetractFindings() {
		servicesToRetract, err := collectServicesToRetract(ctx, h.GraphWriter, intent.ScopeID, accountIDs, coverage)
		if err != nil {
			return nil, fmt.Errorf("list prior cloud security finding sources: %w", err)
		}
		for _, sourceService := range servicesToRetract {
			if err := h.GraphWriter.RetractSourceRecords(
				ctx,
				[]string{intent.ScopeID},
				accountIDs,
				sourceService,
				intent.GenerationID,
				activeUIDsBySource[sourceService],
			); err != nil {
				return nil, fmt.Errorf("retract prior cloud security findings (%s): %w", sourceService, err)
			}
			retracted = append(retracted, sourceService)
			logRetractedSourceService(ctx, intent, coverage, sourceService, len(activeUIDsBySource[sourceService]))
		}
	}
	if postureWriter, ok := h.GraphWriter.(PostureGraphWriter); ok && coverage.shouldPersistPostures() {
		activePostureUIDs := make([]string, 0, len(postureRows))
		for _, r := range postureRows {
			activePostureUIDs = append(activePostureUIDs, r.UID)
		}
		if err := postureWriter.RetractVulnerabilityPostures(ctx, []string{intent.ScopeID}, intent.GenerationID, activePostureUIDs); err != nil {
			return nil, fmt.Errorf("retract prior vulnerability postures: %w", err)
		}
		logRetractedPostures(ctx, intent, coverage, len(activePostureUIDs))
	}
	if taWriter, ok := h.GraphWriter.(TrustedAdvisorGraphWriter); ok && coverage.shouldPersistTAChecks() {
		activeTAUIDs := make([]string, 0, len(taCheckRows))
		for _, r := range taCheckRows {
			activeTAUIDs = append(activeTAUIDs, r.UID)
		}
		if err := taWriter.RetractTrustedAdvisorChecks(ctx, []string{intent.ScopeID}, intent.GenerationID, activeTAUIDs); err != nil {
			return nil, fmt.Errorf("retract prior trusted advisor checks: %w", err)
		}
		if coverage.hasTAWarning {
			slog.InfoContext(
				ctx, "trusted advisor checks retracted",
				log.ScopeID(intent.ScopeID),
				log.GenerationID(intent.GenerationID),
				log.Domain(string(reducercontract.DomainCloudSecurityFindingMaterialization)),
				slog.String("coverage_reason", coverage.taCoverageReason()),
				slog.String("warning_kind", coverage.taWarning.warningKind),
				slog.String("error_class", coverage.taWarning.errorClass),
				slog.Int("active_checks", len(activeTAUIDs)),
			)
		}
	}
	return retracted, nil
}

func collectServicesToRetract(
	ctx context.Context,
	writer GraphWriter,
	scopeID string,
	accountIDs []string,
	coverage batchServiceCoverage,
) ([]string, error) {
	seen := make(map[string]struct{}, len(coverage.observedFindingServices)+1)
	for svc := range coverage.observedFindingServices {
		seen[svc] = struct{}{}
	}
	if isFindingServiceSlice(coverage.serviceSlice) {
		seen[coverage.serviceSlice] = struct{}{}
		// The finding store prunes the legacy token on this slice too, so a
		// writer that cannot list it must still retract it.
		if serviceMatchesSlice("inspector", coverage.serviceSlice) {
			seen["inspector"] = struct{}{}
		}
		if lister, ok := writer.(ScopeSourceServiceLister); ok {
			existing, err := lister.ListScopeSourceServices(ctx, []string{scopeID}, accountIDs)
			if err != nil {
				return nil, err
			}
			for _, svc := range existing {
				svcNorm := strings.ToLower(strings.TrimSpace(svc))
				if serviceMatchesSlice(svcNorm, coverage.serviceSlice) {
					seen[svcNorm] = struct{}{}
				}
			}
		}
		return sortedStringKeys(seen), nil
	}
	if coverage.serviceSlice == "" {
		if lister, ok := writer.(ScopeSourceServiceLister); ok {
			existing, err := lister.ListScopeSourceServices(ctx, []string{scopeID}, accountIDs)
			if err != nil {
				return nil, err
			}
			for _, svc := range existing {
				svcNorm := strings.ToLower(strings.TrimSpace(svc))
				if svcNorm != "" {
					seen[svcNorm] = struct{}{}
				}
			}
		}
	}
	return sortedStringKeys(seen), nil
}
