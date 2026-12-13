// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"net/http"
	"sort"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/semantic"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
)

const semanticExtractionStatusCapability = "semantic_extraction.status"

// semanticExtractionStatusReadFailedMessage is the fixed body of a failed
// status snapshot read on GET /api/v0/status/semantic-extraction (#7674).
const semanticExtractionStatusReadFailedMessage = "semantic extraction status read failed"

// semanticExtractionListLimit caps every list on the semantic extraction
// status read model that grows with operator configuration or observed
// data: provider_profiles, queue.source_class_counts,
// queue.failure_class_counts, queue.provider_profile_counts,
// budget.decision_counts, and audit.actor_class_counts. A capped list sets a
// sibling <list>_truncated boolean; lists at or under the cap are unchanged.
const semanticExtractionListLimit = 100

// capSemanticExtractionList bounds rows to semanticExtractionListLimit and
// reports whether it dropped any. With a count function it keeps the rows
// with the highest counts and restores their original order, so the kept set
// is the most significant and the order stays deterministic; without one it
// keeps the first rows in input order.
func capSemanticExtractionList[T any](rows []T, count func(T) int) ([]T, bool) {
	if len(rows) <= semanticExtractionListLimit {
		return rows, false
	}
	if count == nil {
		return rows[:semanticExtractionListLimit], true
	}
	order := make([]int, len(rows))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return count(rows[order[a]]) > count(rows[order[b]])
	})
	keep := order[:semanticExtractionListLimit]
	sort.Ints(keep)
	out := make([]T, 0, semanticExtractionListLimit)
	for _, idx := range keep {
		out = append(out, rows[idx])
	}
	return out, true
}

// setCappedSemanticCounts stores the capped list under key and its
// <key>_truncated flag when the cap dropped rows.
func setCappedSemanticCounts[T any](
	out map[string]any,
	key string,
	rows []T,
	count func(T) int,
	toMaps func([]T) []map[string]any,
) {
	kept, truncated := capSemanticExtractionList(rows, count)
	out[key] = toMaps(kept)
	if truncated {
		out[key+"_truncated"] = true
	}
}

func namedCountValue(row shared.NamedCount) int { return row.Count }

func (h *StatusHandler) profile() QueryProfile {
	if h == nil || h.Profile == "" {
		return ProfileProduction
	}
	return h.Profile
}

func (h *StatusHandler) getSemanticExtractionStatus(w http.ResponseWriter, r *http.Request) {
	semanticStatus := semantic.ExtractionStatus{}
	if h != nil && h.StatusReader != nil {
		loaded, err := status.LoadSemanticExtractionStatus(r.Context(), h.StatusReader, time.Now())
		if err != nil {
			writeReadFailure(w, r, err, semanticExtractionStatusCapability, semanticExtractionStatusReadFailedMessage)
			return
		}
		semanticStatus = loaded
	}
	WriteSuccess(
		w,
		r,
		http.StatusOK,
		semanticExtractionStatusToMap(semanticStatus),
		semanticExtractionStatusTruth(h.profile(), semanticStatus),
	)
}

func semanticExtractionStatusToMap(snapshot semantic.ExtractionStatus) map[string]any {
	statusJSON := statusJSONFromSemanticExtraction(snapshot)
	result := map[string]any{
		"state":                                 statusJSON.State,
		"reason":                                statusJSON.Reason,
		"provider_configured":                   statusJSON.ProviderConfigured,
		"documentation_observations_enabled":    statusJSON.DocumentationObservationsEnabled,
		"code_hints_enabled":                    statusJSON.CodeHintsEnabled,
		"deterministic_paths_affected":          statusJSON.DeterministicPathsAffected,
		"supported_states":                      statusJSON.SupportedStates,
		"supported_provider_profile_states":     statusJSON.SupportedProviderProfileStates,
		"deterministic_documentation_unblocked": !statusJSON.DeterministicPathsAffected,
	}
	if len(statusJSON.ProviderProfiles) > 0 {
		result["provider_profiles"] = statusJSON.ProviderProfiles
		if statusJSON.ProviderProfilesTruncated {
			result["provider_profiles_truncated"] = true
		}
	}
	if statusJSON.Queue != nil {
		result["queue"] = statusJSON.Queue
	}
	if statusJSON.Budget != nil {
		result["budget"] = statusJSON.Budget
	}
	if statusJSON.Audit != nil {
		result["audit"] = statusJSON.Audit
	}
	if statusJSON.Detail != "" {
		result["detail"] = statusJSON.Detail
	}
	if statusJSON.UpdatedAt != "" {
		result["updated_at"] = statusJSON.UpdatedAt
	}
	return result
}

