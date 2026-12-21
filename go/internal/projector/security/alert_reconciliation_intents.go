// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
)

const (
	// SecurityAlertReconciliationMaxAlertsPerPartition bounds the target alert
	// volume packed into one partitioned org-wide security_alert_reconciliation
	// intent (#12475). A single repository exceeding this threshold gets its own
	// dedicated partition rather than splitting one repository across intents;
	// the reducer handler further chunks large repositories internally.
	SecurityAlertReconciliationMaxAlertsPerPartition = 250

	// SecurityAlertReconciliationMaxRepositoriesPerPartition caps how many
	// distinct repositories share one partitioned org-wide
	// security_alert_reconciliation intent (#12475), bounding SQL filter width
	// and per-pass latency.
	SecurityAlertReconciliationMaxRepositoriesPerPartition = 10

	// SecurityAlertReconciliationPartitionEntityKeyMarker separates the base
	// scope entity key from the deterministic partition digest. Both the
	// projector and the queue's conflict-key classifier read this marker so
	// partitioned org-wide intents isolate from the coarse (scope, scopeID)
	// fence shared with supply_chain_impact while unpartitioned single-repo
	// intents keep it.
	SecurityAlertReconciliationPartitionEntityKeyMarker = ":part:"
)

// securityAlertReconciliationCandidateFactKinds are the fact kinds
// securityAlertReconciliationTriggerFact accepts. The Code Scanning, Secret
// Scanning (#12257), and Scanning Coverage (#13065) kinds trigger the domain
// so its scanning-alert read-model projection runs; they never join a
// partition's repository buckets, so a partitioned generation projects them
// once, in partition 0.
var securityAlertReconciliationCandidateFactKinds = []string{
	facts.SecurityAlertRepositoryAlertFactKind, chain.PackageRegistryPackageFactKind,
	facts.SecurityAlertCodeScanningAlertFactKind, facts.SecurityAlertSecretScanningAlertFactKind,
	facts.SecurityAlertScanningCoverageFactKind,
}

// BuildSecurityAlertReconciliationReducerIntent builds the single
// scope-generation work item that reconciles provider alerts with package
// registry identities. Callers that want org-wide multi-repository generations
// split into bounded deterministic partitions should call
// BuildSecurityAlertReconciliationReducerIntents.
func BuildSecurityAlertReconciliationReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstAcrossKinds(securityAlertReconciliationTriggerFact, securityAlertReconciliationCandidateFactKinds...)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainSecurityAlertReconciliation,
		EntityKey:    "security_alert_reconciliation:" + scopeID,
		Reason:       securityAlertReconciliationReason(envelope),
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}

type alertRepoPartitionBucket struct {
	repoID      string
	alertCount  int
	anchorFact  facts.Envelope
	anchorOrder int
}

type alertReconciliationPartition struct {
	repoIDs     []string
	alertCount  int
	anchorFact  facts.Envelope
	anchorOrder int
}

// BuildSecurityAlertReconciliationReducerIntents builds one or more
// security_alert_reconciliation reducer intents for a scope generation
// (#12475).
//
// Single-repository scopes, package-registry scopes, and small multi-repository
// generations (at most SecurityAlertReconciliationMaxRepositoriesPerPartition
// repositories and at most SecurityAlertReconciliationMaxAlertsPerPartition
// alerts) emit the single unpartitioned intent from
// BuildSecurityAlertReconciliationReducerIntent so existing single-repo
// contracts stay byte-identical.
//
// Large multi-repository org-wide generations split deterministically by
// sorted repository_id into bounded partitions, each carrying a hashed :part:
// EntityKey (never raw repository names) and a partition_repository_ids
// payload. Any malformed alert missing repository_id (and any package-registry
// fact present in the same generation) is assigned solely to partition 0 via
// include_unscoped_alerts=true so quarantine never drops or double-counts it.
func BuildSecurityAlertReconciliationReducerIntents(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
) []projectorintent.ReducerIntent {
	scopeID := scopeValue.ScopeID
	generationID := generation.GenerationID
	single, ok := BuildSecurityAlertReconciliationReducerIntent(scopeID, generationID, lookup)
	if !ok {
		if retirement, ok := buildSecurityAlertRetirementReducerIntent(scopeValue, generation); ok {
			return []projectorintent.ReducerIntent{retirement}
		}
		return nil
	}

	buckets := make(map[string]*alertRepoPartitionBucket)
	totalAlerts := 0
	order := 0
	lookup.ForEachOfKind(facts.SecurityAlertRepositoryAlertFactKind, func(envelope facts.Envelope) bool {
		totalAlerts++
		order++
		repoID := securityAlertEnvelopeRepositoryID(envelope)
		if repoID == "" {
			return true
		}
		bucket, exists := buckets[repoID]
		if !exists {
			buckets[repoID] = &alertRepoPartitionBucket{
				repoID:      repoID,
				alertCount:  1,
				anchorFact:  envelope,
				anchorOrder: order,
			}
			return true
		}
		bucket.alertCount++
		return true
	})

	if len(buckets) <= SecurityAlertReconciliationMaxRepositoriesPerPartition &&
		totalAlerts <= SecurityAlertReconciliationMaxAlertsPerPartition {
		return []projectorintent.ReducerIntent{single}
	}

	repoIDs := make([]string, 0, len(buckets))
	for repoID := range buckets {
		repoIDs = append(repoIDs, repoID)
	}
	sort.Strings(repoIDs)

	var partitions []alertReconciliationPartition
	var current alertReconciliationPartition
	flush := func() {
		if len(current.repoIDs) == 0 {
			return
		}
		partitions = append(partitions, current)
		current = alertReconciliationPartition{}
	}

	for _, repoID := range repoIDs {
		bucket := buckets[repoID]
		if len(current.repoIDs) > 0 &&
			(len(current.repoIDs) >= SecurityAlertReconciliationMaxRepositoriesPerPartition ||
				current.alertCount+bucket.alertCount > SecurityAlertReconciliationMaxAlertsPerPartition) {
			flush()
		}
		if len(current.repoIDs) == 0 || bucket.anchorOrder < current.anchorOrder {
			current.anchorFact = bucket.anchorFact
			current.anchorOrder = bucket.anchorOrder
		}
		current.repoIDs = append(current.repoIDs, repoID)
		current.alertCount += bucket.alertCount
	}
	flush()

	if len(partitions) <= 1 {
		return []projectorintent.ReducerIntent{single}
	}

	intents := make([]projectorintent.ReducerIntent, 0, len(partitions))
	for idx, part := range partitions {
		intents = append(intents, projectorintent.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainSecurityAlertReconciliation,
			EntityKey:    "security_alert_reconciliation:" + scopeID + SecurityAlertReconciliationPartitionEntityKeyMarker + securityAlertPartitionDigest(part.repoIDs),
			Reason:       securityAlertReconciliationReason(part.anchorFact),
			FactID:       part.anchorFact.FactID,
			SourceSystem: projectorintent.SourceSystem(part.anchorFact),
			Payload: map[string]any{
				"partition_index":          idx,
				"partition_count":          len(partitions),
				"partition_repository_ids": part.repoIDs,
				"partition_alert_count":    part.alertCount,
				"include_unscoped_alerts":  idx == 0,
			},
		})
	}
	return intents
}

