// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	pgcloudflare "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const cloudflareEvidenceSource = "reducer/cloudflare-resource"

// CloudResourceNodeWriter writes base :CloudResource nodes for Cloudflare resources.
type CloudResourceNodeWriter interface {
	WriteCloudResourceNodes(ctx context.Context, rows []map[string]any, evidenceSource string) error
}

// OriginCandidateLookup loads active-generation AWS and GCP candidate origins,
// listeners/rules, and security-group ingress rules.
type OriginCandidateLookup interface {
	LoadOriginCandidates(ctx context.Context) (pgcloudflare.OriginCandidateSet, error)
}

// CloudflareGraphWriter stamps Cloudflare properties onto :CloudResource nodes
// and writes/retracts closed-vocabulary FRONTED_BY and ROUTES_TO origin edges.
type CloudflareGraphWriter interface {
	WriteCloudflareNodeProperties(ctx context.Context, nodes []map[string]any, scopeID, generationID, evidenceSource string) error
	WriteCloudflareEdges(ctx context.Context, edges []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractCloudflareEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
	RetractStaleCloudflareEdges(ctx context.Context, scopeID, generationID, evidenceSource string) error
}

// MaterializationDomainDefinition returns the additive domain contract for
// DomainCloudflareResourceMaterialization.
func MaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainCloudflareResourceMaterialization,
		Summary: "materialize Cloudflare resources, resolve exact cross-cloud origin edges, and evaluate origin-bypass posture",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		CrossScopeDependencies: crossscope.DependenciesForRegistration(reducercontract.DomainCloudflareResourceMaterialization),
		TruthContract: truth.Contract{
			CanonicalKind: "cloudflare_resource_materialization",
			SourceLayers: []truth.Layer{
				truth.LayerObservedResource,
			},
		},
	}
}

// Handler reduces DomainCloudflareResourceMaterialization intents into Neo4j
// :CloudResource nodes and FRONTED_BY / ROUTES_TO origin edges.
type Handler struct {
	FactLoader           factload.FactLoader
	OriginLookup         OriginCandidateLookup
	NodeWriter           CloudResourceNodeWriter
	GraphWriter          CloudflareGraphWriter
	PhasePublisher       gpphase.PhasePublisher
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	NodeRetracter        reducercontract.CloudResourceNodeRetracter
	PriorGeneration      reducercontract.PriorGenerationID
	Tracer               trace.Tracer
	Instruments          *telemetry.Instruments
}

type cloudflareRunTally struct {
	matchedByKey    map[[2]string]int64
	unresolvedByRsn map[string]int64
	bypassFindings  map[[2]string]int64
	matchedTotal    int
	unresolvedTotal int
	bypassRiskTotal int
	edgesAttempted  int
}

