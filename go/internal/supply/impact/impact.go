// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// AuthorizedStaticSupplyChainImpactLoad is one static expansion run over an authority-filtered
// fact store, evaluated inside the protected loader's read-only snapshot.
// Complete is false when any core evidence branch was bounded before it
// reached a full static set; suppression-only truncation remains separately
// fail-open.
type AuthorizedStaticSupplyChainImpactLoad struct {
	Envelopes            []facts.Envelope
	SuppressionEnvelopes []facts.Envelope
	Complete             bool
	CoverageReason       string
}

// AuthorizedStaticSupplyChainImpactExpansion runs the existing static impact expansion over the
// loader's authority-filtered fact store while its single repeatable-read
// snapshot remains open. A nil publicAdvisories selects the full legacy
// expansion for stores where protection was never onboarded (byte-identical
// to the unwired path, including the os-package advisory stage); a non-nil
// slice, even empty, selects the static-only snapshot the engaged path
// merges with its receipt-backed advisories, so legacy target-specific
// expansion cannot double-count the authorized target load. Callers must
// preserve the distinction: the loader passes literal nil only on the
// disengaged branch and the cloned advisory set on the engaged one.
type AuthorizedStaticSupplyChainImpactExpansion func(
	context.Context, factload.FactLoader[facts.Envelope], []facts.Envelope,
) (AuthorizedStaticSupplyChainImpactLoad, error)

// AuthorizedScanImpactEvidence is one complete, loader-authorized target
// snapshot. Advisories are selected by server authority before the classifier
// runs; their payload fields never grant public or target-private access.
type AuthorizedScanImpactEvidence struct {
	ScanTargetID          string
	ScanGenerationID      string
	OSPackages            []facts.Envelope
	Analyses              []facts.Envelope
	Advisories            []facts.Envelope
	AuthorityDependencies []contractsupply.AdvisoryAuthorityDependency
	Complete              bool
}

// AuthorizedSupplyChainImpactLoad is one authorized static and target-local evidence
// load under one current protected authority snapshot, read before any
// limit. ProtectionEngaged reports whether role policy is installed: when no
// policy state exists the protected publication path is not onboarded and the
// handler keeps the plain static load (Complete stays true), so stores that
// never installed policy keep draining exactly as before protection existed.
// A registered-but-broken authority still fail-closes through the
// coverage-reason path, never through this flag.
type AuthorizedSupplyChainImpactLoad struct {
	ProtectionEngaged                bool
	StaticEnvelopes                  []facts.Envelope
	Targets                          []AuthorizedScanImpactEvidence
	ScanPublications                 []contractsupply.ScanImpactPublicationWitness
	StaticAdvisoryEvidence           []contractsupply.ProtectedStaticImpactPublicAdvisoryEvidence
	StaticNonAdvisoryEvidenceFactIDs []string
	SuppressionEnvelopes             []facts.Envelope
	Complete                         bool
	CoverageReason                   string
}

// ManifestDependencyView is one generation's dependency evidence.
type ManifestDependencyView struct {
	// GenerationID names the generation the view was read from.
	GenerationID string
	// Rows are the generation's own git dependency rows, tombstones included,
	// plus its repository fact when the generation is a delta (the fact that
	// names the delta's changed and deleted paths).
	Rows []facts.Envelope
	// Base is the dependency rows of a delta generation's base full
	// generation, the rows facts.OverlayDeltaBase overlays Rows on. Only the
	// prior view needs it.
	Base []facts.Envelope
	// BaseMissing reports a delta whose base could not be resolved (missing,
	// pruned, or unconfirmed). The view is then the delta's own rows only.
	BaseMissing bool
}

// ManifestDependencyGeneration is what a marker pass reads about its own
// generation and the activated chain behind it (arbiter ruling D2/D3).
type ManifestDependencyGeneration struct {
	Activation contractsupply.ManifestGenerationActivation
	// Current is the marker pass's own generation view.
	Current ManifestDependencyView
	// Baseline is the watermark W: the newest activated generation before
	// Current whose own marker pass completed (its work item carries
	// PayloadKeyManifestTriggerCompleted). HasBaseline is false when no prior
	// generation was ever stamped.
	Baseline    ManifestDependencyView
	HasBaseline bool
	// Chain is the activated generations strictly between Baseline (or, with
	// no baseline, the scope's first generation) and Current, oldest first.
	// A generation whose facts retention pruned is left out and ChainPruned
	// is set.
	Chain       []ManifestDependencyView
	ChainPruned bool
	// Degraded reports that the chain could not be diffed: (W, current] held
	// more than ManifestTriggerChainDepthCap generations, or the baseline's
	// facts were pruned. Every current pin then counts as changed, and the
	// reader returns no baseline or chain views.
	Degraded bool
}

// ManifestDependencyReader reads a marker pass's generation. The Postgres
// fan-out store implements it; the marker branch asserts it on the runner so
// the branch adds no handler field.
type ManifestDependencyReader interface {
	ReadManifestDependencyGeneration(ctx context.Context, scopeID, generationID string) (ManifestDependencyGeneration, error)
}
