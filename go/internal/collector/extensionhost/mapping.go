// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"maps"
	"slices"
	"strings"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/envelope"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const (
	snapshotFreshnessHintPrefix = "snapshot:v1:"
	snapshotFreshnessHashDomain = "extensionhost.snapshot.freshness.v1"
)

// collectedGeneration maps one SDK result to the generation the core commits.
// sourceCommitSHA is the commit the host delivered on the claim, empty for every
// scope with no derived target, whose generation stays as it was.
func (s *Source) collectedGeneration(
	item workflow.WorkItem,
	result sdkcollector.Result,
	envelopes []facts.Envelope,
	sourceCommitSHA string,
) collector.CollectedGeneration {
	ingestedAt := s.clock().UTC()
	if ingestedAt.Before(result.Generation.ObservedAt) {
		ingestedAt = result.Generation.ObservedAt.UTC()
	}
	scopeKind := EffectiveExtensionScopeKind(s.scopeKind, item.CollectorKind, item.ScopeID)
	scopeValue := scope.IngestionScope{
		ScopeID:       item.ScopeID,
		SourceSystem:  item.SourceSystem,
		ScopeKind:     scopeKind,
		CollectorKind: item.CollectorKind,
		PartitionKey:  partitionKey(item),
		Metadata: map[string]string{
			"component_id": s.manifest.Metadata.ID,
			"instance_id":  s.collectorInstanceID,
		},
	}
	generation := scope.ScopeGeneration{
		GenerationID: result.Generation.ID,
		ScopeID:      item.ScopeID,
		ObservedAt:   result.Generation.ObservedAt.UTC(),
		IngestedAt:   ingestedAt,
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKindSnapshot,
		FreshnessHint: EffectiveExtensionFreshnessHint(
			result.Generation.FreshnessHint,
			s.manifest.Metadata.ID,
			s.manifest.Metadata.Version,
			envelopes,
		),
		// The host owns this value, not the component: the SDK result has no
		// commit field, and the commit-skew fence compares against it.
		SourceCommitSHA: sourceCommitSHA,
		// Forward the extension's attestation: only an explicitly
		// attested generation bypasses the store's successor-emptiness
		// backstop.
		TrustedDeletion: result.Generation.TrustedDeletion,
	}
	collected := collector.FactsFromSlice(scopeValue, generation, envelopes)
	// Arm the rolling NVD window cursor writer from the satellite-stamped
	// advance verdict (eshu-hq/eshu#9877 Path A). No verdict or a hold
	// verdict arms nothing: the generation still commits, the cursor holds.
	if writer := s.armNVDWindowCursorWriter(item, result.Generation.ObservedAt, envelopes); writer != nil {
		collected.StateWriter = writer
	}
	return collected
}

func (s *Source) envelopesForResult(item workflow.WorkItem, result sdkcollector.Result) []facts.Envelope {
	envelopes := make([]facts.Envelope, 0, len(result.Facts))
	seen := make(map[string]struct{}, len(result.Facts))
	for _, fact := range result.Facts {
		key := fact.Kind + "\x00" + fact.StableKey
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		envelopes = append(envelopes, factenvelope.InternalFromSDKFact(fact, factenvelope.InternalEnvelopeOptions{
			ComponentID:   s.manifest.Metadata.ID,
			ScopeID:       item.ScopeID,
			GenerationID:  item.GenerationID,
			CollectorKind: string(item.CollectorKind),
			FencingToken:  item.CurrentFencingToken,
		}))
	}
	return envelopes
}

func partitionKey(item workflow.WorkItem) string {
	if strings.TrimSpace(item.FairnessKey) != "" {
		return item.FairnessKey
	}
	return item.SourceSystem + ":" + item.ScopeID
}

// EffectiveExtensionScopeKind returns the scope kind recorded for an extension run, promoting state snapshot IDs for terraform-state collectors.
func EffectiveExtensionScopeKind(
	defaultKind scope.ScopeKind,
	collectorKind scope.CollectorKind,
	scopeID string,
) scope.ScopeKind {
	if collectorKind == scope.CollectorTerraformState && strings.HasPrefix(strings.TrimSpace(scopeID), "state_snapshot:") {
		return scope.KindStateSnapshot
	}
	return defaultKind
}

func cloneConfig(input map[string]any) map[string]any {
	if len(input) == 0 {
		return nil
	}
	return maps.Clone(input)
}

type snapshotFreshnessFact struct {
	factKind      string
	stableFactKey string
	isTombstone   bool
	payload       []byte
}

