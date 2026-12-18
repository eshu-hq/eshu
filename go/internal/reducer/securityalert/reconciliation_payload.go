// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// reconciliationBatchMaxAlerts bounds the number of alert envelopes processed
	// in a single active-evidence / manifest-dependency load batch (#12475).
	reconciliationBatchMaxAlerts = 250
	// reconciliationBatchMaxRepos bounds how many distinct repositories enter a
	// single active-evidence SQL filter when Handle chunks an unpartitioned
	// org-wide intent (#12475).
	reconciliationBatchMaxRepos = 10
)

// parseSecurityAlertTime parses an RFC 3339 timestamp string into a time.Time,
// returning the zero time for an empty or unparseable value. The reducer uses
// the parsed provider updated_at to decide whether owned dependency evidence is
// newer than the provider alert.
func parseSecurityAlertTime(raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

type securityAlertPartitionSpec struct {
	active                bool
	index                 int
	count                 int
	allowedRepositories   map[string]struct{}
	includeUnscopedAlerts bool
}

func parseSecurityAlertPartitionSpec(payload map[string]any) securityAlertPartitionSpec {
	if len(payload) == 0 {
		return securityAlertPartitionSpec{}
	}
	repoIDs := payloadcore.PayloadStrings(payload, "", "partition_repository_ids")
	if len(repoIDs) == 0 {
		return securityAlertPartitionSpec{}
	}
	allowed := make(map[string]struct{}, len(repoIDs))
	for _, repoID := range repoIDs {
		if trimmed := strings.TrimSpace(repoID); trimmed != "" {
			allowed[trimmed] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return securityAlertPartitionSpec{}
	}
	return securityAlertPartitionSpec{
		active:                true,
		index:                 payloadcore.PayloadInt(payload, "partition_index"),
		count:                 payloadcore.PayloadInt(payload, "partition_count"),
		allowedRepositories:   allowed,
		includeUnscopedAlerts: payloadcore.PayloadBool(payload, "include_unscoped_alerts"),
	}
}

// exactSecurityAlertPartitionRepositoryID returns payload["repository_id"]
// when its text form has no leading or trailing whitespace and is neither empty
// nor "<nil>". Missing, blank, and whitespace-padded values return "" so
// partition 0 (include_unscoped_alerts=true) owns them exclusively and non-zero
// partitions match the exact-match expression index
// fact_records_security_alert_repository_lookup_idx ((payload->>'repository_id')).
func exactSecurityAlertPartitionRepositoryID(payload map[string]any) string {
	raw := payload["repository_id"]
	if raw == nil {
		return ""
	}
	rawText := fmt.Sprint(raw)
	trimmed := strings.TrimSpace(rawText)
	if trimmed != rawText {
		return ""
	}
	switch trimmed {
	case "", "<nil>":
		return ""
	default:
		return trimmed
	}
}

func filterEnvelopesForPartition(envelopes []facts.Envelope, spec securityAlertPartitionSpec) []facts.Envelope {
	if !spec.active {
		return envelopes
	}
	filtered := make([]facts.Envelope, 0, len(envelopes))
	for _, envelope := range envelopes {
		switch envelope.FactKind {
		case facts.SecurityAlertRepositoryAlertFactKind:
			repoID := exactSecurityAlertPartitionRepositoryID(envelope.Payload)
			if repoID == "" {
				if spec.includeUnscopedAlerts {
					filtered = append(filtered, envelope)
				}
				continue
			}
			if _, ok := spec.allowedRepositories[repoID]; ok {
				filtered = append(filtered, envelope)
			}
		case chain.PackageRegistryPackageFactKind:
			if spec.includeUnscopedAlerts {
				filtered = append(filtered, envelope)
			}
		default:
			filtered = append(filtered, envelope)
		}
	}
	return filtered
}

func stripForeignActiveSecurityAlerts(
	envelopes []facts.Envelope,
	batchEnvelopes []facts.Envelope,
) []facts.Envelope {
	if len(envelopes) == 0 {
		return envelopes
	}
	allowedRepos := make(map[string]struct{}, len(batchEnvelopes))
	allowUnscoped := false
	for _, envelope := range batchEnvelopes {
		if envelope.FactKind != facts.SecurityAlertRepositoryAlertFactKind {
			continue
		}
		repoID := strings.TrimSpace(payloadcore.PayloadStr(envelope.Payload, "repository_id"))
		if repoID == "" {
			allowUnscoped = true
			continue
		}
		allowedRepos[repoID] = struct{}{}
	}
	kept := make([]facts.Envelope, 0, len(envelopes))
	for _, envelope := range envelopes {
		if envelope.FactKind != facts.SecurityAlertRepositoryAlertFactKind {
			kept = append(kept, envelope)
			continue
		}
		repoID := strings.TrimSpace(payloadcore.PayloadStr(envelope.Payload, "repository_id"))
		if repoID == "" {
			if allowUnscoped {
				kept = append(kept, envelope)
			}
			continue
		}
		if _, ok := allowedRepos[repoID]; ok {
			kept = append(kept, envelope)
		}
	}
	return kept
}

type securityAlertActiveRepoIndex struct {
	byID   map[string][]string
	byName map[string][]string
}

func newSecurityAlertActiveRepoIndex(envelopes []facts.Envelope) securityAlertActiveRepoIndex {
	repos := extractActiveSecurityAlertRepositories(envelopes)
	if len(repos) == 0 {
		return securityAlertActiveRepoIndex{}
	}
	idx := securityAlertActiveRepoIndex{
		byID:   make(map[string][]string, len(repos)),
		byName: make(map[string][]string, len(repos)),
	}
	for _, repo := range repos {
		if id := strings.TrimSpace(repo.RepositoryID); id != "" {
			idx.byID[id] = append(idx.byID[id], repo.RepositoryID)
		}
		if name := normalizeSecurityAlertRepositoryName(repo.RepositoryName); name != "" {
			idx.byName[name] = append(idx.byName[name], repo.RepositoryID)
		}
	}
	return idx
}

func (idx securityAlertActiveRepoIndex) matchingIDs(alertRepoID, alertRepoName string) []string {
	var out []string
	if id := strings.TrimSpace(alertRepoID); id != "" {
		out = append(out, idx.byID[id]...)
	}
	if name := normalizeSecurityAlertRepositoryName(alertRepoName); name != "" {
		out = append(out, idx.byName[name]...)
	}
	return out
}

func splitTriggerEnvelopesIntoBatches(envelopes []facts.Envelope) [][]facts.Envelope {
	var nonAlert []facts.Envelope
	var unscoped []facts.Envelope
	byRepo := make(map[string][]facts.Envelope)
	alertCount := 0
	for _, envelope := range envelopes {
		if envelope.FactKind != facts.SecurityAlertRepositoryAlertFactKind {
			nonAlert = append(nonAlert, envelope)
			continue
		}
		alertCount++
		repoID := strings.TrimSpace(payloadcore.PayloadStr(envelope.Payload, "repository_id"))
		if repoID == "" {
			unscoped = append(unscoped, envelope)
			continue
		}
		byRepo[repoID] = append(byRepo[repoID], envelope)
	}
	if alertCount <= reconciliationBatchMaxAlerts && len(byRepo) <= reconciliationBatchMaxRepos {
		return [][]facts.Envelope{envelopes}
	}

	repoIDs := make([]string, 0, len(byRepo))
	for repoID := range byRepo {
		repoIDs = append(repoIDs, repoID)
	}
	sort.Strings(repoIDs)

	var batches [][]facts.Envelope
	var current []facts.Envelope
	currentRepos := 0
	currentAlerts := 0
	flush := func() {
		if len(current) == 0 {
			return
		}
		batches = append(batches, current)
		current = nil
		currentRepos = 0
		currentAlerts = 0
	}

	for _, repoID := range repoIDs {
		repoAlerts := byRepo[repoID]
		if len(repoAlerts) > reconciliationBatchMaxAlerts {
			flush()
			for start := 0; start < len(repoAlerts); start += reconciliationBatchMaxAlerts {
				end := min(start+reconciliationBatchMaxAlerts, len(repoAlerts))
				chunk := make([]facts.Envelope, end-start)
				copy(chunk, repoAlerts[start:end])
				batches = append(batches, chunk)
			}
			continue
		}
		if currentRepos > 0 &&
			(currentRepos >= reconciliationBatchMaxRepos || currentAlerts+len(repoAlerts) > reconciliationBatchMaxAlerts) {
			flush()
		}
		current = append(current, repoAlerts...)
		currentRepos++
		currentAlerts += len(repoAlerts)
	}
	flush()

	if len(batches) == 0 {
		return [][]facts.Envelope{envelopes}
	}
	if len(nonAlert) > 0 || len(unscoped) > 0 {
		first := make([]facts.Envelope, 0, len(batches[0])+len(nonAlert)+len(unscoped))
		first = append(first, batches[0]...)
		first = append(first, unscoped...)
		first = append(first, nonAlert...)
		batches[0] = first
	}
	return batches
}

func splitReadyDecisions(decisions []SecurityAlertReconciliationDecision) ([]SecurityAlertReconciliationDecision, int) {
	ready := make([]SecurityAlertReconciliationDecision, 0, len(decisions))
	waiting := 0
	for _, decision := range decisions {
		if decisionWaitsOnImpactEvidence(decision) {
			waiting++
			continue
		}
		ready = append(ready, decision)
	}
	return ready, waiting
}

type reconciliationPassTelemetry struct {
	partition        securityAlertPartitionSpec
	triggerLoad      string
	batches          int
	alertsLoaded     int
	alertsAdmitted   int
	decisionsWritten int
	waitingImpact    int
	loadDuration     time.Duration
	matchDuration    time.Duration
	writeDuration    time.Duration
	totalDuration    time.Duration
	outcome          string
}

func (h SecurityAlertReconciliationHandler) logReconciliationProgress(
	ctx context.Context,
	intent reducercontract.Intent,
	stats reconciliationPassTelemetry,
) {
	attrs := []slog.Attr{
		slog.String(telemetry.LogKeyDomain, string(intent.Domain)),
		slog.String(telemetry.LogKeyScopeID, intent.ScopeID),
		slog.String(telemetry.LogKeyGenerationID, intent.GenerationID),
		slog.String("intent_id", intent.IntentID),
		slog.String("outcome", stats.outcome),
		slog.Bool("partitioned", stats.partition.active),
		slog.String("trigger_load", stats.triggerLoad),
		slog.Int("batches", stats.batches),
		slog.Int("alerts_loaded", stats.alertsLoaded),
		slog.Int("alerts_admitted", stats.alertsAdmitted),
		slog.Int("decisions_written", stats.decisionsWritten),
		slog.Int("waiting_impact", stats.waitingImpact),
		slog.Float64("duration_seconds", stats.totalDuration.Seconds()),
		slog.Float64("load_duration_seconds", stats.loadDuration.Seconds()),
		slog.Float64("match_duration_seconds", stats.matchDuration.Seconds()),
		slog.Float64("write_duration_seconds", stats.writeDuration.Seconds()),
	}
	if stats.partition.active {
		attrs = append(attrs,
			slog.Int("partition_index", stats.partition.index),
			slog.Int("partition_count", stats.partition.count),
		)
	}
	h.logger().LogAttrs(ctx, slog.LevelInfo, "security alert reconciliation pass completed", attrs...)
}

func (s reconciliationPassTelemetry) subDurations() map[string]float64 {
	return map[string]float64{
		"load":  s.loadDuration.Seconds(),
		"match": s.matchDuration.Seconds(),
		"write": s.writeDuration.Seconds(),
	}
}

func (s reconciliationPassTelemetry) subSignals(base map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(base)+6)
	for k, v := range base {
		out[k] = v
	}
	out["alerts_loaded"] = float64(s.alertsLoaded)
	out["alerts_admitted"] = float64(s.alertsAdmitted)
	out["decisions_written"] = float64(s.decisionsWritten)
	out["batches"] = float64(s.batches)
	if s.partition.active {
		out["partition_index"] = float64(s.partition.index)
		out["partition_count"] = float64(s.partition.count)
	}
	return out
}

func securityAlertReconciliationFilter(envelopes []facts.Envelope) SecurityAlertReconciliationFactFilter {
	return securityAlertReconciliationFilterWithRepoIndex(envelopes, newSecurityAlertActiveRepoIndex(envelopes))
}

func securityAlertReconciliationFilterWithRepoIndex(
	envelopes []facts.Envelope,
	repoIndex securityAlertActiveRepoIndex,
) SecurityAlertReconciliationFactFilter {
	var repositoryIDs, packageIDs, cveIDs, ghsaIDs []string
	for _, envelope := range envelopes {
		switch envelope.FactKind {
		case facts.SecurityAlertRepositoryAlertFactKind:
			rawRepoID := payloadcore.PayloadStr(envelope.Payload, "repository_id")
			rawRepoName := payloadcore.FirstNonBlank(
				payloadcore.PayloadStr(envelope.Payload, "repository_name"),
				securityAlertRepositoryNameFromID(rawRepoID),
			)
			repositoryIDs = append(repositoryIDs, rawRepoID)
			repositoryIDs = append(repositoryIDs, repoIndex.matchingIDs(rawRepoID, rawRepoName)...)
			rawPkg := payloadcore.PayloadStr(envelope.Payload, "package_id")
			packageIDs = append(packageIDs, rawPkg, canonicalSecurityAlertPackageID(rawPkg))
			cveIDs = append(cveIDs, payloadcore.PayloadStrings(envelope.Payload, "cve_id", "cve_ids")...)
			ghsaIDs = append(ghsaIDs, payloadcore.PayloadStrings(envelope.Payload, "ghsa_id", "ghsa_ids")...)
		case chain.PackageRegistryPackageFactKind:
			rawPkg := payloadcore.FirstNonBlank(
				payloadcore.PayloadStr(envelope.Payload, "package_id"),
				envelope.ScopeID,
			)
			packageIDs = append(packageIDs, rawPkg, canonicalSecurityAlertPackageID(rawPkg))
		}
	}
	return SecurityAlertReconciliationFactFilter{
		RepositoryIDs: payloadcore.UniqueSortedStrings(repositoryIDs),
		PackageIDs:    payloadcore.UniqueSortedStrings(packageIDs),
		CVEIDs:        payloadcore.UniqueSortedStrings(cveIDs),
		GHSAIDs:       payloadcore.UniqueSortedStrings(ghsaIDs),
	}
}

func extractActiveSecurityAlertRepositories(envelopes []facts.Envelope) []SecurityAlertConsumption {
	var repos []SecurityAlertConsumption
	for _, envelope := range envelopes {
		if envelope.FactKind != factload.FactKindRepository || envelope.IsTombstone {
			continue
		}
		repoID := payloadcore.FirstNonBlank(
			payloadcore.PayloadStr(envelope.Payload, "graph_id"),
			payloadcore.PayloadStr(envelope.Payload, "repo_id"),
			payloadcore.PayloadStr(envelope.Payload, "repository_id"),
			payloadcore.RepositoryIDFromReducerScope(envelope.ScopeID),
		)
		if repoID == "" {
			continue
		}
		seenNames := make(map[string]struct{}, 4)
		for _, field := range []string{"name", "repo_slug", "repo_name", "full_name"} {
			candidate := strings.TrimSpace(payloadcore.PayloadStr(envelope.Payload, field))
			if candidate == "" {
				continue
			}
			key := strings.ToLower(candidate)
			if _, ok := seenNames[key]; ok {
				continue
			}
			seenNames[key] = struct{}{}
			repos = append(repos, SecurityAlertConsumption{
				RepositoryID:   repoID,
				RepositoryName: candidate,
			})
		}
		if len(seenNames) == 0 {
			repos = append(repos, SecurityAlertConsumption{
				RepositoryID: repoID,
			})
		}
	}
	return repos
}

func securityAlertManifestDependencyFilter(envelopes []facts.Envelope) ([]string, []string) {
	alerts := ExtractProviderSecurityAlerts(envelopes)
	if len(alerts) == 0 {
		return nil, nil
	}
	var ecosystems []string
	var packageNames []string
	for _, alert := range alerts {
		ecosystems = append(ecosystems, alert.Ecosystem)
		packageNames = append(packageNames, SecurityAlertPackageNameCandidates(alert)...)
	}
	return payloadcore.UniqueSortedStrings(ecosystems), payloadcore.UniqueSortedStrings(packageNames)
}

func dedupeSecurityAlertReconciliationEnvelopes(envelopes []facts.Envelope) []facts.Envelope {
	if len(envelopes) < 2 {
		return envelopes
	}
	seen := make(map[string]struct{}, len(envelopes))
	out := make([]facts.Envelope, 0, len(envelopes))
	for _, envelope := range envelopes {
		key := strings.TrimSpace(envelope.FactID)
		if key == "" {
			key = strings.Join([]string{
				envelope.ScopeID,
				envelope.GenerationID,
				envelope.FactKind,
			}, "\x00")
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, envelope)
	}
	return out
}

func securityAlertHasPackageSourceRepositoryFact(envelopes []facts.Envelope) bool {
	for _, envelope := range envelopes {
		if envelope.FactKind == factload.FactKindRepository {
			return true
		}
	}
	return false
}
