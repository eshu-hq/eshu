// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

type containerImageIdentitySupportSet struct {
	SetID               []byte
	ContentHash         []byte
	SemanticHash        []byte
	Supports            []containerImageIdentitySupport
	SemanticSupports    []containerImageIdentitySemanticSupport
	CurrentSupportCount int
}

// containerImageIdentitySemanticSupport is the consumer-visible semantic
// projection of a support row (#11920). It excludes lineage/dedup-only fields
// (SupportID, EvidenceFactIDs, SourceLayers) so re-publishing identical truth
// under refreshed evidence fact IDs produces an identical SemanticHash and
// suppresses spurious cross-scope completion fanout.
type containerImageIdentitySemanticSupport struct {
	Digest                       string   `json:"digest"`
	ImageRef                     string   `json:"image_ref"`
	RepositoryID                 string   `json:"repository_id"`
	Outcome                      string   `json:"outcome"`
	IdentityStrength             string   `json:"identity_strength"`
	SourceRevision               string   `json:"source_revision"`
	SourceRevisionProvenance     string   `json:"source_revision_provenance"`
	Reason                       string   `json:"reason"`
	CanonicalWrites              int      `json:"canonical_writes"`
	SourceRepositoryIDs          []string `json:"source_repository_ids"`
	BuildProvenanceRepositoryIDs []string `json:"build_provenance_repository_ids"`
	BaseImageForRepositoryIDs    []string `json:"base_image_for_repository_ids"`
	WorkloadIDs                  []string `json:"workload_ids"`
	ServiceIDs                   []string `json:"service_ids"`
	MissingEvidence              []string `json:"missing_evidence"`
}

// ContainerImageIdentityPriorSupport is one prior authoritative support row
// eligible for carry-forward while collector completeness holds retirement.
type ContainerImageIdentityPriorSupport struct {
	Digest                       string
	ImageRef                     string
	RepositoryID                 string
	Outcome                      string
	IdentityStrength             string
	SourceRevision               string
	SourceRevisionProvenance     string
	Reason                       string
	CanonicalWrites              int
	SourceRepositoryIDs          []string
	BuildProvenanceRepositoryIDs []string
	BaseImageForRepositoryIDs    []string
	WorkloadIDs                  []string
	ServiceIDs                   []string
	SourceLayers                 []string
	EvidenceFactIDs              []string
	MissingEvidence              []string
}

type containerImageIdentitySupport struct {
	Digest                       string   `json:"digest"`
	SupportID                    string   `json:"support_id"`
	ImageRef                     string   `json:"image_ref"`
	RepositoryID                 string   `json:"repository_id"`
	Outcome                      string   `json:"outcome"`
	IdentityStrength             string   `json:"identity_strength"`
	SourceRevision               string   `json:"source_revision"`
	SourceRevisionProvenance     string   `json:"source_revision_provenance"`
	Reason                       string   `json:"reason"`
	CanonicalWrites              int      `json:"canonical_writes"`
	SourceRepositoryIDs          []string `json:"source_repository_ids"`
	BuildProvenanceRepositoryIDs []string `json:"build_provenance_repository_ids"`
	BaseImageForRepositoryIDs    []string `json:"base_image_for_repository_ids"`
	WorkloadIDs                  []string `json:"workload_ids"`
	ServiceIDs                   []string `json:"service_ids"`
	SourceLayers                 []string `json:"source_layers"`
	EvidenceFactIDs              []string `json:"evidence_fact_ids"`
	MissingEvidence              []string `json:"missing_evidence"`
}

