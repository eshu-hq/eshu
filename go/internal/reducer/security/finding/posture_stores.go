// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// PostureStore persists current per-resource vulnerability posture rows to Postgres.
type PostureStore interface {
	ReplaceScopeGeneration(ctx context.Context, write cloudposture.PostureGenerationWrite) (cloudposture.WriteResult, error)
}

// SnapshotStore persists immutable daily vulnerability snapshot rows to Postgres.
type SnapshotStore interface {
	InsertSnapshots(ctx context.Context, rows []cloudposture.SnapshotRow) (int64, error)
}

// FindingStore persists current vulnerability/security finding rows to Postgres.
type FindingStore interface {
	ReplaceScopeGeneration(ctx context.Context, write cloudposture.FindingGenerationWrite) (cloudposture.WriteResult, error)
}

// TrustedAdvisorChecksStore persists current Trusted Advisor check rows to Postgres.
type TrustedAdvisorChecksStore interface {
	ReplaceChecksScopeGeneration(ctx context.Context, write cloudposture.TrustedAdvisorCheckGenerationWrite) (cloudposture.WriteResult, error)
}

// TrustedAdvisorResourcesStore persists current Trusted Advisor resource rows to Postgres.
type TrustedAdvisorResourcesStore interface {
	ReplaceResourcesScopeGeneration(ctx context.Context, write cloudposture.TrustedAdvisorResourceGenerationWrite) (cloudposture.WriteResult, error)
}

// AccountMetadataStore persists AWS Organizations account metadata rows to Postgres.
type AccountMetadataStore interface {
	ReplaceScopeGeneration(ctx context.Context, write cloudposture.AccountMetadataGenerationWrite) (cloudposture.WriteResult, error)
}

type generationFence struct {
	fencingToken    int64
	hasFencingToken bool
	observedAt      time.Time
}

func computeGenerationFence(envelopes []facts.Envelope, fallback time.Time) generationFence {
	var maxToken int64
	var maxObserved time.Time
	for _, env := range envelopes {
		if env.FencingToken > maxToken {
			maxToken = env.FencingToken
		}
		if !env.ObservedAt.IsZero() {
			obs := env.ObservedAt.UTC()
			if maxObserved.IsZero() || obs.After(maxObserved) {
				maxObserved = obs
			}
		}
	}
	if maxObserved.IsZero() {
		maxObserved = fallback.UTC()
	}
	return generationFence{
		fencingToken:    maxToken,
		hasFencingToken: maxToken > 0,
		observedAt:      maxObserved,
	}
}

// normalizeScopeServiceSlice returns the service a 4-part scope's slice is
// dedicated to, or "" for an unsliced or multi-service scope.
func normalizeScopeServiceSlice(raw string) string {
	return secfinding.DedicatedServiceSlice(raw)
}

func isFindingServiceSlice(slice string) bool {
	switch slice {
	case "guardduty", "securityhub", "inspector2", "config", "health":
		return true
	default:
		return false
	}
}

func serviceMatchesSlice(sourceService, slice string) bool {
	svc := strings.ToLower(strings.TrimSpace(sourceService))
	if svc == "" || slice == "" {
		return false
	}
	if svc == slice {
		return true
	}
	return slice == "inspector2" && svc == "inspector"
}