func statusJSONFromSemanticExtraction(snapshot semantic.ExtractionStatus) semanticExtractionStatusView {
	normalized := status.BuildReport(status.RawSnapshot{SemanticExtraction: snapshot}, status.DefaultOptions()).SemanticExtraction
	view := semanticExtractionStatusView{
		State:                            normalized.State,
		Reason:                           normalized.Reason,
		Detail:                           normalized.Detail,
		ProviderConfigured:               normalized.ProviderConfigured,
		DocumentationObservationsEnabled: normalized.DocumentationObservationsEnabled,
		CodeHintsEnabled:                 normalized.CodeHintsEnabled,
		DeterministicPathsAffected:       normalized.DeterministicPathsAffected,
		SupportedStates:                  semantic.ExtractionSupportedStates(),
		SupportedProviderProfileStates:   semantic.ProviderProfileSupportedStates(),
	}
	view.ProviderProfiles, view.ProviderProfilesTruncated = semanticProviderProfilesToMaps(normalized.ProviderProfiles)
	if semanticExtractionQueueHasValues(normalized.Queue) {
		view.Queue = semanticExtractionQueueToMap(normalized.Queue)
	}
	if semanticExtractionBudgetHasValues(normalized.Budget) {
		view.Budget = semanticExtractionBudgetToMap(normalized.Budget)
	}
	if semanticExtractionAuditHasValues(normalized.Audit) {
		view.Audit = semanticExtractionAuditToMap(normalized.Audit)
	}
	if !normalized.UpdatedAt.IsZero() {
		view.UpdatedAt = normalized.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return view
}

type semanticExtractionStatusView struct {
	State                            string
	Reason                           string
	Detail                           string
	ProviderConfigured               bool
	DocumentationObservationsEnabled bool
	CodeHintsEnabled                 bool
	DeterministicPathsAffected       bool
	UpdatedAt                        string
	ProviderProfiles                 []map[string]any
	ProviderProfilesTruncated        bool
	Queue                            map[string]any
	Budget                           map[string]any
	Audit                            map[string]any
	SupportedStates                  []string
	SupportedProviderProfileStates   []string
}

func semanticProviderProfilesToMaps(profiles []semantic.ProviderProfileStatus) ([]map[string]any, bool) {
	if len(profiles) == 0 {
		return nil, false
	}
	profiles, truncated := capSemanticExtractionList(profiles, nil)
	rows := make([]map[string]any, 0, len(profiles))
	for _, profile := range profiles {
		row := map[string]any{
			"profile_id":               profile.ProfileID,
			"provider_kind":            profile.ProviderKind,
			"credential_source_kind":   profile.CredentialSourceKind,
			"credential_configured":    profile.CredentialConfigured,
			"source_classes":           profile.SourceClasses,
			"source_policy_configured": profile.SourcePolicyConfigured,
			"state":                    profile.State,
			"reason":                   profile.Reason,
		}
		if profile.DisplayName != "" {
			row["display_name"] = profile.DisplayName
		}
		if profile.ModelID != "" {
			row["model_id"] = profile.ModelID
		}
		if profile.EmbeddingDimensions > 0 {
			row["embedding_dimensions"] = profile.EmbeddingDimensions
		}
		if profile.EndpointProfileID != "" {
			row["endpoint_profile_id"] = profile.EndpointProfileID
		}
		if !profile.UpdatedAt.IsZero() {
			row["updated_at"] = profile.UpdatedAt.UTC().Format(time.RFC3339)
		}
		rows = append(rows, row)
	}
	return rows, truncated
}

func semanticExtractionQueueHasValues(snapshot semantic.ExtractionQueueSnapshot) bool {
	return snapshot.Total > 0 || len(snapshot.StatusCounts) > 0 ||
		len(snapshot.ProviderProfileCounts) > 0
}

func semanticExtractionQueueToMap(snapshot semantic.ExtractionQueueSnapshot) map[string]any {
	out := map[string]any{
		"total":                snapshot.Total,
		"pending":              snapshot.Pending,
		"claimed":              snapshot.Claimed,
		"retrying":             snapshot.Retrying,
		"succeeded":            snapshot.Succeeded,
		"dead_letter":          snapshot.DeadLetter,
		"skipped":              snapshot.Skipped,
		"no_provider":          snapshot.NoProvider,
		"policy_denied":        snapshot.PolicyDenied,
		"budget_exhausted":     snapshot.BudgetExhausted,
		"unsafe":               snapshot.Unsafe,
		"provider_unavailable": snapshot.ProviderUnavailable,
		"unchanged":            snapshot.Unchanged,
		"stale":                snapshot.Stale,
	}
	if len(snapshot.StatusCounts) > 0 {
		out["status_counts"] = namedCountsToMaps(snapshot.StatusCounts)
	}
	if len(snapshot.SourceClassCounts) > 0 {
		setCappedSemanticCounts(out, "source_class_counts", snapshot.SourceClassCounts, namedCountValue, namedCountsToMaps)
	}
	if len(snapshot.FailureClassCounts) > 0 {
		setCappedSemanticCounts(out, "failure_class_counts", snapshot.FailureClassCounts, namedCountValue, namedCountsToMaps)
	}
	if len(snapshot.ProviderProfileCounts) > 0 {
		setCappedSemanticCounts(
			out,
			"provider_profile_counts",
			snapshot.ProviderProfileCounts,
			func(row semantic.ExtractionProviderProfileQueueCount) int { return row.Count },
			semanticProviderProfileQueueCountsToMaps,
		)
	}
	if len(snapshot.PolicyDecisionCounts) > 0 {
		out["policy_decision_counts"] = semanticDecisionCountsToMaps(snapshot.PolicyDecisionCounts)
	}
	if len(snapshot.GuardDecisionCounts) > 0 {
		out["guard_decision_counts"] = semanticDecisionCountsToMaps(snapshot.GuardDecisionCounts)
	}
	if !snapshot.UpdatedAt.IsZero() {
		out["updated_at"] = snapshot.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return out
}

func semanticExtractionBudgetHasValues(snapshot semantic.ExtractionBudgetSnapshot) bool {
	return snapshot.EstimatedInputTokens > 0 || snapshot.EstimatedOutputTokens > 0 ||
		snapshot.EstimatedCostMicros > 0 || snapshot.ActualInputTokens > 0 ||
		snapshot.ActualOutputTokens > 0 || snapshot.ActualCostMicros > 0 ||
		snapshot.RemainingTokens > 0 || snapshot.RemainingCostMicros > 0 ||
		snapshot.Exhausted > 0 || len(snapshot.DecisionCounts) > 0
}

func semanticExtractionBudgetToMap(snapshot semantic.ExtractionBudgetSnapshot) map[string]any {
	out := map[string]any{
		"estimated_input_tokens":  snapshot.EstimatedInputTokens,
		"estimated_output_tokens": snapshot.EstimatedOutputTokens,
		"estimated_cost_micros":   snapshot.EstimatedCostMicros,
		"actual_input_tokens":     snapshot.ActualInputTokens,
		"actual_output_tokens":    snapshot.ActualOutputTokens,
		"actual_cost_micros":      snapshot.ActualCostMicros,
		"remaining_tokens":        snapshot.RemainingTokens,
		"remaining_cost_micros":   snapshot.RemainingCostMicros,
		"exhausted":               snapshot.Exhausted,
	}
	if len(snapshot.DecisionCounts) > 0 {
		setCappedSemanticCounts(
			out,
			"decision_counts",
			snapshot.DecisionCounts,
			func(row semantic.ExtractionBudgetDecisionCount) int { return row.Count },
			semanticBudgetDecisionCountsToMaps,
		)
	}
	return out
}

func semanticExtractionAuditHasValues(snapshot semantic.ExtractionAuditSnapshot) bool {
	return len(snapshot.ActorClassCounts) > 0 || len(snapshot.ACLStateCounts) > 0 ||
		!snapshot.LastProcessedAt.IsZero()
}

func semanticExtractionAuditToMap(snapshot semantic.ExtractionAuditSnapshot) map[string]any {
	out := map[string]any{}
	if len(snapshot.ActorClassCounts) > 0 {
		setCappedSemanticCounts(out, "actor_class_counts", snapshot.ActorClassCounts, namedCountValue, namedCountsToMaps)
	}
	if len(snapshot.ACLStateCounts) > 0 {
		out["acl_state_counts"] = namedCountsToMaps(snapshot.ACLStateCounts)
	}
	if !snapshot.LastProcessedAt.IsZero() {
		out["last_processed_at"] = snapshot.LastProcessedAt.UTC().Format(time.RFC3339)
	}
	return out
}

func namedCountsToMaps(rows []shared.NamedCount) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{"name": row.Name, "count": row.Count})
	}
	return out
}

