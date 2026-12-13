// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/tags"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	// EvidenceSourceCrossStack identifies cross-stack module, data-source, and
	// remote-state edges materialized by Phase 2 (strictly separate from
	// Phase 1 APPLIED_AS `reducer/tfstate-cloud`).
	EvidenceSourceCrossStack = "reducer/tfstate-cross-stack"
	// EvidenceSourceTagCorrelation identifies normalized tag candidate edges
	// (`TAG_CORRELATED_WITH`) materialized by Phase 2.
	EvidenceSourceTagCorrelation = "reducer/tag-correlation"
)

// CrossStackQuery carries the live cloud candidates and Phase 1 touched state
// scope IDs to Postgres for bounded Phase 2 cross-stack and tag loading.
type CrossStackQuery struct {
	CloudARNs              []string
	CloudResourceIDs       []string
	PhysicalAnchorHashes   []string
	TagSearchEnabled       bool
	CandidateResourceTypes []string
	TouchedStateScopeIDs   []string
}

// DataCloudStateMatch describes one active mode='data' (non-remote_state)
// terraform_state_resource matching a physical ARN, ID, or anchor.
type DataCloudStateMatch struct {
	StateScopeID     string
	Lineage          string
	Address          string
	ModuleAddress    string
	DataSourceType   string
	StateResourceUID string
	ARN              string
	ResourceID       string
	Name             string
	AnchorHashes     []string
}

// ManagedAnchorStateMatch describes one active mode='managed' module-prefixed
// terraform_state_resource matching a physical ARN, ID, or anchor.
type ManagedAnchorStateMatch struct {
	StateScopeID     string
	Lineage          string
	Address          string
	ModuleAddress    string
	ResourceType     string
	StateResourceUID string
	ARN              string
	ResourceID       string
	Name             string
	AnchorHashes     []string
}

// ExternalModuleCallMeta captures preserved external module call metadata
// (`external_registry`, `external_git`, `external_archive`, `cross_repo_local`).
type ExternalModuleCallMeta struct {
	ModuleAddress  string
	ModuleSource   string
	Classification string
	OwningRepoID   string
	ModuleUID      string
	StateModuleUID string
	ResolutionMode string
	Ambiguous      bool
}

// RemoteStateReadEvidence captures one active data.terraform_remote_state.*
// resource and its resolved target TerraformBackend (when unambiguous).
type RemoteStateReadEvidence struct {
	StateScopeID     string
	Lineage          string
	Address          string
	ModuleAddress    string
	StateResourceUID string
	BackendKind      string
	LocatorHash      string
	OutputNames      []string
	TargetBackendUID string
	Ambiguous        bool
	// ResolutionMode names how TargetBackendUID was chosen: "" for an exact
	// locator-hash match (rows report "locator_hash_exact"), or
	// "unique_key_fallback" when the HCL read's bucket was unresolved and
	// exactly one other repository owns the (backend_kind, key) pair
	// (issue #12701).
	ResolutionMode string
}

// TagStateCandidateEvidence carries merged unredacted state tags/metadata for
// one active mode='managed' terraform_state_resource.
type TagStateCandidateEvidence struct {
	StateResourceUID string
	StateScopeID     string
	Lineage          string
	Address          string
	ModuleAddress    string
	ResourceType     string
	RawTags          map[string]any
}

// CrossStackEvidence holds all Postgres-resolved Phase 2 evidence for one AWS scope pass.
type CrossStackEvidence struct {
	DataCloudMatches            []DataCloudStateMatch
	ManagedAnchorMatches        []ManagedAnchorStateMatch
	ExternalModulesByStateScope map[string]map[string]ExternalModuleCallMeta
	RemoteStateReads            []RemoteStateReadEvidence
	TagStateCandidates          []TagStateCandidateEvidence
	// Truncated is true whenever any paginated lookup inside
	// LoadCrossStackEvidence exceeded its MaxRows safety ceiling.
	Truncated bool
}

// CrossStackLookup reads Phase 2 cross-stack and tag evidence from Postgres.
type CrossStackLookup interface {
	LoadCrossStackEvidence(ctx context.Context, query CrossStackQuery) (CrossStackEvidence, error)
}

// CrossStackEdgeWriter materializes and retracts the four Phase 2 edge families
// without touching Phase 1 APPLIED_AS provenance.
type CrossStackEdgeWriter interface {
	WriteAppliedFromModuleEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractAppliedFromModuleEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
	WriteReadsRemoteStateEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractReadsRemoteStateEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
	WriteReadsCloudResourceEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractReadsCloudResourceEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
	WriteTagCorrelatedWithEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractTagCorrelatedWithEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
}