type batchServiceCoverage struct {
	// rawSlice is the scope's 4th part as written, for the completion record.
	rawSlice string
	// serviceSlice is the service the scope's slice is dedicated to, "" when the
	// scope is unsliced or its slice labels a multi-service shard.
	serviceSlice            string
	observedFindingServices map[string]struct{}
	// factServices are the observed services with finding or posture facts.
	factServices map[string]struct{}
	// warningServices are the observed finding services an aws_warning names,
	// limited to the scope's dedicated service when it has one.
	warningServices map[string]coverageWarning
	// taWarning is the covering trustedadvisor aws_warning detail, when this
	// scope's slice takes it. It covers Trusted Advisor checks only, never
	// findings, so it stays out of warningServices and
	// observedFindingServices.
	taWarning    coverageWarning
	hasTAWarning bool
	// hasTransientTAWarning records a transient trustedadvisor warning in
	// the generation. It covers nothing, but on a trustedadvisor slice it
	// keeps the prior TA checks and resources instead of retracting them.
	hasTransientTAWarning bool
	// postureCuts are the services whose vulnerability posture read was cut
	// short. They cover no finding service.
	postureCuts map[string]struct{}
	// quarantinedInspector2 records quarantined inspector2 evidence of the
	// scope's account. It covers nothing; it only keeps inspector2 from
	// counting as absent.
	quarantinedInspector2 bool
	// quarantinedInspector2Posture is the posture subset of that evidence; it
	// gates a cut posture read (its row set is not known complete).
	quarantinedInspector2Posture bool
	// hasQuarantined records that at least one fact in the generation was
	// quarantined as input_invalid. When paired with no decoded evidence, the
	// generation is neither empty nor a slice wipe (eshu-hq/eshu#12524).
	hasQuarantined     bool
	hasDecodedEvidence bool
	hasFindings        bool
	hasPostures        bool
	hasTAChecks        bool
	hasTAResources     bool
	hasAccountMeta     bool
	emptyGeneration    bool
	controlPlane       controlPlaneExtraction
}

func (c batchServiceCoverage) warningServiceNames() []string {
	names := slices.Sorted(maps.Keys(c.warningServices))
	if c.hasTAWarning {
		names = append(names, "trustedadvisor")
		slices.Sort(names)
	}
	return names
}

func (c batchServiceCoverage) postureCutNames() []string {
	return slices.Sorted(maps.Keys(c.postureCuts))
}

// setSpanAttributes names, on the pass's span, the services an aws_warning
// covered and the services whose posture read was cut short.
func (c batchServiceCoverage) setSpanAttributes(ctx context.Context) {
	span := trace.SpanFromContext(ctx)
	if services := c.warningServiceNames(); len(services) > 0 {
		span.SetAttributes(attribute.StringSlice("warning_observed_services", services))
	}
	if services := c.postureCutNames(); len(services) > 0 {
		span.SetAttributes(attribute.StringSlice("posture_truncated_services", services))
	}
}

func computeBatchServiceCoverage(
	scopeID string,
	decoded []decodedFinding,
	decodedPostures []decodedPosture,
	decodedTAChecks []decodedTACheck,
	decodedTAResources []decodedTAResource,
	controlPlane controlPlaneExtraction,
	warnings map[string]coverageWarning,
	postureCuts map[string]struct{},
	hasTransientTAWarning bool,
	quarantinedInspector2 bool,
	quarantinedInspector2Posture bool,
	hasQuarantined bool,
) batchServiceCoverage {
	_, _, rawSlice, _ := cloudjoin.ParseAWSScopeID(scopeID)
	serviceSlice := normalizeScopeServiceSlice(rawSlice)
	factServices := make(map[string]struct{})
	for _, svc := range collectSourceServices(decoded) {
		factServices[svc] = struct{}{}
	}
	for _, item := range decodedPostures {
		if svc := strings.ToLower(strings.TrimSpace(item.payload.SourceService)); svc != "" {
			factServices[svc] = struct{}{}
		}
	}
	// A warning is coverage evidence like a control-plane resource. On a
	// dedicated-service slice only that service counts. A covering
	// trustedadvisor warning covers Trusted Advisor checks only, so it is
	// kept apart from the finding services. A transient one never reaches
	// this map; decodeCoverageWarnings kept it out of coverage.
	warningServices := make(map[string]coverageWarning)
	var taWarning coverageWarning
	hasTAWarning := false
	for svc, warning := range warnings {
		if !secfinding.WarningCoversSlice(svc, serviceSlice) {
			continue
		}
		if svc == "trustedadvisor" {
			taWarning, hasTAWarning = warning, true
			continue
		}
		warningServices[svc] = warning
	}
	observed := maps.Clone(factServices)
	for _, svc := range controlPlane.findingServices() {
		observed[svc] = struct{}{}
	}
	for svc := range warningServices {
		observed[svc] = struct{}{}
	}
	hasFindings := len(decoded) > 0
	hasPostures := len(decodedPostures) > 0
	hasTAChecks := len(decodedTAChecks) > 0
	hasTAResources := len(decodedTAResources) > 0
	hasAccountMeta := len(controlPlane.accountMetadata) > 0
	// A covering finding-service warning is evidence: a generation whose
	// only finding evidence is one is not empty, so its other listed
	// finding services retract as absent. A covering TA warning likewise
	// keeps the generation from counting as empty; a transient TA warning
	// does not. A generation with quarantined facts and no decoded evidence is
	// never empty and retracts nothing (eshu-hq/eshu#12524).
	hasDecodedEvidence := hasFindings || hasPostures || hasTAChecks || hasTAResources ||
		hasAccountMeta || controlPlane.hasAnyControlPlane() || len(warningServices) > 0 || hasTAWarning
	emptyGen := !hasDecodedEvidence && !hasQuarantined
	return batchServiceCoverage{
		rawSlice:                     rawSlice,
		serviceSlice:                 serviceSlice,
		observedFindingServices:      observed,
		factServices:                 factServices,
		warningServices:              warningServices,
		taWarning:                    taWarning,
		hasTAWarning:                 hasTAWarning,
		hasTransientTAWarning:        hasTransientTAWarning,
		postureCuts:                  postureCuts,
		quarantinedInspector2:        quarantinedInspector2,
		quarantinedInspector2Posture: quarantinedInspector2Posture,
		hasQuarantined:               hasQuarantined,
		hasDecodedEvidence:           hasDecodedEvidence,
		hasFindings:                  hasFindings,
		hasPostures:                  hasPostures,
		hasTAChecks:                  hasTAChecks,
		hasTAResources:               hasTAResources,
		hasAccountMeta:               hasAccountMeta,
		emptyGeneration:              emptyGen,
		controlPlane:                 controlPlane,
	}
}

