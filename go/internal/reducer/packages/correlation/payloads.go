// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	reducerderivedv1 "github.com/eshu-hq/eshu-sdk/factschema/reducerderived/v1"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
)

// This file holds typed reducer-derived payload construction for package
// correlations. It is split from writer.go so the writer
// stays below the repo's 500-line cap while the contract mapping stays close to
// the domain-specific decisions it serializes.

func typedPackageOwnershipPayload(
	write PackageWrite,
	decision PackageSourceDecision,
) (map[string]any, error) {
	return factschema.EncodeReducerPackageOwnershipCorrelation(reducerderivedv1.PackageOwnershipCorrelation{
		PackageID:              decision.PackageID,
		ReducerDomain:          payload.StringPointer(string(reducercontract.DomainPackageSourceCorrelation)),
		IntentID:               payload.StringPointer(write.IntentID),
		ScopeID:                payload.StringPointer(write.ScopeID),
		GenerationID:           payload.StringPointer(write.GenerationID),
		SourceSystem:           payload.StringPointer(write.SourceSystem),
		Cause:                  payload.StringPointer(write.Cause),
		RelationshipKind:       payload.StringPointer("ownership"),
		VersionID:              payload.StringPointer(decision.VersionID),
		HintKind:               payload.StringPointer(decision.HintKind),
		SourceURL:              payload.StringPointer(decision.SourceURL),
		RepositoryID:           payload.StringPointer(decision.RepositoryID),
		RepositoryName:         payload.StringPointer(decision.RepositoryName),
		CandidateRepositoryIDs: payload.UniqueSortedStrings(decision.CandidateRepositoryIDs),
		Outcome:                payload.StringPointer(string(decision.Outcome)),
		Reason:                 payload.StringPointer(decision.Reason),
		ProvenanceOnly:         payload.BoolPointer(decision.ProvenanceOnly),
		CanonicalWrites:        payload.IntPointer(decision.CanonicalWrites),
		EvidenceFactIDs:        payload.UniqueSortedStrings(decision.EvidenceFactIDs),
		CorrelationKind:        payload.StringPointer(PackageOwnershipFactKind),
		SourceLayers:           []string{string(truth.LayerSourceDeclaration)},
	})
}

