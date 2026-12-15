// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incidentfinding"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// Phase is the statement-metadata phase every statement of this writer
// carries.
const Phase = "incident_security_finding"

// LabelIncident is the statement-metadata entity label of this writer.
const LabelIncident = "Incident"

// countedKey marks, inside the writer only, a counted statement. It is
// removed before the statement executes.
const countedKey = "_incident_finding_counted"

// countKind names what a counted statement reports.
type countKind string

const (
	// countClaimed: rows whose Incident took the claim.
	countClaimed countKind = "claimed"
	// countReleased: rows whose Incident still held the claim at release.
	countReleased countKind = "released"
)

// Writer persists TRIGGERED_BY_FINDING under the claim/fence protocol. It
// implements bridge.Writer.
type Writer struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewIncidentFindingGraphWriter returns a Writer backed by executor. A
// batchSize of 0 or less uses sourcecypher.DefaultBatchSize.
func NewIncidentFindingGraphWriter(executor sourcecypher.Executor, batchSize int) *Writer {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &Writer{executor: executor, batchSize: batchSize}
}

// ClaimIncidentFinding stamps claim on each set's Incident when the node
// carries the set's exact fence, superseding any earlier claim.
func (w *Writer) ClaimIncidentFinding(ctx context.Context, sets []bridge.IncidentSet, claim string) (bridge.ClaimResult, error) {
	if w == nil || w.executor == nil {
		return bridge.ClaimResult{}, fmt.Errorf("incident finding writer executor is required")
	}
	params, err := incidentFindingSetParams(sets, claim)
	if err != nil {
		return bridge.ClaimResult{}, err
	}
	counts, counted, err := w.runIncidentFindingStatements(ctx, markIncidentFindingCounted(w.incidentFindingBatch(FindingClaimCypher, params, "finding_claim", sourcecypher.OperationCanonicalUpsert), countClaimed))
	if err != nil {
		return bridge.ClaimResult{}, err
	}
	return bridge.ClaimResult{Claimed: int(counts[countClaimed]), Counted: counted}, nil
}

// WriteIncidentFinding writes each Incident's full set under claim: merge
// the desired edges, retract the rest, then release. A write a later claim
// superseded changes no edge.
func (w *Writer) WriteIncidentFinding(ctx context.Context, sets []bridge.IncidentSet, claim string) (bridge.WriteStats, error) {
	if w == nil || w.executor == nil {
		return bridge.WriteStats{}, fmt.Errorf("incident finding writer executor is required")
	}
	params, err := incidentFindingSetParams(sets, claim)
	if err != nil {
		return bridge.WriteStats{}, err
	}
	var stmts []sourcecypher.Statement
	// Incidents with no desired edge still retract and release below; the
	// merge and props batches carry one flat row per edge, so an empty set
	// contributes nothing there.
	edges := incidentFindingEdgeParams(sets, claim)
	stmts = append(stmts, w.incidentFindingBatch(TriggeredByFindingMergeCypher, edges, "triggered_by_finding_merge", sourcecypher.OperationCanonicalUpsert)...)
	stmts = append(stmts, w.incidentFindingBatch(TriggeredByFindingPropsCypher, edges, "triggered_by_finding_props", sourcecypher.OperationCanonicalUpsert)...)
	stmts = append(stmts, w.incidentFindingBatch(TriggeredByFindingRetractCypher, params, "triggered_by_finding_retract", sourcecypher.OperationCanonicalRetract)...)
	stmts = append(stmts, markIncidentFindingCounted(w.incidentFindingBatch(FindingReleaseCypher, params, "finding_release", sourcecypher.OperationCanonicalUpsert), countReleased)...)
	counts, counted, err := w.runIncidentFindingStatements(ctx, stmts)
	if err != nil {
		return bridge.WriteStats{}, err
	}
	return bridge.WriteStats{Released: int(counts[countReleased]), Counted: counted}, nil
}

// ReleaseIncidentFinding removes claim from each Incident that still
// carries that exact token, leaving a newer claim intact.
func (w *Writer) ReleaseIncidentFinding(ctx context.Context, sets []bridge.IncidentSet, claim string) error {
	if w == nil || w.executor == nil {
		return fmt.Errorf("incident finding writer executor is required")
	}
	params, err := incidentFindingSetParams(sets, claim)
	if err != nil {
		return err
	}
	_, _, err = w.runIncidentFindingStatements(ctx, markIncidentFindingCounted(w.incidentFindingBatch(FindingReleaseCypher, params, "finding_release", sourcecypher.OperationCanonicalUpsert), countReleased))
	return err
}