func (c batchServiceCoverage) quarantinedWithoutDecodedEvidence() bool {
	return c.hasQuarantined && !c.hasDecodedEvidence
}

// shouldPersistPostures reports whether the pass replaces the scope's posture
// set. A cut posture read replaces it too (its rows plus the host's carried
// rows are the set), as does a pass that retracts inspector2 as absent. A
// quarantined-only generation leaves postures untouched, and so does a cut
// beside quarantined Inspector2 posture/control-plane evidence when no decoded
// Inspector2 posture, control-plane resource, or non-truncation warning sits
// beside it (eshu-hq/eshu#12524).
func (c batchServiceCoverage) shouldPersistPostures() bool {
	_, warned := c.warningServices["inspector2"]
	_, cut := c.postureCuts["inspector2"]
	if c.hasPostures || c.controlPlane.hasService("inspector2") || warned {
		return true
	}
	if cut {
		return !c.quarantinedInspector2Posture
	}
	if c.quarantinedWithoutDecodedEvidence() {
		return false
	}
	return c.serviceSlice == "inspector2" || c.inspector2Absent()
}

// inspector2Absent reports whether a multi-service pass retracts findings while
// the generation names nothing for inspector2, so the scope keeps no postures
// (eshu-hq/eshu#12531). Postures can exist without any inspector2 finding, so
// this does not depend on the finding sources the graph lists. A generation
// that names inspector2 through findings only is not absent, and neither is one
// whose inspector2 evidence was quarantined.
func (c batchServiceCoverage) inspector2Absent() bool {
	if c.serviceSlice != "" || c.quarantinedInspector2 || !c.shouldRetractFindings() {
		return false
	}
	_, observed := c.observedFindingServices["inspector2"]
	_, legacy := c.observedFindingServices["inspector"]
	return !observed && !legacy
}

func (c batchServiceCoverage) shouldRetractFindings() bool {
	if c.quarantinedWithoutDecodedEvidence() {
		return false
	}
	return len(c.observedFindingServices) > 0 || isFindingServiceSlice(c.serviceSlice) ||
		(c.serviceSlice == "" && c.emptyGeneration)
}

func (c batchServiceCoverage) shouldPersistFindings() bool {
	return c.shouldRetractFindings()
}