func buildContainerImageIdentitySupportSet(
	write ContainerImageIdentityWrite,
	prior []ContainerImageIdentityPriorSupport,
) (containerImageIdentitySupportSet, error) {
	decisions := containerImageIdentityCanonicalDecisions(write.Decisions)
	supports := make([]containerImageIdentitySupport, 0, len(decisions)+len(prior))
	seen := make(map[string]struct{}, len(decisions)+len(prior))
	heldBaseRepositories := make(map[string][]string, len(write.HeldDecisions))
	for _, held := range write.HeldDecisions {
		imageRef := strings.TrimSpace(held.ImageRef)
		if imageRef == "" {
			continue
		}
		heldBaseRepositories[imageRef] = payloadcore.UniqueSortedStrings(append(
			heldBaseRepositories[imageRef],
			held.BaseImageForRepositoryIDs...,
		))
	}
	var seenSemantic map[string]struct{}
	if len(prior) > 0 {
		seenSemantic = make(map[string]struct{}, len(decisions)+len(prior))
	}
	currentSupportCount := 0
	for _, decision := range decisions {
		row, err := containerImageIdentitySupportFromDecision(decision)
		if err != nil {
			return containerImageIdentitySupportSet{}, err
		}
		if _, ok := seen[row.SupportID]; ok {
			continue
		}
		if seenSemantic != nil {
			dedupKey, err := containerImageIdentitySupportDedupKey(row)
			if err != nil {
				return containerImageIdentitySupportSet{}, err
			}
			seenSemantic[dedupKey] = struct{}{}
		}
		seen[row.SupportID] = struct{}{}
		supports = append(supports, row)
		currentSupportCount++
	}
	if len(prior) > 0 {
		priorRows := make([]containerImageIdentitySupport, 0, len(prior))
		for _, retained := range prior {
			retained.BaseImageForRepositoryIDs = append(
				retained.BaseImageForRepositoryIDs,
				heldBaseRepositories[strings.TrimSpace(retained.ImageRef)]...,
			)
			row, err := containerImageIdentitySupportFromPrior(retained)
			if err != nil {
				return containerImageIdentitySupportSet{}, err
			}
			priorRows = append(priorRows, row)
		}
		// Order prior rows canonically before semantic dedup so repeated
		// warning-held passes with multiple stale EvidenceFactIDs converge on
		// one deterministic survivor regardless of DB load order (#12152).
		sort.Slice(priorRows, func(i, j int) bool {
			return containerImageIdentitySupportSortKey(priorRows[i]) <
				containerImageIdentitySupportSortKey(priorRows[j])
		})
		for _, row := range priorRows {
			if _, ok := seen[row.SupportID]; ok {
				continue
			}
			dedupKey, err := containerImageIdentitySupportDedupKey(row)
			if err != nil {
				return containerImageIdentitySupportSet{}, err
			}
			if _, ok := seenSemantic[dedupKey]; ok {
				continue
			}
			seen[row.SupportID] = struct{}{}
			seenSemantic[dedupKey] = struct{}{}
			supports = append(supports, row)
		}
	}
	sort.Slice(supports, func(i, j int) bool {
		return containerImageIdentitySupportSortKey(supports[i]) <
			containerImageIdentitySupportSortKey(supports[j])
	})
	document, err := json.Marshal(supports)
	if err != nil {
		return containerImageIdentitySupportSet{}, fmt.Errorf("marshal container image identity support set: %w", err)
	}
	contentHash := sha256.Sum256(document)
	setHash := sha256.Sum256([]byte(strings.TrimSpace(write.ScopeID) + "\x00" + hex.EncodeToString(contentHash[:])))
	semanticSupports, semanticHash, err := buildContainerImageIdentitySemanticSupports(supports)
	if err != nil {
		return containerImageIdentitySupportSet{}, err
	}
	return containerImageIdentitySupportSet{
		SetID:               setHash[:],
		ContentHash:         contentHash[:],
		SemanticHash:        semanticHash,
		Supports:            supports,
		SemanticSupports:    semanticSupports,
		CurrentSupportCount: currentSupportCount,
	}, nil
}

type containerImageIdentitySupportSemanticDedupKey struct {
	Semantic     containerImageIdentitySemanticSupport `json:"semantic"`
	SourceLayers []string                              `json:"source_layers"`
}

func containerImageIdentitySupportDedupKey(row containerImageIdentitySupport) (string, error) {
	encoded, err := json.Marshal(containerImageIdentitySupportSemanticDedupKey{
		Semantic:     semanticSupportFromRow(row),
		SourceLayers: nonNilUniqueSortedStrings(row.SourceLayers),
	})
	if err != nil {
		return "", fmt.Errorf("marshal container image identity support dedup key: %w", err)
	}
	return string(encoded), nil
}

func nonNilUniqueSortedStrings(values []string) []string {
	out := payloadcore.UniqueSortedStrings(values)
	if len(out) == 0 {
		return []string{}
	}
	return out
}