// Handle processes one DomainCloudflareResourceMaterialization intent.
func (h Handler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	totalStart := time.Now()
	if intent.Domain != reducercontract.DomainCloudflareResourceMaterialization {
		return reducercontract.Result{}, fmt.Errorf("cloudflare resource materialization handler does not accept domain %q", intent.Domain)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("cloudflare resource materialization fact loader is required")
	}
	if h.NodeWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("cloudflare resource materialization node writer is required")
	}
	if h.GraphWriter == nil {
		return reducercontract.Result{}, fmt.Errorf("cloudflare resource materialization graph writer is required")
	}

	if h.Tracer != nil {
		var span trace.Span
		ctx, span = h.Tracer.Start(
			ctx,
			telemetry.SpanReducerCloudflareResourceMaterialization,
			trace.WithAttributes(
				attribute.String(telemetry.LogKeyScopeID, intent.ScopeID),
				attribute.String(telemetry.LogKeyGenerationID, intent.GenerationID),
			),
		)
		defer span.End()
	}

	envelopes, err := factload.LoadFactsForKinds(
		ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, cloudflareFactKinds,
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load cloudflare facts: %w", err)
	}

	extracted, err := extractCloudflareFacts(envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}
	inputInvalidCount := factdecode.RecordQuarantinedFacts(
		ctx, h.Instruments, reducercontract.DomainCloudflareResourceMaterialization,
		intent.ScopeID, intent.GenerationID, extracted.Quarantined,
	)
	emitWarningLogs(ctx, intent, extracted.Warnings)

	originIdx, err := h.loadOriginIndex(ctx, intent)
	if err != nil {
		return reducercontract.Result{}, err
	}

	propRows, edgeRows, tally := buildCloudflareGraphRows(extracted, originIdx)

	retractedNodes, err := h.persistCloudflareGraph(ctx, intent, extracted, propRows, edgeRows)
	if err != nil {
		return reducercontract.Result{}, err
	}

	h.recordMetrics(ctx, tally)
	slog.InfoContext(
		ctx, "cloudflare resource materialization completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(reducercontract.DomainCloudflareResourceMaterialization)),
		slog.Int("node_count", len(extracted.NodeRows)),
		slog.Int("retracted_nodes", retractedNodes),
		slog.Int("edge_count", len(edgeRows)),
		slog.Int("matched_origins", tally.matchedTotal),
		slog.Int("unresolved_origins", tally.unresolvedTotal),
		slog.Int("bypass_risk_count", tally.bypassRiskTotal),
		slog.Int("collection_warnings", len(extracted.Warnings)),
		slog.Int("input_invalid_count", inputInvalidCount),
		slog.Duration("duration", time.Since(totalStart)),
	)

	subSignals := factdecode.InputInvalidSubSignals(inputInvalidCount)
	if retractedNodes > 0 {
		if subSignals == nil {
			subSignals = make(map[string]float64, 1)
		}
		subSignals["retracted_nodes"] = float64(retractedNodes)
	}
	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainCloudflareResourceMaterialization,
		Status:          reducercontract.ResultStatusSucceeded,
		CanonicalWrites: len(extracted.NodeRows) + len(edgeRows),
		EvidenceSummary: fmt.Sprintf(
			"materialized %d cloudflare nodes, retracted %d dead node(s), wrote %d origin and zone edges (%d matched, %d unresolved, %d bypass_risk)",
			len(extracted.NodeRows), retractedNodes, len(edgeRows), tally.matchedTotal, tally.unresolvedTotal, tally.bypassRiskTotal,
		),
		SubSignals: subSignals,
	}, nil
}

func (h Handler) loadOriginIndex(ctx context.Context, intent reducercontract.Intent) (*originIndex, error) {
	var (
		candidateSet pgcloudflare.OriginCandidateSet
		err          error
	)
	if h.OriginLookup != nil {
		candidateSet, err = h.OriginLookup.LoadOriginCandidates(ctx)
		if err != nil {
			return nil, fmt.Errorf("load active origin candidates: %w", err)
		}
		candidatesTruncated := candidateSet.CandidatesTruncated || (!candidateSet.SecurityEvidenceTruncated && candidateSet.Truncated)
		securityTruncated := candidateSet.SecurityEvidenceTruncated
		if candidatesTruncated || securityTruncated {
			slog.WarnContext(
				ctx, "cloudflare origin candidate query truncated; failing closed to unknown bypass posture",
				log.ScopeID(intent.ScopeID),
				log.GenerationID(intent.GenerationID),
				log.Domain(string(reducercontract.DomainCloudflareResourceMaterialization)),
				slog.Int("loaded_candidates", candidateSet.Facts.Len()),
				slog.Bool("candidates_truncated", candidatesTruncated),
				slog.Bool("security_evidence_truncated", securityTruncated),
			)
		}
	}
	originIdx, err := buildOriginIndex(candidateSet.Facts)
	if err != nil {
		return nil, fmt.Errorf("build cloudflare origin index: %w", err)
	}
	originIdx.candidatesTruncated = candidateSet.CandidatesTruncated || (!candidateSet.SecurityEvidenceTruncated && candidateSet.Truncated)
	originIdx.securityEvidenceTruncated = candidateSet.SecurityEvidenceTruncated
	originIdx.truncated = candidateSet.Truncated || originIdx.candidatesTruncated || originIdx.securityEvidenceTruncated
	return originIdx, nil
}

