// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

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

// MaterializationDomainDefinition returns the additive domain contract for
// DomainCloudSecurityFindingMaterialization.
func MaterializationDomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainCloudSecurityFindingMaterialization,
		Summary: "materialize normalized cloud_security_finding facts into deduplicated :CloudSecurityFinding nodes, verified :CloudResource AFFECTS edges, and per-source lifecycle retracts",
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

// Handler reduces DomainCloudSecurityFindingMaterialization intents into Neo4j.
type Handler struct {
	FactLoader           factload.FactLoader
	ResourceLookup       ResourceLookup
	GraphWriter          GraphWriter
	PriorGenerationCheck reducercontract.PriorGenerationCheck
	Tracer               trace.Tracer
	Instruments          *telemetry.Instruments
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
		ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, []string{cloud.SecurityFindingFactKind},
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load cloud security finding facts: %w", err)
	}

	decoded, quarantined, err := decodeFindingEnvelopes(intent.ScopeID, envelopes)
	if err != nil {
		return reducercontract.Result{}, err
	}
	inputInvalidCount := factdecode.RecordQuarantinedFacts(
		ctx, h.Instruments, reducercontract.DomainCloudSecurityFindingMaterialization,
		intent.ScopeID, intent.GenerationID, quarantined,
	)

	resolvedByAccount := make(map[string][]ResolvedResource)
	if h.ResourceLookup != nil {
		queries := buildResourceQueriesByAccount(decoded)
		for acct, query := range queries {
			found, err := h.ResourceLookup.ResolveResources(ctx, query)
			if err != nil {
				return reducercontract.Result{}, fmt.Errorf("resolve cloud resources for account %q: %w", acct, err)
			}
			resolvedByAccount[acct] = found
		}
	}

	rows, activeUIDsBySource, matchedEdges, unresolvedAnchors, err := materializeBatchRows(
		intent.ScopeID, intent.GenerationID, decoded, resolvedByAccount,
	)
	if err != nil {
		return reducercontract.Result{}, err
	}

	if err := h.GraphWriter.WriteCloudSecurityFindings(ctx, rows, intent.ScopeID, intent.GenerationID); err != nil {
		return reducercontract.Result{}, fmt.Errorf("write cloud security findings: %w", err)
	}

	sameGenRefresh := intent.AttemptCount > 1 || strings.TrimSpace(intent.RequeueReason) != ""
	skipRetract := false
	if !sameGenRefresh && h.PriorGenerationCheck != nil {
		hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
		if err != nil {
			return reducercontract.Result{}, fmt.Errorf("check prior generation for cloud security findings: %w", err)
		}
		skipRetract = !hasPrior
	}

	var accountIDs []string
	if acct, _, _, ok := cloudjoin.ParseAWSScopeID(intent.ScopeID); ok && acct != "" {
		accountIDs = []string{acct}
	}
	if !skipRetract {
		servicesToRetract, err := collectServicesToRetract(ctx, h.GraphWriter, intent.ScopeID, accountIDs, decoded)
		if err != nil {
			return reducercontract.Result{}, fmt.Errorf("list prior cloud security finding sources: %w", err)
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
				return reducercontract.Result{}, fmt.Errorf("retract prior cloud security findings (%s): %w", sourceService, err)
			}
		}
	}

	slog.InfoContext(
		ctx, "cloud security finding materialization completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(reducercontract.DomainCloudSecurityFindingMaterialization)),
		slog.Int("finding_nodes", len(rows)),
		slog.Int("affects_edges", matchedEdges),
		slog.Int("unresolved_anchors", unresolvedAnchors),
		slog.Int("input_invalid_count", inputInvalidCount),
		slog.Duration("duration", time.Since(totalStart)),
	)

	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainCloudSecurityFindingMaterialization,
		Status:          reducercontract.ResultStatusSucceeded,
		CanonicalWrites: len(rows) + matchedEdges,
		EvidenceSummary: fmt.Sprintf(
			"materialized %d cloud security findings and %d AFFECTS edges (%d unresolved anchors)",
			len(rows), matchedEdges, unresolvedAnchors,
		),
		SubSignals: factdecode.InputInvalidSubSignals(inputInvalidCount),
	}, nil
}

func collectServicesToRetract(
	ctx context.Context,
	writer GraphWriter,
	scopeID string,
	accountIDs []string,
	decoded []decodedFinding,
) ([]string, error) {
	seen := make(map[string]struct{})
	for _, svc := range collectSourceServices(decoded) {
		seen[svc] = struct{}{}
	}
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
	return sortedStringKeys(seen), nil
}