func normalizeContainerImageIdentitySemanticSupport(
	row containerImageIdentitySemanticSupport,
) containerImageIdentitySemanticSupport {
	return containerImageIdentitySemanticSupport{
		Digest:                       strings.TrimSpace(row.Digest),
		ImageRef:                     strings.TrimSpace(row.ImageRef),
		RepositoryID:                 strings.TrimSpace(row.RepositoryID),
		Outcome:                      strings.TrimSpace(row.Outcome),
		IdentityStrength:             strings.TrimSpace(row.IdentityStrength),
		SourceRevision:               strings.TrimSpace(row.SourceRevision),
		SourceRevisionProvenance:     strings.TrimSpace(row.SourceRevisionProvenance),
		Reason:                       strings.TrimSpace(row.Reason),
		CanonicalWrites:              row.CanonicalWrites,
		SourceRepositoryIDs:          nonNilUniqueSortedStrings(row.SourceRepositoryIDs),
		BuildProvenanceRepositoryIDs: nonNilUniqueSortedStrings(row.BuildProvenanceRepositoryIDs),
		BaseImageForRepositoryIDs:    nonNilUniqueSortedStrings(row.BaseImageForRepositoryIDs),
		WorkloadIDs:                  nonNilUniqueSortedStrings(row.WorkloadIDs),
		ServiceIDs:                   nonNilUniqueSortedStrings(row.ServiceIDs),
		MissingEvidence:              nonNilUniqueSortedStrings(row.MissingEvidence),
	}
}

func semanticSupportFromRow(row containerImageIdentitySupport) containerImageIdentitySemanticSupport {
	return normalizeContainerImageIdentitySemanticSupport(containerImageIdentitySemanticSupport{
		Digest:                       row.Digest,
		ImageRef:                     row.ImageRef,
		RepositoryID:                 row.RepositoryID,
		Outcome:                      row.Outcome,
		IdentityStrength:             row.IdentityStrength,
		SourceRevision:               row.SourceRevision,
		SourceRevisionProvenance:     row.SourceRevisionProvenance,
		Reason:                       row.Reason,
		CanonicalWrites:              row.CanonicalWrites,
		SourceRepositoryIDs:          row.SourceRepositoryIDs,
		BuildProvenanceRepositoryIDs: row.BuildProvenanceRepositoryIDs,
		BaseImageForRepositoryIDs:    row.BaseImageForRepositoryIDs,
		WorkloadIDs:                  row.WorkloadIDs,
		ServiceIDs:                   row.ServiceIDs,
		MissingEvidence:              row.MissingEvidence,
	})
}

func buildContainerImageIdentitySemanticSupports(
	supports []containerImageIdentitySupport,
) ([]containerImageIdentitySemanticSupport, []byte, error) {
	type keyed struct {
		key string
		row containerImageIdentitySemanticSupport
	}
	seen := make(map[string]struct{}, len(supports))
	entries := make([]keyed, 0, len(supports))
	for _, support := range supports {
		sem := semanticSupportFromRow(support)
		encoded, err := json.Marshal(sem)
		if err != nil {
			return nil, nil, fmt.Errorf("marshal container image identity semantic support: %w", err)
		}
		key := string(encoded)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		entries = append(entries, keyed{key: key, row: sem})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].key < entries[j].key
	})
	semantic := make([]containerImageIdentitySemanticSupport, len(entries))
	for i, entry := range entries {
		semantic[i] = entry.row
	}
	doc, err := json.Marshal(semantic)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal container image identity semantic set: %w", err)
	}
	sum := sha256.Sum256(doc)
	return semantic, sum[:], nil
}

// extractSemanticSupportKeys returns normalized (digests, image_refs,
// repository_ids) across a slice of semantic support rows (#11920).
func extractSemanticSupportKeys(
	supports []containerImageIdentitySemanticSupport,
) ([]string, []string, []string) {
	var digests, imageRefs, repos []string
	for _, row := range supports {
		if row.Digest != "" {
			digests = append(digests, row.Digest)
		}
		if row.ImageRef != "" {
			imageRefs = append(imageRefs, row.ImageRef)
		}
		if row.RepositoryID != "" {
			repos = append(repos, row.RepositoryID)
		}
		repos = append(repos, row.SourceRepositoryIDs...)
		repos = append(repos, row.BuildProvenanceRepositoryIDs...)
		repos = append(repos, row.BaseImageForRepositoryIDs...)
	}
	return reducercontract.NormalizeCrossScopeKeys(digests),
		reducercontract.NormalizeCrossScopeKeys(imageRefs),
		reducercontract.NormalizeCrossScopeRepositoryIDs(repos)
}