// incidentFindingSetParams binds one UNWIND row per set, sorted by incident uid, each with
// the keep list the retract complements. The claim, retract, and release
// statements use these rows, and incidentFindingSetParams also holds the fence validation
// that incidentFindingEdgeParams relies on.
func incidentFindingSetParams(sets []bridge.IncidentSet, claim string) ([]map[string]any, error) {
	if strings.TrimSpace(claim) == "" {
		return nil, fmt.Errorf("incident finding bridge needs a claim token")
	}
	sorted := append([]bridge.IncidentSet(nil), sets...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].IncidentUID < sorted[j].IncidentUID })
	params := make([]map[string]any, 0, len(sorted))
	for _, set := range sorted {
		if strings.TrimSpace(set.IncidentUID) == "" || strings.TrimSpace(set.ScopeID) == "" || strings.TrimSpace(set.GenerationID) == "" {
			return nil, fmt.Errorf("incident finding set needs an incident uid, scope, and generation fence")
		}
		keep := make([]string, 0, len(set.Edges))
		for _, e := range set.Edges {
			keep = append(keep, e.FindingUID)
		}
		sort.Strings(keep)
		params = append(params, map[string]any{
			"uid": set.IncidentUID, "scope_id": set.ScopeID, "generation_id": set.GenerationID,
			"evidence_source": bridge.EvidenceSource, "claim": claim,
			"keep_finding_uids": keep,
		})
	}
	return params, nil
}

// incidentFindingEdgeParams binds one flat UNWIND row per edge, sorted by incident uid and
// then finding uid, for the merge and props statements. Each row repeats its
// incident's exact fence and claim, because row is the only map binding a
// graph write may store. Callers validate sets with incidentFindingSetParams first.
func incidentFindingEdgeParams(sets []bridge.IncidentSet, claim string) []map[string]any {
	var params []map[string]any
	for _, set := range sets {
		for _, e := range set.Edges {
			params = append(params, map[string]any{
				"uid": set.IncidentUID, "scope_id": set.ScopeID, "generation_id": set.GenerationID,
				"evidence_source": bridge.EvidenceSource, "claim": claim,
				"finding_uid": e.FindingUID, "resolution_method": e.ResolutionMethod,
				"source_confidence": e.SourceConfidence, "matched_key": e.MatchedKey,
				"matched_field": e.MatchedField, "finding_scope_id": e.FindingScopeID,
				"edge_generation_id": e.GenerationID,
			})
		}
	}
	sort.SliceStable(params, func(i, j int) bool {
		if params[i]["uid"] != params[j]["uid"] {
			return params[i]["uid"].(string) < params[j]["uid"].(string)
		}
		return params[i]["finding_uid"].(string) < params[j]["finding_uid"].(string)
	})
	return params
}

// incidentFindingBatch builds the batched statements for one Cypher body with this
// writer's phase and entity metadata.
func (w *Writer) incidentFindingBatch(cypher string, rows []map[string]any, step string, operation sourcecypher.Operation) []sourcecypher.Statement {
	if len(rows) == 0 {
		return nil
	}
	stmts := sourcecypher.BuildBatchedStatements(cypher, rows, w.batchSize)
	for i := range stmts {
		stmts[i].Operation = operation
		stmts[i].Parameters[sourcecypher.StatementMetadataPhaseKey] = Phase
		stmts[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = LabelIncident
		stmts[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"label=%s rows=%d %s", LabelIncident, len(stmts[i].Parameters["rows"].([]map[string]any)), step,
		)
	}
	return stmts
}

// markIncidentFindingCounted tags stmts as counted statements of kind.
func markIncidentFindingCounted(stmts []sourcecypher.Statement, kind countKind) []sourcecypher.Statement {
	for i := range stmts {
		stmts[i].Parameters[countedKey] = kind
	}
	return stmts
}

// runIncidentFindingStatements executes stmts one at a time, collecting counted-write totals when
// the executor supports them. A counted statement whose executor reports
// unsupported falls back to a plain execute and reports counted=false, so
// callers never read a zero as a fence rejection.
func (w *Writer) runIncidentFindingStatements(ctx context.Context, stmts []sourcecypher.Statement) (map[countKind]int64, bool, error) {
	counts := map[countKind]int64{}
	counter, canCount := w.executor.(sourcecypher.CountedWriteExecutor)
	counted := canCount
	for _, stmt := range stmts {
		kind, isCounted := stmt.Parameters[countedKey].(countKind)
		delete(stmt.Parameters, countedKey)
		if canCount && isCounted {
			n, err := counter.ExecuteCountedWrite(ctx, stmt)
			if err == nil {
				counts[kind] += n
				continue
			}
			if !errors.Is(err, sourcecypher.ErrCountedWriteUnsupported) {
				return nil, false, sourcecypher.WrapRetryableNeo4jError(err)
			}
			canCount, counted = false, false
		}
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return nil, false, sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return counts, counted, nil
}
