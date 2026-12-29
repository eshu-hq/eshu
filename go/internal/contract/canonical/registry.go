// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import "time"

// PackageRegistryPackageRow carries one stable package identity for canonical
// graph projection.
type PackageRegistryPackageRow struct {
	UID                 string
	Ecosystem           string
	Registry            string
	RawName             string
	NormalizedName      string
	Namespace           string
	Classifier          string
	PURL                string
	BOMRef              string
	PackageManager      string
	SourcePath          string
	SourceSpecificID    string
	Visibility          string
	SourceFactID        string
	StableFactKey       string
	SourceSystem        string
	SourceRecordID      string
	SourceConfidence    string
	CollectorKind       string
	CorrelationAnchors  []string
	CollectorInstanceID string
	ObservedAt          time.Time
}

// PackageRegistryVersionRow carries one stable package version identity.
type PackageRegistryVersionRow struct {
	UID                 string
	PackageID           string
	Ecosystem           string
	Registry            string
	Version             string
	PURL                string
	BOMRef              string
	PackageManager      string
	PublishedAt         time.Time
	IsYanked            bool
	IsUnlisted          bool
	IsDeprecated        bool
	IsRetracted         bool
	ArtifactURLs        []string
	Checksums           map[string]string
	SourceFactID        string
	StableFactKey       string
	SourceSystem        string
	SourceRecordID      string
	SourceConfidence    string
	CollectorKind       string
	CorrelationAnchors  []string
	CollectorInstanceID string
	ObservedAt          time.Time
}

// PackageRegistryDependencyRow carries one package-native dependency edge.
type PackageRegistryDependencyRow struct {
	UID                  string
	PackageID            string
	VersionID            string
	Version              string
	DependencyPackageID  string
	DependencyEcosystem  string
	DependencyRegistry   string
	DependencyNamespace  string
	DependencyNormalized string
	DependencyPURL       string
	DependencyBOMRef     string
	DependencyManager    string
	DependencyRange      string
	DependencyType       string
	TargetFramework      string
	Marker               string
	Optional             bool
	Excluded             bool
	SourceFactID         string
	StableFactKey        string
	SourceSystem         string
	SourceRecordID       string
	SourceConfidence     string
	CollectorKind        string
	CorrelationAnchors   []string
	CollectorInstanceID  string
	ObservedAt           time.Time
}

// PackageRegistryArtifactRow carries one published package-version artifact.
type PackageRegistryArtifactRow struct {
	UID                 string
	PackageID           string
	VersionID           string
	ArtifactKey         string
	Version             string
	Ecosystem           string
	Registry            string
	ArtifactType        string
	ArtifactURL         string
	ArtifactPath        string
	SizeBytes           int64
	Hashes              map[string]string
	Classifier          string
	PlatformTags        []string
	SourceFactID        string
	StableFactKey       string
	SourceSystem        string
	SourceRecordID      string
	SourceConfidence    string
	CollectorKind       string
	CorrelationAnchors  []string
	CollectorInstanceID string
	ObservedAt          time.Time
}

// PackageRegistryEventRow carries one registry lifecycle event.
type PackageRegistryEventRow struct {
	UID                 string
	PackageID           string
	VersionID           string
	Version             string
	Ecosystem           string
	Registry            string
	EventKey            string
	EventType           string
	ArtifactKey         string
	Actor               string
	Message             string
	OccurredAt          time.Time
	SourceFactID        string
	StableFactKey       string
	SourceSystem        string
	SourceRecordID      string
	SourceConfidence    string
	CollectorKind       string
	CorrelationAnchors  []string
	CollectorInstanceID string
	ObservedAt          time.Time
}