// IsGenericSnapshotFreshnessHint reports whether rawHint is the generic "snapshot" placeholder.
func IsGenericSnapshotFreshnessHint(rawHint string) bool {
	return strings.EqualFold(strings.TrimSpace(rawHint), string(scope.TriggerKindSnapshot))
}

// EffectiveExtensionFreshnessHint resolves the FreshnessHint stamped on an
// extension-collected ScopeGeneration. Real source hints (empty string or an
// explicit ETag, cursor, or revision) pass through trimmed verbatim. When an
// extension emits the generic placeholder "snapshot" (case-insensitive), the
// host derives a deterministic SHA-256 fingerprint ("snapshot:v1:<hex>") over
// component identity, component version, and the sorted emitted fact tuples
// (fact_kind, stable_fact_key, is_tombstone, canonical JSON payload), omitting
// volatile generation IDs, timestamps, and fact IDs. Two identical consecutive
// runs of the same component therefore still match as unchanged, while a fact
// set change or component handoff yields a distinct hint and commits (#12159).
func EffectiveExtensionFreshnessHint(
	rawHint string,
	componentID string,
	componentVersion string,
	envelopes []facts.Envelope,
) string {
	trimmed := strings.TrimSpace(rawHint)
	if !IsGenericSnapshotFreshnessHint(trimmed) {
		return trimmed
	}

	entries := make([]snapshotFreshnessFact, len(envelopes))
	for i, env := range envelopes {
		entries[i] = snapshotFreshnessFact{
			factKind:      env.FactKind,
			stableFactKey: env.StableFactKey,
			isTombstone:   env.IsTombstone,
			payload:       canonicalSnapshotPayload(env.Payload),
		}
	}
	slices.SortFunc(entries, compareSnapshotFreshnessFact)

	hasher := sha256.New()
	writeHashString(hasher, snapshotFreshnessHashDomain)
	writeHashString(hasher, strings.TrimSpace(componentID))
	writeHashString(hasher, strings.TrimSpace(componentVersion))
	var countBuf [8]byte
	binary.BigEndian.PutUint64(countBuf[:], uint64(len(entries)))
	_, _ = hasher.Write(countBuf[:])
	for _, entry := range entries {
		writeHashString(hasher, entry.factKind)
		writeHashString(hasher, entry.stableFactKey)
		if entry.isTombstone {
			_, _ = hasher.Write([]byte{1})
		} else {
			_, _ = hasher.Write([]byte{0})
		}
		writeHashBytes(hasher, entry.payload)
	}
	return snapshotFreshnessHintPrefix + hex.EncodeToString(hasher.Sum(nil))
}

func compareSnapshotFreshnessFact(a, b snapshotFreshnessFact) int {
	if c := cmp.Compare(a.factKind, b.factKind); c != 0 {
		return c
	}
	if c := cmp.Compare(a.stableFactKey, b.stableFactKey); c != 0 {
		return c
	}
	if a.isTombstone != b.isTombstone {
		if !a.isTombstone {
			return -1
		}
		return 1
	}
	return bytes.Compare(a.payload, b.payload)
}

func canonicalSnapshotPayload(payload map[string]any) []byte {
	if len(payload) == 0 {
		return []byte("{}")
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Appendf(nil, "%#v", payload)
	}
	return encoded
}

func writeHashString(hasher hash.Hash, value string) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(value)))
	_, _ = hasher.Write(length[:])
	_, _ = hasher.Write([]byte(value))
}

func writeHashBytes(hasher hash.Hash, value []byte) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(value)))
	_, _ = hasher.Write(length[:])
	_, _ = hasher.Write(value)
}

// FreshnessEnvelopesFromSDKFacts builds the deduplicated fact tuples that
// EffectiveExtensionFreshnessHint fingerprints without cloning payloads or
// deriving FactIDs, mirroring envelopesForResult and mapCommitClaimEnvelopes
// on (kind, stable_key) first-win deduplication.
func FreshnessEnvelopesFromSDKFacts(sdkFacts []sdkcollector.Fact) []facts.Envelope {
	if len(sdkFacts) == 0 {
		return nil
	}
	envelopes := make([]facts.Envelope, 0, len(sdkFacts))
	seen := make(map[string]struct{}, len(sdkFacts))
	for _, fact := range sdkFacts {
		key := fact.Kind + "\x00" + fact.StableKey
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		envelopes = append(envelopes, facts.Envelope{
			FactKind:      fact.Kind,
			StableFactKey: fact.StableKey,
			IsTombstone:   fact.Tombstone,
			Payload:       fact.Payload,
		})
	}
	return envelopes
}