func (h Handler) persistCloudflareGraph(
	ctx context.Context,
	intent reducercontract.Intent,
	extracted cloudflareExtraction,
	propRows []map[string]any,
	edgeRows []map[string]any,
) (int, error) {
	if err := h.NodeWriter.WriteCloudResourceNodes(ctx, extracted.NodeRows, cloudflareEvidenceSource); err != nil {
		return 0, fmt.Errorf("write cloudflare cloud resource nodes: %w", err)
	}
	retractedNodes, err := factload.RetractDeadCloudResourceNodes(
		ctx,
		h.FactLoader,
		h.PriorGeneration,
		h.NodeRetracter,
		intent.ScopeID,
		intent.GenerationID,
		cloudflareFactKinds,
		func(prior []facts.Envelope) (map[string]struct{}, error) {
			priorExtracted, err := extractCloudflareFacts(prior)
			if err != nil {
				return nil, err
			}
			return factload.CloudResourceRowUIDSet(priorExtracted.NodeRows), nil
		},
		factload.CloudResourceRowUIDSet(extracted.NodeRows),
		cloudflareEvidenceSource,
	)
	if err != nil {
		return 0, err
	}
	if err := h.GraphWriter.WriteCloudflareNodeProperties(ctx, propRows, intent.ScopeID, intent.GenerationID, cloudflareEvidenceSource); err != nil {
		return 0, fmt.Errorf("write cloudflare node properties: %w", err)
	}

	sameGenRefresh := intent.AttemptCount > 1 || strings.TrimSpace(intent.RequeueReason) != ""
	if sameGenRefresh {
		if err := h.GraphWriter.RetractCloudflareEdges(ctx, []string{intent.ScopeID}, intent.GenerationID, cloudflareEvidenceSource); err != nil {
			return 0, fmt.Errorf("retract cloudflare edges before refresh: %w", err)
		}
	}
	if err := h.GraphWriter.WriteCloudflareEdges(ctx, edgeRows, intent.ScopeID, intent.GenerationID, cloudflareEvidenceSource); err != nil {
		return 0, fmt.Errorf("write cloudflare origin edges: %w", err)
	}
	if !sameGenRefresh {
		skipRetract, err := h.shouldSkipRetract(ctx, intent)
		if err != nil {
			return 0, err
		}
		if !skipRetract {
			if err := h.GraphWriter.RetractStaleCloudflareEdges(ctx, intent.ScopeID, intent.GenerationID, cloudflareEvidenceSource); err != nil {
				return 0, fmt.Errorf("retract stale cloudflare edges: %w", err)
			}
		}
	}

	if h.PhasePublisher != nil {
		if state, ok := gpphase.StateForIntentValue(intent, gpphase.KeyspaceCloudResourceUID, gpphase.PhaseCanonicalNodesCommitted, time.Now().UTC()); ok {
			if err := h.PhasePublisher.PublishGraphProjectionPhases(ctx, []gpphase.PhaseState{state}); err != nil {
				return 0, fmt.Errorf("publish cloudflare canonical_nodes_committed phase: %w", err)
			}
		}
	}
	return retractedNodes, nil
}