func collectPhysicalAnchorHashes(arn, resourceID, name string, rawAnchors []string) []string {
	values := make([]string, 0, 3+len(rawAnchors))
	for _, v := range append([]string{arn, resourceID, name}, rawAnchors...) {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			values = append(values, trimmed)
		}
	}
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values)*3)
	for _, val := range values {
		kinds := []string{"id", "name"}
		if strings.HasPrefix(val, "arn:") {
			kinds = append(kinds, "arn")
		}
		for _, kind := range kinds {
			h := facts.StableID("TerraformStateCorrelationAnchor", map[string]any{
				"anchor_kind": kind,
				"value":       val,
			})
			seen[h] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for h := range seen {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

func (h Handler) targetExistenceLookup() TargetNodeExistenceLookup {
	if h.TargetNodeExistence != nil {
		return h.TargetNodeExistence
	}
	if lookup, ok := h.StateNodeExistence.(TargetNodeExistenceLookup); ok {
		return lookup
	}
	return nil
}

func (h Handler) runCrossStackPhase2(
	ctx context.Context,
	intent reducercontract.Intent,
	skipRetract bool,
	candidates []cloudCandidate,
	phase1Rows []map[string]any,
	matchesByARN map[string][]ActiveStateARNMatch,
) (int, phase2MetricsSummary, error) {
	if h.CrossStackLookup == nil || h.CrossStackEdgeWriter == nil {
		return 0, phase2MetricsSummary{}, nil
	}

	query := buildCrossStackQuery(candidates, matchesByARN)
	evidence, err := h.CrossStackLookup.LoadCrossStackEvidence(ctx, query)
	if err != nil {
		return 0, phase2MetricsSummary{}, fmt.Errorf("load tfstate cross-stack evidence: %w", err)
	}

	appliedStateUIDs, appliedCloudUIDs := phase1MatchedEndpointSets(phase1Rows)
	readsCloudRows, readsCloudAmbig := buildReadsCloudResourceRows(candidates, evidence.DataCloudMatches)
	managedAnchorTouched, anchorAmbig := resolveManagedModuleAnchorTouches(candidates, evidence.ManagedAnchorMatches)
	moduleRows, moduleAmbig, moduleUnresolved := buildAppliedFromModuleRows(matchesByARN, managedAnchorTouched, evidence.DataCloudMatches, evidence.ExternalModulesByStateScope)
	remoteRows, remoteAmbig, remoteUnresolved := buildReadsRemoteStateRows(evidence.RemoteStateReads)
	tagRows, tagUnambig, tagAmbigRefused := buildTagCorrelatedRows(candidates, evidence.TagStateCandidates, appliedStateUIDs, appliedCloudUIDs)

	existence := h.targetExistenceLookup()
	var skippedTags, skippedModules, skippedRemotes, skippedDataReads int
	if existence != nil {
		stateUIDs := collectSourceUIDs(moduleRows, remoteRows, readsCloudRows, tagRows)
		existingStates, err := existence.ExistingTerraformStateResourceUIDs(ctx, stateUIDs)
		if err != nil {
			return 0, phase2MetricsSummary{}, fmt.Errorf("verify cross-stack source state uids: %w", err)
		}
		moduleRows, skippedModules = filterRowsByEndpointKey(moduleRows, "source_uid", existingStates, skippedModules)
		remoteRows, skippedRemotes = filterRowsByEndpointKey(remoteRows, "source_uid", existingStates, skippedRemotes)
		readsCloudRows, skippedDataReads = filterRowsByEndpointKey(readsCloudRows, "source_uid", existingStates, skippedDataReads)
		tagRows, skippedTags = filterRowsByEndpointKey(tagRows, "source_uid", existingStates, skippedTags)

		modTargetUIDs := collectTargetUIDs(moduleRows)
		existingModules, err := existence.ExistingTerraformModuleUIDs(ctx, modTargetUIDs)
		if err != nil {
			return 0, phase2MetricsSummary{}, fmt.Errorf("verify cross-stack target module uids: %w", err)
		}
		moduleRows, skippedModules = filterRowsByEndpointKey(moduleRows, "target_uid", existingModules, skippedModules)

		backendTargetUIDs := collectTargetUIDs(remoteRows)
		existingBackends, err := existence.ExistingTerraformBackendUIDs(ctx, backendTargetUIDs)
		if err != nil {
			return 0, phase2MetricsSummary{}, fmt.Errorf("verify cross-stack target backend uids: %w", err)
		}
		remoteRows, skippedRemotes = filterRowsByEndpointKey(remoteRows, "target_uid", existingBackends, skippedRemotes)
	}

	if evidence.Truncated {
		if !skipRetract {
			slog.WarnContext(ctx, "skipping tfstate phase2 retract because cross-stack evidence lookup truncated",
				log.ScopeID(intent.ScopeID),
				log.GenerationID(intent.GenerationID),
				log.Domain(string(intent.Domain)),
			)
		}
		skipRetract = true
	}

	if !skipRetract {
		scopeIDs := []string{intent.ScopeID}
		if err := h.CrossStackEdgeWriter.RetractAppliedFromModuleEdges(ctx, scopeIDs, intent.GenerationID, EvidenceSourceCrossStack); err != nil {
			return 0, phase2MetricsSummary{}, fmt.Errorf("retract applied_from_module edges: %w", err)
		}
		if err := h.CrossStackEdgeWriter.RetractReadsRemoteStateEdges(ctx, scopeIDs, intent.GenerationID, EvidenceSourceCrossStack); err != nil {
			return 0, phase2MetricsSummary{}, fmt.Errorf("retract reads_remote_state edges: %w", err)
		}
		if err := h.CrossStackEdgeWriter.RetractReadsCloudResourceEdges(ctx, scopeIDs, intent.GenerationID, EvidenceSourceCrossStack); err != nil {
			return 0, phase2MetricsSummary{}, fmt.Errorf("retract reads_cloud_resource edges: %w", err)
		}
		if err := h.CrossStackEdgeWriter.RetractTagCorrelatedWithEdges(ctx, scopeIDs, intent.GenerationID, EvidenceSourceTagCorrelation); err != nil {
			return 0, phase2MetricsSummary{}, fmt.Errorf("retract tag_correlated_with edges: %w", err)
		}
	}

	if len(moduleRows) > 0 {
		if err := h.CrossStackEdgeWriter.WriteAppliedFromModuleEdges(ctx, moduleRows, intent.ScopeID, intent.GenerationID, EvidenceSourceCrossStack); err != nil {
			return 0, phase2MetricsSummary{}, fmt.Errorf("write applied_from_module edges: %w", err)
		}
	}
	if len(remoteRows) > 0 {
		if err := h.CrossStackEdgeWriter.WriteReadsRemoteStateEdges(ctx, remoteRows, intent.ScopeID, intent.GenerationID, EvidenceSourceCrossStack); err != nil {
			return 0, phase2MetricsSummary{}, fmt.Errorf("write reads_remote_state edges: %w", err)
		}
	}
	if len(readsCloudRows) > 0 {
		if err := h.CrossStackEdgeWriter.WriteReadsCloudResourceEdges(ctx, readsCloudRows, intent.ScopeID, intent.GenerationID, EvidenceSourceCrossStack); err != nil {
			return 0, phase2MetricsSummary{}, fmt.Errorf("write reads_cloud_resource edges: %w", err)
		}
	}
	if len(tagRows) > 0 {
		if err := h.CrossStackEdgeWriter.WriteTagCorrelatedWithEdges(ctx, tagRows, intent.ScopeID, intent.GenerationID, EvidenceSourceTagCorrelation); err != nil {
			return 0, phase2MetricsSummary{}, fmt.Errorf("write tag_correlated_with edges: %w", err)
		}
	}

	summary := phase2MetricsSummary{
		moduleMaterialized:    len(moduleRows),
		moduleAmbiguous:       moduleAmbig + anchorAmbig,
		moduleUnresolved:      moduleUnresolved,
		moduleSkipped:         skippedModules,
		remoteMaterialized:    len(remoteRows),
		remoteAmbiguous:       remoteAmbig,
		remoteUnresolved:      remoteUnresolved,
		remoteSkipped:         skippedRemotes,
		dataReadMaterialized:  len(readsCloudRows),
		dataReadAmbiguous:     readsCloudAmbig,
		dataReadSkipped:       skippedDataReads,
		tagMatchedUnambiguous: maxInt(0, tagUnambig-skippedTags),
		tagAmbiguousRefused:   tagAmbigRefused,
		tagSkipped:            skippedTags,
	}
	h.recordPhase2Metrics(ctx, summary)
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		span.SetAttributes(
			attribute.Int("tfstate_cross_stack_module_edges", len(moduleRows)),
			attribute.Int("tfstate_cross_stack_remote_state_edges", len(remoteRows)),
			attribute.Int("tfstate_cross_stack_data_read_edges", len(readsCloudRows)),
			attribute.Int("tfstate_tag_correlated_edges", len(tagRows)),
			attribute.Int64("tfstate_tag_ambiguous_refused", tagAmbigRefused),
			attribute.Bool("tfstate_cross_stack_truncated", evidence.Truncated),
		)
	}

	return len(moduleRows) + len(remoteRows) + len(readsCloudRows) + len(tagRows), summary, nil
}

type phase2MetricsSummary struct {
	moduleMaterialized    int
	moduleAmbiguous       int
	moduleUnresolved      int
	moduleSkipped         int
	remoteMaterialized    int
	remoteAmbiguous       int
	remoteUnresolved      int
	remoteSkipped         int
	dataReadMaterialized  int
	dataReadAmbiguous     int
	dataReadSkipped       int
	tagMatchedUnambiguous int
	tagAmbiguousRefused   int64
	tagSkipped            int
}

func (h Handler) recordPhase2Metrics(ctx context.Context, summary phase2MetricsSummary) {
	if h.Instruments == nil {
		return
	}
	if counter := h.Instruments.TerraformStateCrossStackEdges; counter != nil {
		add := func(et edgetype.EdgeType, outcome string, val int) {
			if val <= 0 {
				return
			}
			counter.Add(ctx, int64(val), metric.WithAttributes(
				telemetry.AttrEdgeType(string(et)),
				telemetry.AttrOutcome(outcome),
			))
		}
		add(edgetype.AppliedFromModule, "materialized", summary.moduleMaterialized)
		add(edgetype.AppliedFromModule, "ambiguous", summary.moduleAmbiguous)
		add(edgetype.AppliedFromModule, "unresolved", summary.moduleUnresolved)
		add(edgetype.AppliedFromModule, "skipped", summary.moduleSkipped)
		add(edgetype.ReadsRemoteState, "materialized", summary.remoteMaterialized)
		add(edgetype.ReadsRemoteState, "ambiguous", summary.remoteAmbiguous)
		add(edgetype.ReadsRemoteState, "unresolved", summary.remoteUnresolved)
		add(edgetype.ReadsRemoteState, "skipped", summary.remoteSkipped)
		add(edgetype.ReadsCloudResource, "materialized", summary.dataReadMaterialized)
		add(edgetype.ReadsCloudResource, "ambiguous", summary.dataReadAmbiguous)
		add(edgetype.ReadsCloudResource, "skipped", summary.dataReadSkipped)
	}
	if tagCounter := h.Instruments.TerraformStateTagCorrelations; tagCounter != nil {
		addTag := func(outcome string, val int64) {
			if val <= 0 {
				return
			}
			tagCounter.Add(ctx, val, metric.WithAttributes(telemetry.AttrOutcome(outcome)))
		}
		addTag("matched_unambiguous", int64(summary.tagMatchedUnambiguous))
		addTag("ambiguous_refused", summary.tagAmbiguousRefused)
		addTag("skipped", int64(summary.tagSkipped))
	}
}

func buildCrossStackQuery(candidates []cloudCandidate, matchesByARN map[string][]ActiveStateARNMatch) CrossStackQuery {
	arnSet := make(map[string]struct{}, len(candidates))
	idSet := make(map[string]struct{}, len(candidates)*2)
	anchorSet := make(map[string]struct{}, len(candidates)*4)
	typeSet := make(map[string]struct{}, len(candidates))
	scopeSet := make(map[string]struct{}, len(matchesByARN))
	tagEnabled := false

	for _, cand := range candidates {
		if cand.ARN != "" {
			arnSet[cand.ARN] = struct{}{}
		}
		if cand.ResourceID != "" {
			idSet[cand.ResourceID] = struct{}{}
		}
		if cand.Name != "" {
			idSet[cand.Name] = struct{}{}
		}
		for _, anchorHash := range cand.PhysicalAnchorHashes {
			if anchorHash != "" {
				anchorSet[anchorHash] = struct{}{}
			}
		}
		if len(cand.Tags) > 0 && len(tags.NormalizeCanonicalTags(cand.Tags)) > 0 {
			tagEnabled = true
			if normType := strings.ToLower(strings.TrimSpace(cand.ResourceType)); normType != "" {
				typeSet[normType] = struct{}{}
			}
		}
	}
	for _, matches := range matchesByARN {
		for _, m := range matches {
			if s := strings.TrimSpace(m.StateScopeID); s != "" {
				scopeSet[s] = struct{}{}
			}
		}
	}

	return CrossStackQuery{
		CloudARNs:              sortedSetKeys(arnSet),
		CloudResourceIDs:       sortedSetKeys(idSet),
		PhysicalAnchorHashes:   sortedSetKeys(anchorSet),
		TagSearchEnabled:       tagEnabled,
		CandidateResourceTypes: sortedSetKeys(typeSet),
		TouchedStateScopeIDs:   sortedSetKeys(scopeSet),
	}
}