// containerImageIdentitySemanticDiff computes the normalized symmetric
// difference of prior and next semantic support rows (#11920, #11987).
// It reports ok=false on marshal error, identical=true when both normalized
// sets are equal, and otherwise the bounded (or over-cap unbounded) diff.
func containerImageIdentitySemanticDiff(
	scopeID string,
	prev []containerImageIdentitySemanticSupport,
	next []containerImageIdentitySemanticSupport,
) (*reducercontract.CrossScopeChangedKeys, bool, bool) {
	index := func(rows []containerImageIdentitySemanticSupport) (map[string]containerImageIdentitySemanticSupport, bool) {
		byKey := make(map[string]containerImageIdentitySemanticSupport, len(rows))
		for _, row := range rows {
			norm := normalizeContainerImageIdentitySemanticSupport(row)
			raw, err := json.Marshal(norm)
			if err != nil {
				return nil, false
			}
			byKey[string(raw)] = norm
		}
		return byKey, true
	}
	prevByKey, okPrev := index(prev)
	nextByKey, okNext := index(next)
	if !okPrev || !okNext {
		return nil, false, false
	}
	changed := make([]containerImageIdentitySemanticSupport, 0)
	for key, row := range prevByKey {
		if _, exists := nextByKey[key]; !exists {
			changed = append(changed, row)
		}
	}
	for key, row := range nextByKey {
		if _, exists := prevByKey[key]; !exists {
			changed = append(changed, row)
		}
	}
	if len(changed) == 0 {
		return nil, true, true
	}
	digests, imageRefs, repos := extractSemanticSupportKeys(changed)
	trimmedScope := strings.ToLower(strings.TrimSpace(scopeID))
	if strings.HasPrefix(trimmedScope, "repository:") {
		repos = append(repos, trimmedScope)
	}
	return reducercontract.BuildCrossScopeChangedKeys(digests, imageRefs, repos, false), false, true
}

// containerImageIdentitySemanticChangedKeys computes the normalized changed
// (digests, image_refs, repository_ids) across the symmetric difference of
// prior and next semantic support rows (#11920).
func containerImageIdentitySemanticChangedKeys(
	scopeID string,
	prev []containerImageIdentitySemanticSupport,
	next []containerImageIdentitySemanticSupport,
) *reducercontract.CrossScopeChangedKeys {
	diff, identical, ok := containerImageIdentitySemanticDiff(scopeID, prev, next)
	if !ok || identical {
		return reducercontract.BuildCrossScopeChangedKeys(nil, nil, nil, true)
	}
	return diff
}

func containerImageIdentitySupportFromDecision(
	decision ContainerImageIdentityDecision,
) (containerImageIdentitySupport, error) {
	row := containerImageIdentitySupport{
		Digest:                       strings.TrimSpace(decision.Digest),
		ImageRef:                     strings.TrimSpace(decision.ImageRef),
		RepositoryID:                 strings.TrimSpace(decision.RepositoryID),
		Outcome:                      string(decision.Outcome),
		IdentityStrength:             strings.TrimSpace(decision.IdentityStrength),
		SourceRevision:               strings.TrimSpace(decision.SourceRevision),
		SourceRevisionProvenance:     strings.TrimSpace(decision.SourceRevisionProvenance),
		Reason:                       strings.TrimSpace(decision.Reason),
		CanonicalWrites:              decision.CanonicalWrites,
		SourceRepositoryIDs:          payloadcore.UniqueSortedStrings(decision.SourceRepositoryIDs),
		BuildProvenanceRepositoryIDs: payloadcore.UniqueSortedStrings(decision.BuildProvenanceRepositoryIDs),
		BaseImageForRepositoryIDs:    payloadcore.UniqueSortedStrings(decision.BaseImageForRepositoryIDs),
		WorkloadIDs:                  payloadcore.UniqueSortedStrings(decision.WorkloadIDs),
		ServiceIDs:                   payloadcore.UniqueSortedStrings(decision.ServiceIDs),
		SourceLayers: []string{
			string(truth.LayerObservedResource),
			string(truth.LayerSourceDeclaration),
		},
		EvidenceFactIDs: payloadcore.UniqueSortedStrings(decision.EvidenceFactIDs),
		MissingEvidence: []string{},
	}
	return finalizeContainerImageIdentitySupport(row)
}

