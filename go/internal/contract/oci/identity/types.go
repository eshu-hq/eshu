// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import factwrite "github.com/eshu-hq/eshu/go/internal/contract/fact/write"

// SupportChangedSignal is the Result.SubSignals key carrying whether a
// container image identity support-set publish changed durable support truth.
const SupportChangedSignal = "support_changed"

// ContainerImageIdentityTransaction is the narrow atomic write surface used by
// the identity writer for outcome-independent publications followed by cleanup
// of unreachable legacy outcome-keyed rows.
type ContainerImageIdentityTransaction interface {
	factwrite.Execer
	Commit() error
	Rollback() error
}

// ContainerImageIdentitySupportPublishResult is the support-set publish
// verdict returned by the claimed publication store.
type ContainerImageIdentitySupportPublishResult struct {
	LegacyRowsDeleted   int
	ClaimValid          bool
	SupportChanged      bool
	PrevHadSemanticHash bool
	PrevSupportsJSON    []byte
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

// ShouldEmitIdentityCompletion reports whether an acknowledged container image
// identity result earns a completion event.
func ShouldEmitIdentityCompletion(superseded bool, subSignals map[string]float64) bool {
	if superseded {
		return false
	}
	changed, ok := subSignals[SupportChangedSignal]
	if !ok {
		return true
	}
	return changed > 0
}