// securityAlertEnvelopeRepositoryID returns the canonical repository_id text
// for partition bucketing. Missing, nil, blank, literal "<nil>", and
// whitespace-padded values return "" so they stay owned solely by partition 0
// (include_unscoped_alerts=true), keeping non-zero partitions aligned with the
// exact-match expression index fact_records_security_alert_repository_lookup_idx
// ((payload->>'repository_id')).
func securityAlertEnvelopeRepositoryID(envelope facts.Envelope) string {
	if len(envelope.Payload) == 0 {
		return ""
	}
	raw := envelope.Payload["repository_id"]
	if raw == nil {
		return ""
	}
	rawText := fmt.Sprint(raw)
	value := strings.TrimSpace(rawText)
	if value != rawText {
		return ""
	}
	switch value {
	case "", "<nil>":
		return ""
	default:
		return value
	}
}

func securityAlertPartitionDigest(repoIDs []string) string {
	hash := sha256.New()
	var frame [8]byte
	for _, repoID := range repoIDs {
		binary.BigEndian.PutUint64(frame[:], uint64(len(repoID)))
		_, _ = hash.Write(frame[:])
		_, _ = hash.Write([]byte(repoID))
	}
	return hex.EncodeToString(hash.Sum(nil))[:16]
}

func securityAlertReconciliationTriggerFact(envelope facts.Envelope) bool {
	switch envelope.FactKind {
	case facts.SecurityAlertRepositoryAlertFactKind,
		chain.PackageRegistryPackageFactKind,
		facts.SecurityAlertCodeScanningAlertFactKind,
		facts.SecurityAlertSecretScanningAlertFactKind,
		facts.SecurityAlertScanningCoverageFactKind:
		return true
	default:
		return false
	}
}

func securityAlertReconciliationReason(envelope facts.Envelope) string {
	switch envelope.FactKind {
	case chain.PackageRegistryPackageFactKind:
		return "package registry identity observed"
	case facts.SecurityAlertCodeScanningAlertFactKind,
		facts.SecurityAlertSecretScanningAlertFactKind,
		facts.SecurityAlertScanningCoverageFactKind:
		return "provider scanning alert evidence observed"
	}
	return "provider security alert evidence observed"
}

// buildSecurityAlertRetirementReducerIntent emits one unpartitioned
// security_alert_reconciliation intent when an empty security_alert generation
// carries shard.RetirementFreshnessHint (#9071), so the reducer purges stale
// scanning-alert read-model rows under the active-generation retirement fence.
func buildSecurityAlertRetirementReducerIntent(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
) (projectorintent.ReducerIntent, bool) {
	if scopeValue.CollectorKind != scope.CollectorSecurityAlert {
		return projectorintent.ReducerIntent{}, false
	}
	if strings.TrimSpace(generation.FreshnessHint) != shard.RetirementFreshnessHint {
		return projectorintent.ReducerIntent{}, false
	}
	scopeID := strings.TrimSpace(scopeValue.ScopeID)
	generationID := strings.TrimSpace(generation.GenerationID)
	if scopeID == "" || generationID == "" {
		return projectorintent.ReducerIntent{}, false
	}
	sourceSystem := strings.TrimSpace(scopeValue.SourceSystem)
	if sourceSystem == "" {
		sourceSystem = string(scope.CollectorSecurityAlert)
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainSecurityAlertReconciliation,
		EntityKey:    "security_alert_reconciliation:" + scopeID,
		Reason:       "security alert scope retirement observed",
		FactID:       "",
		SourceSystem: sourceSystem,
		Payload:      map[string]any{reducercontract.PayloadKeyScopeRetirement: true},
	}, true
}
