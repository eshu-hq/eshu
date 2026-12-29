// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"context"
)

// PackageHolderCandidate is one active package-holder identity the
// package-keyed holder read returns: a vulnerability.affected_package fact or
// a security_alert.repository_alert fact, reduced to the identity fields the
// handler matches against the changed dependency keys with
// affectedPackageConsumptionKeys, the same join the findings pass uses, so
// the read itself can stay a coarse prefilter.
type PackageHolderCandidate struct {
	ScopeID     string
	Ecosystem   string
	PackageName string
	PURL        string
	PackageID   string
}

// PackageHolderQuery is the package-keyed holder read's prefilter: the
// ecosystems the changed keys name, which select active
// vulnerability.affected_package identities, and the repositories the changed
// keys belong to, which select active security_alert.repository_alert
// identities (#10061). It is a struct so the fanout.go port signature stays
// one line within the #9874 zone ruling's footprint.
type PackageHolderQuery struct {
	Ecosystems    []string
	RepositoryIDs []string
}

// PayloadKeyManifestTriggerCompleted is the work-item payload key a marker
// pass stamps on its own item when it reopened every holder it owed (or found
// nothing to reopen). The next marker pass of the scope diffs against the
// newest generation carrying it.
const PayloadKeyManifestTriggerCompleted = "manifest_trigger_completed"

// ManifestGenerationSuperseded means a newer generation, failure, or
// retention replaced it: succeed without work; the newer generation's own
// pass owns the change.
const ManifestGenerationSuperseded ManifestGenerationActivation = "superseded"

// ManifestGenerationPending means the generation has not activated yet
// (no active generation, or an older one is still active): defer. Under
// the default runtime this is unreachable: Runtime.GenerationCheck defers
// a pending intent before Handle with the shared non-counting
// generation_activation_not_ready class, so the branch keeps the arm only
// for a runtime without the guard.
const ManifestGenerationPending ManifestGenerationActivation = "pending"

// ManifestGenerationActive means the generation is the scope's active
// generation: fan out.
const ManifestGenerationActive ManifestGenerationActivation = "active"

// ManifestGenerationActivation is the marker generation's place relative to
// its scope's active generation.
type ManifestGenerationActivation string

// TriggerManifestDependency is the PayloadKeyTrigger value for a git
// generation whose only trigger fact is a dependency row.
const TriggerManifestDependency = "manifest_dependency"

// PayloadKeyTrigger is the reducer work-item payload key the projector sets
// on a marker intent.
const PayloadKeyTrigger = "trigger"

// ManifestTriggerChainDepthCap bounds how many activated generations a marker
// pass diffs over (W, current], the current generation included (ruling D3):
// at most ManifestTriggerChainDepthCap-1 intermediates between the baseline
// and the current generation. A longer chain degrades.
const ManifestTriggerChainDepthCap = 32

// PayloadKeyFullPassMarker is the work-item payload key of the marker.
const PayloadKeyFullPassMarker = "full_pass_marker"

// SBOMProductHolderReader is the optional fan-out port that discovers active
// SBOM scopes holding sbom.component rows for canonical CPE 2.3
// (part:vendor:product) keys (#11743 Candidate 2b). The Postgres
// SupplyChainImpactFanOutStore implements it alongside SupplyChainImpactFanOut;
// a port without it keeps pre-#11743 finding-only fan-out behavior.
type SBOMProductHolderReader interface {
	FindSBOMProductHolderCandidates(ctx context.Context, ownScopeID string, productKeys []string) ([]SBOMProductHolderCandidate, error)
}

// SBOMProductHolderCandidate is one active sbom.component identity outside the
// committing scope returned for NVD-to-SBOM arrival-order convergence (#11743).
type SBOMProductHolderCandidate struct {
	ScopeID string
	CPE     string
	Version string
	PURL    string
}
