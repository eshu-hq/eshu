// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import "time"

// OCIRegistryRepositoryRow carries one observed OCI registry repository.
type OCIRegistryRepositoryRow struct {
	UID              string
	Provider         string
	Registry         string
	Repository       string
	Visibility       string
	AuthMode         string
	SourceFactID     string
	StableFactKey    string
	SourceSystem     string
	SourceRecordID   string
	SourceConfidence string
	CollectorKind    string
	ObservedAt       time.Time
}

// OCIImageManifestRow carries one digest-addressed OCI image manifest.
type OCIImageManifestRow struct {
	UID                  string
	RepositoryID         string
	Digest               string
	MediaType            string
	SizeBytes            int64
	ArtifactType         string
	SourceTag            string
	ConfigDigest         string
	LayerDigests         []string
	SourceFactID         string
	StableFactKey        string
	SourceSystem         string
	SourceRecordID       string
	SourceConfidence     string
	CollectorKind        string
	CorrelationAnchors   []string
	CollectorInstanceID  string
	ResolvedDescriptorID string
	ObservedAt           time.Time
}

// OCIImageIndexRow carries one digest-addressed OCI image index.
type OCIImageIndexRow struct {
	UID                string
	RepositoryID       string
	Digest             string
	MediaType          string
	SizeBytes          int64
	ArtifactType       string
	ManifestDigests    []string
	SourceFactID       string
	StableFactKey      string
	SourceSystem       string
	SourceRecordID     string
	SourceConfidence   string
	CollectorKind      string
	CorrelationAnchors []string
	ObservedAt         time.Time
}

// OCIImageDescriptorRow carries one reusable digest-addressed descriptor.
type OCIImageDescriptorRow struct {
	UID              string
	RepositoryID     string
	Digest           string
	MediaType        string
	SizeBytes        int64
	ArtifactType     string
	SourceFactID     string
	StableFactKey    string
	SourceSystem     string
	SourceRecordID   string
	SourceConfidence string
	CollectorKind    string
	ObservedAt       time.Time
}

// OCIImageTagObservationRow carries mutable tag-to-digest evidence.
type OCIImageTagObservationRow struct {
	UID                   string
	RepositoryID          string
	ImageRef              string
	Tag                   string
	ResolvedDigest        string
	ResolvedDescriptorUID string
	MediaType             string
	PreviousDigest        string
	Mutated               bool
	IdentityStrength      string
	SourceFactID          string
	StableFactKey         string
	SourceSystem          string
	SourceRecordID        string
	SourceConfidence      string
	CollectorKind         string
	ObservedAt            time.Time
}

// OCIImageReferrerRow carries one subject/referrer descriptor observation.
type OCIImageReferrerRow struct {
	UID               string
	RepositoryID      string
	SubjectDigest     string
	SubjectMediaType  string
	ReferrerDigest    string
	ReferrerMediaType string
	ArtifactType      string
	SizeBytes         int64
	SourceAPIPath     string
	SourceFactID      string
	StableFactKey     string
	SourceSystem      string
	SourceRecordID    string
	SourceConfidence  string
	CollectorKind     string
	ObservedAt        time.Time
}