// shouldPersistTAChecks reports whether the pass replaces the scope's Trusted
// Advisor checks. TA facts (checks or resources), a trustedadvisor
// control-plane fact, and a covering trustedadvisor warning each count: the
// loader ran in this generation, so the checks it committed are its whole
// answer and prior checks absent from the generation retract
// (eshu-hq/eshu#12523). A trustedadvisor slice replaces its checks too,
// except when the generation's only TA signal is a transient TA warning or it
// has quarantined facts with no decoded evidence (eshu-hq/eshu#12524). A truly empty trustedadvisor slice
// still retracts.
func (c batchServiceCoverage) shouldPersistTAChecks() bool {
	if c.hasTAChecks || c.hasTAResources || c.hasTAWarning || c.controlPlane.hasService("trustedadvisor") {
		return true
	}
	if c.serviceSlice == "trustedadvisor" {
		return !c.hasTransientTAWarning && !c.quarantinedWithoutDecodedEvidence()
	}
	return false
}

func (c batchServiceCoverage) shouldPersistTAResources() bool {
	return c.hasTAResources || c.shouldPersistTAChecks()
}

func (c batchServiceCoverage) shouldPersistAccountMetadata() bool {
	if c.hasAccountMeta || c.controlPlane.hasService("organizations") {
		return true
	}
	if c.serviceSlice == "organizations" {
		return !c.quarantinedWithoutDecodedEvidence()
	}
	return false
}

func logCloudPostureWriteResult(
	ctx context.Context,
	storeName string,
	scopeID string,
	generationID string,
	res cloudposture.WriteResult,
	extra ...slog.Attr,
) {
	attrs := []any{
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		log.Domain(string(reducercontract.DomainCloudSecurityFindingMaterialization)),
		slog.String("store", storeName),
		slog.Int64("upserted", res.Upserted),
		slog.Int64("pruned", res.Pruned),
		slog.Int64("stale_skipped", res.StaleSkipped),
		slog.Bool("superseded", res.Superseded),
		slog.String("prune_status", res.PruneStatus),
		slog.String("prune_fence_source", res.PruneFenceSource),
	}
	for _, attr := range extra {
		attrs = append(attrs, attr)
	}
	if res.Superseded || res.StaleSkipped > 0 {
		slog.WarnContext(ctx, "cloudposture store write encountered stale or superseded generation", attrs...)
		return
	}
	slog.InfoContext(ctx, "cloudposture store write completed", attrs...)
}

// pruneSourcesAttr names the source services a finding store write was limited
// to: "all" for nil, a whole-scope prune, and the list otherwise.
func pruneSourcesAttr(sources []string) slog.Attr {
	const key = "prune_source_services"
	if sources == nil {
		return slog.String(key, "all")
	}
	return slog.Any(key, sources)
}