func semanticProviderProfileQueueCountsToMaps(
	rows []semantic.ExtractionProviderProfileQueueCount,
) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"provider_kind":          row.ProviderKind,
			"provider_profile_id":    row.ProviderProfileID,
			"provider_profile_class": row.ProviderProfileClass,
			"count":                  row.Count,
		})
	}
	return out
}

func semanticDecisionCountsToMaps(rows []semantic.ExtractionDecisionCount) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"state":  row.State,
			"reason": row.Reason,
			"count":  row.Count,
		})
	}
	return out
}

func semanticBudgetDecisionCountsToMaps(
	rows []semantic.ExtractionBudgetDecisionCount,
) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"state":       row.State,
			"reason":      row.Reason,
			"budget_unit": row.BudgetUnit,
			"count":       row.Count,
		})
	}
	return out
}

func semanticExtractionStatusTruth(profile QueryProfile, snapshot semantic.ExtractionStatus) *TruthEnvelope {
	view := statusJSONFromSemanticExtraction(snapshot)
	truth := BuildTruthEnvelope(
		profile,
		semanticExtractionStatusCapability,
		TruthBasisHybrid,
		view.Detail,
	)
	if view.State != semantic.ExtractionAvailable {
		truth.Level = TruthLevelFallback
		truth.Freshness = TruthFreshness{
			State:  FreshnessUnavailable,
			Detail: view.Reason,
		}
	}
	return truth
}