func containerImageIdentitySupportFromPrior(
	prior ContainerImageIdentityPriorSupport,
) (containerImageIdentitySupport, error) {
	return finalizeContainerImageIdentitySupport(containerImageIdentitySupport{
		Digest:                       prior.Digest,
		ImageRef:                     prior.ImageRef,
		RepositoryID:                 prior.RepositoryID,
		Outcome:                      prior.Outcome,
		IdentityStrength:             prior.IdentityStrength,
		SourceRevision:               prior.SourceRevision,
		SourceRevisionProvenance:     prior.SourceRevisionProvenance,
		Reason:                       prior.Reason,
		CanonicalWrites:              prior.CanonicalWrites,
		SourceRepositoryIDs:          prior.SourceRepositoryIDs,
		BuildProvenanceRepositoryIDs: prior.BuildProvenanceRepositoryIDs,
		BaseImageForRepositoryIDs:    prior.BaseImageForRepositoryIDs,
		WorkloadIDs:                  prior.WorkloadIDs,
		ServiceIDs:                   prior.ServiceIDs,
		SourceLayers:                 prior.SourceLayers,
		EvidenceFactIDs:              prior.EvidenceFactIDs,
		MissingEvidence:              prior.MissingEvidence,
	})
}

func finalizeContainerImageIdentitySupport(
	row containerImageIdentitySupport,
) (containerImageIdentitySupport, error) {
	row.SupportID = ""
	row.Digest = strings.TrimSpace(row.Digest)
	row.ImageRef = strings.TrimSpace(row.ImageRef)
	row.RepositoryID = strings.TrimSpace(row.RepositoryID)
	row.Outcome = strings.TrimSpace(row.Outcome)
	row.IdentityStrength = strings.TrimSpace(row.IdentityStrength)
	row.SourceRevision = strings.TrimSpace(row.SourceRevision)
	row.SourceRevisionProvenance = strings.TrimSpace(row.SourceRevisionProvenance)
	row.Reason = strings.TrimSpace(row.Reason)
	row.SourceRepositoryIDs = payloadcore.UniqueSortedStrings(row.SourceRepositoryIDs)
	row.BuildProvenanceRepositoryIDs = payloadcore.UniqueSortedStrings(row.BuildProvenanceRepositoryIDs)
	row.BaseImageForRepositoryIDs = payloadcore.UniqueSortedStrings(row.BaseImageForRepositoryIDs)
	row.WorkloadIDs = payloadcore.UniqueSortedStrings(row.WorkloadIDs)
	row.ServiceIDs = payloadcore.UniqueSortedStrings(row.ServiceIDs)
	row.SourceLayers = payloadcore.UniqueSortedStrings(row.SourceLayers)
	row.EvidenceFactIDs = payloadcore.UniqueSortedStrings(row.EvidenceFactIDs)
	row.MissingEvidence = payloadcore.UniqueSortedStrings(row.MissingEvidence)
	if row.Digest == "" {
		return containerImageIdentitySupport{}, fmt.Errorf("container image identity support digest is required")
	}
	identity, err := json.Marshal(row)
	if err != nil {
		return containerImageIdentitySupport{}, fmt.Errorf("marshal container image identity support: %w", err)
	}
	supportHash := sha256.Sum256(identity)
	row.SupportID = hex.EncodeToString(supportHash[:])
	return row, nil
}

func containerImageIdentitySupportSortKey(row containerImageIdentitySupport) string {
	return strings.Join([]string{
		row.Digest,
		row.ImageRef,
		row.RepositoryID,
		row.Outcome,
		row.SupportID,
	}, "\x00")
}