// persistPostgresStores replaces the scope's read-model rows. skipRetract marks
// a pass that skipped graph retraction; its finding, posture, and Trusted
// Advisor writes are not complete, so Postgres prunes no row the graph kept.
func (h Handler) persistPostgresStores(
	ctx context.Context,
	intent reducercontract.Intent,
	skipRetract bool,
	fence generationFence,
	coverage batchServiceCoverage,
	pgPostureRows []cloudposture.PostureRow,
	allSnapshots []cloudposture.SnapshotRow,
	pgFindingRows []cloudposture.FindingRow,
	pgTAChecks []cloudposture.TrustedAdvisorCheckRow,
	pgTAResources []cloudposture.TrustedAdvisorResourceRow,
	controlPlane controlPlaneExtraction,
) error {
	if h.PostureStore != nil && coverage.shouldPersistPostures() {
		res, err := h.PostureStore.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
			ScopeID:         intent.ScopeID,
			GenerationID:    intent.GenerationID,
			Complete:        !skipRetract,
			FencingToken:    fence.fencingToken,
			HasFencingToken: fence.hasFencingToken,
			Rows:            pgPostureRows,
		})
		if err != nil {
			return fmt.Errorf("persist cloud vulnerability postures: %w", err)
		}
		logCloudPostureWriteResult(ctx, "posture", intent.ScopeID, intent.GenerationID, res)
		if !res.Superseded {
			if err := h.projectPostureExposure(ctx, intent.ScopeID, intent.GenerationID, pgPostureRows); err != nil {
				return err
			}
		}
	}
	if h.SnapshotStore != nil && len(allSnapshots) > 0 {
		inserted, err := h.SnapshotStore.InsertSnapshots(ctx, allSnapshots)
		if err != nil {
			return fmt.Errorf("persist cloud vulnerability snapshots: %w", err)
		}
		slog.InfoContext(
			ctx, "cloudposture snapshots inserted",
			log.ScopeID(intent.ScopeID),
			log.GenerationID(intent.GenerationID),
			log.Domain(string(reducercontract.DomainCloudSecurityFindingMaterialization)),
			slog.Int("submitted", len(allSnapshots)),
			slog.Int64("inserted", inserted),
		)
	}
	if h.FindingStore != nil && coverage.shouldPersistFindings() {
		pruneSources := coverage.findingPruneSources()
		res, err := h.FindingStore.ReplaceScopeGeneration(ctx, cloudposture.FindingGenerationWrite{
			ScopeID:             intent.ScopeID,
			GenerationID:        intent.GenerationID,
			Complete:            !skipRetract,
			FencingToken:        fence.fencingToken,
			HasFencingToken:     fence.hasFencingToken,
			PruneSourceServices: pruneSources,
			Rows:                pgFindingRows,
		})
		if err != nil {
			return fmt.Errorf("persist cloud vulnerability findings: %w", err)
		}
		logCloudPostureWriteResult(ctx, "finding", intent.ScopeID, intent.GenerationID, res, pruneSourcesAttr(pruneSources))
	}
	if h.TrustedAdvisorChecksStore != nil && coverage.shouldPersistTAChecks() {
		res, err := h.TrustedAdvisorChecksStore.ReplaceChecksScopeGeneration(ctx, cloudposture.TrustedAdvisorCheckGenerationWrite{
			ScopeID:         intent.ScopeID,
			GenerationID:    intent.GenerationID,
			Complete:        !skipRetract,
			FencingToken:    fence.fencingToken,
			HasFencingToken: fence.hasFencingToken,
			Rows:            pgTAChecks,
		})
		if err != nil {
			return fmt.Errorf("persist trusted advisor checks: %w", err)
		}
		logCloudPostureWriteResult(ctx, "trusted_advisor_checks", intent.ScopeID, intent.GenerationID, res)
	}
	if h.TrustedAdvisorResourcesStore != nil && coverage.shouldPersistTAResources() {
		res, err := h.TrustedAdvisorResourcesStore.ReplaceResourcesScopeGeneration(ctx, cloudposture.TrustedAdvisorResourceGenerationWrite{
			ScopeID:         intent.ScopeID,
			GenerationID:    intent.GenerationID,
			Complete:        !skipRetract,
			FencingToken:    fence.fencingToken,
			HasFencingToken: fence.hasFencingToken,
			Rows:            pgTAResources,
		})
		if err != nil {
			return fmt.Errorf("persist trusted advisor resources: %w", err)
		}
		logCloudPostureWriteResult(ctx, "trusted_advisor_resources", intent.ScopeID, intent.GenerationID, res)
	}
	if h.AccountMetadataStore != nil && coverage.shouldPersistAccountMetadata() {
		res, err := h.AccountMetadataStore.ReplaceScopeGeneration(ctx, cloudposture.AccountMetadataGenerationWrite{
			ScopeID:         intent.ScopeID,
			GenerationID:    intent.GenerationID,
			Complete:        true,
			FencingToken:    fence.fencingToken,
			HasFencingToken: fence.hasFencingToken,
			Rows:            controlPlane.accountMetadata,
		})
		if err != nil {
			return fmt.Errorf("persist cloud account metadata: %w", err)
		}
		logCloudPostureWriteResult(ctx, "account_metadata", intent.ScopeID, intent.GenerationID, res)
	}
	return nil
}
