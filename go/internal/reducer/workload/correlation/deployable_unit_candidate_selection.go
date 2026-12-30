// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/workload"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

func filterDeployableUnitCandidates(
	candidates []workload.WorkloadCandidate,
	entityKeys map[string]struct{},
) ([]workload.WorkloadCandidate, workload.CandidateSelectionReport) {
	report := workload.CandidateSelectionReport{Admitted: len(candidates)}
	if len(entityKeys) == 0 {
		report.Reason = workload.SelectionNoKeys
		return nil, report
	}
	if len(candidates) == 0 {
		report.Reason = workload.SelectionNoAdmittedCandidates
		return nil, report
	}
	filtered := make([]workload.WorkloadCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		for _, key := range candidateIdentityKeys(candidate) {
			if _, ok := entityKeys[strings.ToLower(strings.TrimSpace(key))]; ok {
				filtered = append(filtered, candidate)
				break
			}
		}
	}
	report.Selected = len(filtered)
	if len(filtered) > 0 {
		report.Reason = workload.SelectionKeyMatch
	} else {
		report.Reason = workload.SelectionNoKeyMatch
	}
	return filtered, report
}

// refineCandidateSelectionReason upgrades a no_key_match report to
// foreign_key_expected when none of the intent's key identities intersect
// the scope's repository IDs: the keys reference repositories outside this
// scope, which is legitimate for cross-repo references and must not read as
// a selection mismatch. Reports with any other reason pass through
// unchanged. It is pure data comparison (no I/O, no clock) so logging
// layers can apply it without breaking Ifá's direct-call contract.
func refineCandidateSelectionReason(
	report workload.CandidateSelectionReport,
	intentKeys []string,
	scopeRepoIDs []string,
) workload.CandidateSelectionReason {
	if report.Reason != workload.SelectionNoKeyMatch {
		return report.Reason
	}
	scope := make(map[string]struct{}, len(scopeRepoIDs))
	for _, id := range scopeRepoIDs {
		if id = strings.ToLower(strings.TrimSpace(id)); id != "" {
			scope[id] = struct{}{}
			if alias := normalizedEntityKey(id); alias != "" {
				scope[alias] = struct{}{}
			}
		}
	}
	for _, key := range intentKeys {
		if key = strings.ToLower(strings.TrimSpace(key)); key != "" {
			if _, ok := scope[key]; ok {
				return workload.SelectionNoKeyMatch
			}
			if alias := normalizedEntityKey(key); alias != "" {
				if _, ok := scope[alias]; ok {
					return workload.SelectionNoKeyMatch
				}
			}
		}
	}
	return workload.SelectionForeignKeyExpected
}

// logDeployableUnitCorrelationCompleted emits the single structured
// completion log for one deployable-unit correlation pass, carrying the
// candidate selection counts and reason (Q4) so an operator can distinguish
// a foreign-key zero from a mismatch without reading keys — mirroring
// logWorkloadMaterializationCompleted on the workload-materialization path.
// A nil logger falls back to slog.Default, kept for test wiring only.
func logDeployableUnitCorrelationCompleted(
	ctx context.Context,
	logger *slog.Logger,
	intent reducercontract.Intent,
	selection workload.CandidateSelectionReport,
	edgeRowCount int,
) {
	lg := logger
	if lg == nil {
		lg = slog.Default()
	}
	lg.InfoContext(
		ctx, "deployable unit correlation completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(reducercontract.DomainDeployableUnitCorrelation)),
		slog.String("intent_id", intent.IntentID),
		slog.Any("entity_keys", intent.EntityKeys),
		slog.Int("scope_candidate_count", selection.Admitted),
		slog.Int("selected_candidate_count", selection.Selected),
		slog.String("selection_reason", string(selection.Reason)),
		slog.Int("edge_row_count", edgeRowCount),
	)
}