func typedPackageConsumptionPayload(
	write PackageWrite,
	decision PackageConsumptionDecision,
) (map[string]any, error) {
	correlation := reducerderivedv1.PackageConsumptionCorrelation{
		PackageID:        decision.PackageID,
		ReducerDomain:    payload.StringPointer(string(reducercontract.DomainPackageSourceCorrelation)),
		IntentID:         payload.StringPointer(write.IntentID),
		ScopeID:          payload.StringPointer(write.ScopeID),
		GenerationID:     payload.StringPointer(write.GenerationID),
		SourceSystem:     payload.StringPointer(write.SourceSystem),
		Cause:            payload.StringPointer(write.Cause),
		RelationshipKind: payload.StringPointer("consumption"),
		Ecosystem:        payload.StringPointer(decision.Ecosystem),
		PackageName:      payload.StringPointer(decision.PackageName),
		RepositoryID:     payload.StringPointer(decision.RepositoryID),
		RepositoryName:   payload.StringPointer(decision.RepositoryName),
		RelativePath:     payload.StringPointer(decision.RelativePath),
		ManifestSection:  payload.StringPointer(decision.ManifestSection),
		DependencyRange:  payload.StringPointer(decision.DependencyRange),
		Outcome:          payload.StringPointer(string(decision.Outcome)),
		Reason:           payload.StringPointer(decision.Reason),
		ProvenanceOnly:   payload.BoolPointer(decision.ProvenanceOnly),
		CanonicalWrites:  payload.IntPointer(decision.CanonicalWrites),
		EvidenceFactIDs:  payload.UniqueSortedStrings(decision.EvidenceFactIDs),
		CorrelationKind:  payload.StringPointer(PackageConsumptionFactKind),
		SourceLayers:     []string{string(truth.LayerSourceDeclaration), string(truth.LayerObservedResource)},
	}
	if strings.TrimSpace(decision.ObservedVersion) != "" {
		correlation.ObservedVersion = payload.StringPointer(strings.TrimSpace(decision.ObservedVersion))
	}
	if strings.TrimSpace(decision.RequestedRange) != "" {
		correlation.RequestedRange = payload.StringPointer(strings.TrimSpace(decision.RequestedRange))
	}
	if len(decision.DependencyPath) > 0 {
		correlation.DependencyPath = payload.OrderedStrings(decision.DependencyPath)
		correlation.DependencyDepth = payload.IntPointer(decision.DependencyDepth)
	}
	if strings.TrimSpace(decision.InstalledVersion) != "" {
		correlation.InstalledVersion = payload.StringPointer(strings.TrimSpace(decision.InstalledVersion))
	}
	if decision.DirectDependency != nil {
		correlation.DirectDependency = payload.BoolPointer(*decision.DirectDependency)
	}
	if decision.Lockfile {
		correlation.Lockfile = payload.BoolPointer(true)
	}
	if strings.TrimSpace(decision.DependencyScope) != "" {
		correlation.DependencyScope = payload.StringPointer(strings.TrimSpace(decision.DependencyScope))
	}
	if strings.TrimSpace(decision.DependencyResolutionState) != "" {
		correlation.DependencyResolutionState = payload.StringPointer(strings.TrimSpace(decision.DependencyResolutionState))
	}
	if strings.TrimSpace(decision.PrivateAssets) != "" {
		correlation.PrivateAssets = payload.StringPointer(strings.TrimSpace(decision.PrivateAssets))
	}
	if strings.TrimSpace(decision.IncludeAssets) != "" {
		correlation.IncludeAssets = payload.StringPointer(strings.TrimSpace(decision.IncludeAssets))
	}
	if strings.TrimSpace(decision.ExcludeAssets) != "" {
		correlation.ExcludeAssets = payload.StringPointer(strings.TrimSpace(decision.ExcludeAssets))
	}
	if decision.DevelopmentOnly {
		correlation.DevelopmentDependency = payload.BoolPointer(true)
	}
	if decision.TestDependency {
		correlation.TestDependency = payload.BoolPointer(true)
	}
	if strings.TrimSpace(decision.VersionEvidence) != "" {
		correlation.VersionEvidence = payload.StringPointer(strings.TrimSpace(decision.VersionEvidence))
	}
	if strings.TrimSpace(decision.UnresolvedMSBuildProperty) != "" {
		correlation.UnresolvedMSBuildProperty = payload.StringPointer(strings.TrimSpace(decision.UnresolvedMSBuildProperty))
	}
	if strings.TrimSpace(decision.AmbiguousMSBuildProperty) != "" {
		correlation.AmbiguousMSBuildProperty = payload.StringPointer(strings.TrimSpace(decision.AmbiguousMSBuildProperty))
	}
	if decision.PartialEvidence {
		correlation.PartialEvidence = payload.BoolPointer(true)
	}
	return factschema.EncodeReducerPackageConsumptionCorrelation(correlation)
}

func typedPackagePublicationPayload(
	write PackageWrite,
	decision PackagePublicationDecision,
) (map[string]any, error) {
	return factschema.EncodeReducerPackagePublicationCorrelation(reducerderivedv1.PackagePublicationCorrelation{
		PackageID:              decision.PackageID,
		ReducerDomain:          payload.StringPointer(string(reducercontract.DomainPackageSourceCorrelation)),
		IntentID:               payload.StringPointer(write.IntentID),
		ScopeID:                payload.StringPointer(write.ScopeID),
		GenerationID:           payload.StringPointer(write.GenerationID),
		SourceSystem:           payload.StringPointer(write.SourceSystem),
		Cause:                  payload.StringPointer(write.Cause),
		RelationshipKind:       payload.StringPointer("publication"),
		VersionID:              payload.StringPointer(decision.VersionID),
		Version:                payload.StringPointer(decision.Version),
		PublishedAt:            payload.StringPointer(decision.PublishedAt),
		SourceURL:              payload.StringPointer(decision.SourceURL),
		SourceHintFactID:       payload.StringPointer(decision.SourceHintFactID),
		SourceHintKind:         payload.StringPointer(decision.SourceHintKind),
		SourceHintVersionID:    payload.StringPointer(decision.SourceHintVersionID),
		RepositoryID:           payload.StringPointer(decision.RepositoryID),
		RepositoryName:         payload.StringPointer(decision.RepositoryName),
		CandidateRepositoryIDs: payload.UniqueSortedStrings(decision.CandidateRepositoryIDs),
		Outcome:                payload.StringPointer(string(decision.Outcome)),
		Reason:                 payload.StringPointer(decision.Reason),
		ProvenanceOnly:         payload.BoolPointer(decision.ProvenanceOnly),
		CanonicalWrites:        payload.IntPointer(decision.CanonicalWrites),
		EvidenceFactIDs:        payload.UniqueSortedStrings(decision.EvidenceFactIDs),
		CorrelationKind:        payload.StringPointer(PackagePublicationFactKind),
		SourceLayers:           []string{string(truth.LayerSourceDeclaration), string(truth.LayerObservedResource)},
	})
}
