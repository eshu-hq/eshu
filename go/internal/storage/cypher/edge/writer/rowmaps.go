// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
	codecall "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/code/call"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/deployable"
)

// buildHandlesRouteRowMap converts a handles_route intent payload into the flat
// UNWIND parameter map for the HANDLES_ROUTE upsert. It skips the row (ok=false)
// when any MATCH key — function_entity_id, repo_id, or path — is empty so an
// unresolvable edge is never written. Provenance fields are passed through from
// the reducer, which derives them from the resolution method.
func buildHandlesRouteRowMap(
	payload map[string]any,
	evidenceSource string,
) (string, map[string]any, bool) {
	functionEntityID := sourcecypher.PayloadString(payload, "function_entity_id")
	repoID := sourcecypher.PayloadString(payload, "repo_id")
	path := sourcecypher.PayloadString(payload, "path")
	if functionEntityID == "" || repoID == "" || path == "" {
		return "", nil, false
	}
	resolutionMethod := sourcecypher.PayloadString(payload, "resolution_method")
	return node.BatchCanonicalHandlesRouteEdgeUpsertCypher, map[string]any{
		"function_entity_id": functionEntityID,
		"repo_id":            repoID,
		"path":               path,
		"http_method":        sourcecypher.PayloadString(payload, "http_method"),
		"resolution_method":  resolutionMethod,
		"confidence":         sourcecypher.PayloadFloat(payload, "confidence"),
		"reason":             sourcecypher.PayloadString(payload, "reason"),
		"evidence_source":    evidenceSource,
	}, true
}

// deployableUnitRowEndpoints returns the endpoint repository ids of a
// deployable-unit row and whether the write path can route it. It is the one
// routability rule shared by the upsert row map and the #8283 post-write
// verification, so verification probes exactly the rows the write sent.
func deployableUnitRowEndpoints(payload map[string]any) (repoID, deploymentRepoID string, routable bool) {
	return deployable.RowEndpoints(payload)
}

func buildDeployableUnitCorrelationRowMap(
	payload map[string]any,
	evidenceSource string,
) (string, map[string]any, bool) {
	repoID, deploymentRepoID, routable := deployableUnitRowEndpoints(payload)
	if !routable {
		return "", nil, false
	}
	unitKey := sourcecypher.PayloadString(payload, "deployable_unit_key")
	correlationKey := sourcecypher.PayloadString(payload, "correlation_key")
	relationshipType := sourcecypher.PayloadString(payload, "relationship_type")
	if relationshipType == "" {
		relationshipType = string(edgetype.CorrelatesDeployableUnit)
	}
	return node.BatchCanonicalDeployableUnitCorrelationUpsertCypher, map[string]any{
		"repo_id":             repoID,
		"deployment_repo_id":  deploymentRepoID,
		"deployable_unit_key": unitKey,
		"correlation_key":     correlationKey,
		"relationship_type":   relationshipType,
		"evidence_type":       sourcecypher.PayloadString(payload, "evidence_type"),
		"evidence_source":     evidenceSource,
		"resolution_source":   sourcecypher.PayloadString(payload, "resolution_source"),
		"resolved_id":         sourcecypher.PayloadString(payload, "resolved_id"),
		"generation_id":       sourcecypher.PayloadString(payload, "generation_id"),
		"admission_state":     sourcecypher.PayloadString(payload, "admission_state"),
		"confidence":          sourcecypher.RepoRelationshipConfidence(sourcecypher.PayloadFloat(payload, "confidence")),
		"evidence_count":      sourcecypher.PayloadInt(payload, "evidence_count"),
		"evidence_kinds":      sourcecypher.PayloadStringSlice(payload, "evidence_kinds"),
		"rule_pack":           sourcecypher.PayloadString(payload, "rule_pack"),
		"reason":              sourcecypher.PayloadString(payload, "reason"),
	}, true
}

func (w *EdgeWriter) codeCallBatchConfig() codecall.BatchConfig {
	return codecall.BatchConfig{
		Executor:       w.executor,
		BatchSize:      w.batchSizeForDomain(reducercontract.DomainCodeCalls),
		GroupBatchSize: w.groupBatchSizeForDomain(reducercontract.DomainCodeCalls),
		Instruments:    w.Instruments,
		Logger:         w.Logger,
		Annotate:       annotateEdgeStatementSummaries,
		CaptureStubs:   captureRepositoryStubs,
		OnUnitComplete: func(ctx context.Context, domain, evidenceSource, mode string, stubs *sourcecypher.WriteCountsCollector, totalRows, writtenRows, droppedRows, routes, bs, groupSize int, duration float64, stmts []sourcecypher.Statement, recordGrouped, recordCodeCall bool) {
			w.reportRepositoryStubs(ctx, domain, evidenceSource, stubs, stmts)
			if recordGrouped {
				w.recordGroupedWrite(ctx, domain, mode, duration, stmts)
			}
			w.logSharedEdgeWrite(domain, evidenceSource, mode, totalRows, writtenRows, droppedRows, routes, bs, groupSize, duration, stmts)
			if recordCodeCall {
				w.recordCodeCallBatch(ctx, duration)
			}
		},
	}
}

// VerifyDeployableUnitEdges proves every routable admitted
// CORRELATES_DEPLOYABLE_UNIT row is present in the graph after WriteEdges
// returned (#8283, verified success). It implements
// contractwrite.DeployableUnitEdgeVerifier by delegating to the deployable leaf.
func (w *EdgeWriter) VerifyDeployableUnitEdges(
	ctx context.Context,
	rows []sharedintent.Row,
	evidenceSource string,
) error {
	err := deployable.VerifyEdges(ctx, deployable.VerifyConfig{
		Executor:    w.executor,
		Instruments: w.Instruments,
		Logger:      w.Logger,
	}, rows, evidenceSource)
	switch typed := err.(type) {
	case *deployable.MissingTargetError:
		return &targetMissingError{
			domain:         typed.Domain,
			batchRows:      typed.BatchRows,
			sampleRepoID:   typed.SampleRepoID,
			sampleIntentID: typed.SampleIntentID,
		}
	case *deployable.ProbeError:
		return &targetProbeError{
			domain:         typed.Domain,
			batchRows:      typed.BatchRows,
			sampleIntentID: typed.SampleIntentID,
			err:            typed.Err,
		}
	default:
		return err
	}
}