func buildCloudflareGraphRows(
	extracted cloudflareExtraction,
	originIdx *originIndex,
) ([]map[string]any, []map[string]any, cloudflareRunTally) {
	tally := cloudflareRunTally{
		matchedByKey:    make(map[[2]string]int64),
		unresolvedByRsn: make(map[string]int64),
		bypassFindings:  make(map[[2]string]int64),
	}

	dnsByUID := make(map[string]dnsRecordInput, len(extracted.DNSRecords))
	for _, rec := range extracted.DNSRecords {
		dnsByUID[rec.UID] = rec
	}

	propRows := make([]map[string]any, 0, len(extracted.NodeRows))
	edgeRows := make([]map[string]any, 0, len(extracted.DNSRecords)*2)

	for _, node := range extracted.NodeRows {
		uid, _ := node["uid"].(string)
		rec, isDNS := dnsByUID[uid]
		if !isDNS {
			propRow := map[string]any{
				"uid":      uid,
				"provider": "cloudflare",
			}
			if resourceType, _ := node["resource_type"].(string); resourceType == cloud.CloudflareWAFRulesetFactKind {
				// #12491: stamp WAF zone/phase/rule detail onto the node and
				// link zone-scoped rulesets IN_ZONE to their parent zone.
				for _, key := range []string{
					"zone_id", "zone_name", "zone_uid", "phase", "ruleset_kind",
					"rule_count", "enabled_rule_count", "managed_ruleset_refs",
					"action_counts_json", "rule_summaries_json", "rule_summaries_truncated",
				} {
					propRow[key] = node[key]
				}
				if zoneUID, _ := node["zone_uid"].(string); zoneUID != "" {
					accountID, _ := node["account_id"].(string)
					edgeRows = append(edgeRows, map[string]any{
						"source_uid":           uid,
						"target_uid":           zoneUID,
						"relationship_type":    string(edgetype.InZone),
						"provider":             "cloudflare",
						"account_id":           accountID,
						"resolution_mode":      "zone_id",
						"origin_bypass_state":  "",
						"origin_bypass_risk":   false,
						"origin_bypass_reason": "",
					})
					tally.edgesAttempted++
				}
			}
			propRows = append(propRows, propRow)
			continue
		}

		propRow := map[string]any{
			"uid":                  uid,
			"provider":             "cloudflare",
			"proxied":              rec.Proxied,
			"origin_bypass_state":  "",
			"origin_bypass_risk":   false,
			"origin_bypass_reason": "",
			"matched_origin_uid":   "",
		}
		if rec.Proxied {
			match := resolveOrigin(rec, originIdx)
			if match.Matched {
				tally.matchedTotal++
				tally.matchedByKey[[2]string{match.Candidate.Provider, match.ResolutionMode}]++

				edgeHeaders := resolveEdgeSecretHeaders(extracted, rec)
				posture := EvaluateOriginBypassPosture(match.Candidate, rec.NormalizedRecordName, edgeHeaders, originIdx)
				tally.bypassFindings[[2]string{posture.State, posture.Reason}]++
				if posture.Risk {
					tally.bypassRiskTotal++
				}

				propRow["matched_origin_uid"] = match.Candidate.UID
				propRow["origin_bypass_state"] = posture.State
				propRow["origin_bypass_risk"] = posture.Risk
				propRow["origin_bypass_reason"] = posture.Reason

				edgeRows = append(edgeRows,
					map[string]any{
						"source_uid":           match.Candidate.UID,
						"target_uid":           uid,
						"relationship_type":    string(edgetype.FrontedBy),
						"provider":             "cloudflare",
						"account_id":           rec.AccountID,
						"resolution_mode":      match.ResolutionMode,
						"origin_bypass_state":  posture.State,
						"origin_bypass_risk":   posture.Risk,
						"origin_bypass_reason": posture.Reason,
					},
					map[string]any{
						"source_uid":           uid,
						"target_uid":           match.Candidate.UID,
						"relationship_type":    string(edgetype.RoutesTo),
						"provider":             "cloudflare",
						"account_id":           rec.AccountID,
						"resolution_mode":      match.ResolutionMode,
						"origin_bypass_state":  posture.State,
						"origin_bypass_risk":   posture.Risk,
						"origin_bypass_reason": posture.Reason,
					},
				)
				tally.edgesAttempted += 2
			} else if match.UnresolvedReason != "" {
				tally.unresolvedTotal++
				tally.unresolvedByRsn[match.UnresolvedReason]++
				propRow["origin_bypass_state"] = BypassStateUnknown
				propRow["origin_bypass_risk"] = false
				propRow["origin_bypass_reason"] = match.UnresolvedReason
			}
		}
		propRows = append(propRows, propRow)
	}
	return propRows, edgeRows, tally
}

func resolveEdgeSecretHeaders(extracted cloudflareExtraction, rec dnsRecordInput) map[string]struct{} {
	merged := make(map[string]struct{})
	if rec.NormalizedRecordName != "" {
		maps.Copy(merged, extracted.EdgeHeadersByHost[rec.NormalizedRecordName])
	}
	if rec.ZoneID != "" {
		maps.Copy(merged, extracted.EdgeHeadersByZone[rec.ZoneID])
	}
	return merged
}

func emitWarningLogs(ctx context.Context, intent reducercontract.Intent, warnings []collectionWarningRecord) {
	for _, w := range warnings {
		slog.WarnContext(
			ctx, "cloudflare collector warning observed",
			log.ScopeID(intent.ScopeID),
			log.GenerationID(intent.GenerationID),
			slog.String("account_id", w.AccountID),
			slog.String("warning_kind", w.WarningKind),
			slog.String("outcome", w.Outcome),
			slog.String("zone_id", w.ZoneID),
			slog.String("endpoint", w.Endpoint),
			slog.Int("http_status", w.HTTPStatus),
			slog.String("reason", w.Reason),
			slog.Bool("retryable", w.Retryable),
			slog.Int("hidden_count", w.HiddenCount),
		)
	}
}

func (h Handler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 || strings.TrimSpace(intent.RequeueReason) != "" {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for cloudflare retract: %w", err)
	}
	return !hasPrior, nil
}

func (h Handler) recordMetrics(ctx context.Context, tally cloudflareRunTally) {
	if h.Instruments == nil {
		return
	}
	for key, count := range tally.matchedByKey {
		h.Instruments.RecordCloudflareMatchedOrigin(ctx, key[0], key[1], count)
	}
	for reason, count := range tally.unresolvedByRsn {
		h.Instruments.RecordCloudflareUnresolvedOriginTarget(ctx, reason, count)
	}
	for key, count := range tally.bypassFindings {
		h.Instruments.RecordCloudflareOriginBypassFinding(ctx, key[0], key[1], count)
	}
}
